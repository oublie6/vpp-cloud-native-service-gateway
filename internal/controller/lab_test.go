//go:build linux && goal008

package controller

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/dataplane"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/service"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/vppcnat"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/uuid"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

type countedSession struct {
	dataplane.Session
	writes, dumps *atomic.Int32
}

func (c countedSession) DumpEntries(ctx context.Context) ([]dataplane.Entry, error) {
	entries, err := c.Session.DumpEntries(ctx)
	if err == nil {
		c.dumps.Add(1)
	}
	return entries, err
}

func (c countedSession) UpsertID(ctx context.Context, tr service.Translation) (uint32, error) {
	c.writes.Add(1)
	return c.Session.UpsertID(ctx, tr)
}
func (c countedSession) DeleteID(ctx context.Context, id uint32) error {
	c.writes.Add(1)
	return c.Session.DeleteID(ctx, id)
}

func TestGoal008VPP(t *testing.T) {
	if os.Getpid() != 1 || os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Fatal("use scripts/goal008/lab.sh")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	socket := dir + "/api.sock"
	conf := fmt.Sprintf(`unix { nodaemon runtime-dir %[1]s cli-listen %[1]s/cli.sock pidfile %[1]s/vpp.pid }
api-segment { prefix goal008 }
socksvr { socket-name %[1]s/api.sock }
buffers { page-size default }
plugins { plugin default { disable } plugin cnat_plugin.so { enable } plugin ping_plugin.so { enable } plugin acl_plugin.so { enable } }
`, dir)
	must(os.WriteFile(dir+"/startup.conf", []byte(conf), 0600))
	var proc *exec.Cmd
	var probe *vppcnat.Client
	stop := func() {
		if probe != nil {
			probe.Close()
			probe = nil
		}
		if proc != nil {
			_ = proc.Process.Kill()
			_ = proc.Wait()
			proc = nil
		}
	}
	t.Cleanup(stop)
	start := func() {
		proc = exec.Command("vpp", "-c", dir+"/startup.conf")
		proc.Dir = dir
		proc.Stdout = os.Stdout
		proc.Stderr = os.Stderr
		if err := proc.Start(); err != nil {
			proc = nil
			t.Fatal(err)
		}
		eventually(t, func() (bool, error) { var err error; probe, err = vppcnat.Connect(socket); return err == nil, err })
	}
	start()
	cli := func(command string) {
		out, err := exec.Command("vppctl", "-s", dir+"/cli.sock", command).CombinedOutput()
		t.Log(command, string(out))
		must(err)
	}
	cli("show version")
	for _, c := range []string{"create tap id 81 host-if-name g8cl", "create tap id 82 host-if-name g8be", "set interface state tap81 up", "set interface state tap82 up", "set interface ip address tap81 192.0.3.1/24", "set interface ip address tap82 192.0.2.1/24"} {
		cli(c)
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	env.ControlPlane.GetAPIServer().Configure().Set("advertise-address", "192.0.3.2")
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Error(err)
		}
	})
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := network.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	api, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancelLab := context.WithTimeout(t.Context(), 3*time.Minute)
	t.Cleanup(cancelLab)
	var writes, dumps atomic.Int32
	launch := func() func() {
		mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0"})
		must(err)
		must(RegisterIndexes(ctx, mgr.GetFieldIndexer()))
		device := dataplane.New(func() (dataplane.Session, error) {
			c, err := vppcnat.Connect(socket)
			if err != nil {
				return nil, err
			}
			return countedSession{c, &writes, &dumps}, nil
		}, time.Second)
		r := &VPPServiceReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Device: device, DeviceID: "goal008-lab"}
		must(r.SetupNamed(mgr, 2, "lab-"+string(uuid.NewUUID())))
		run, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- mgr.Start(run) }()
		return func() { cancel(); must(<-done); device.Close() }
	}
	shutdown := launch()
	t.Cleanup(func() { shutdown() })
	create := func(n int) (*network.VPPService, *discoveryv1.EndpointSlice) {
		name := fmt.Sprintf("lab%d", n)
		svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}}
		ep := &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", Labels: map[string]string{discoveryv1.LabelServiceName: name}}, AddressType: discoveryv1.AddressTypeIPv4, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"192.0.2.2"}}}}
		for _, proto := range []corev1.Protocol{corev1.ProtocolTCP, corev1.ProtocolUDP} {
			label := "p" + fmt.Sprint(len(ep.Ports))
			port := int32(8080)
			svc.Spec.Ports = append(svc.Spec.Ports, corev1.ServicePort{Name: label, Protocol: proto, Port: 18080})
			ep.Ports = append(ep.Ports, discoveryv1.EndpointPort{Name: &label, Protocol: &proto, Port: &port})
		}
		must(api.Create(ctx, svc))
		must(api.Create(ctx, ep))
		v := &network.VPPService{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("vip-198-19-0-%d", n)}, Spec: network.VPPServiceSpec{VIP: fmt.Sprintf("198.19.0.%d", n), ServiceRef: network.ServiceReference{Namespace: "default", Name: name}, LoadBalancer: network.LoadBalancerSpec{Algorithm: "Maglev"}}}
		must(api.Create(ctx, v))
		return v, ep
	}
	a, ep := create(81)
	b, _ := create(82)
	dump := func() []dataplane.Entry {
		dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		entries, err := probe.DumpEntries(dctx)
		must(err)
		return entries
	}
	wait := func(v *network.VPPService, ips ...string) {
		t.Helper()
		var backends []service.Backend
		for _, ip := range ips {
			backends = append(backends, service.Backend{Address: netip.MustParseAddr(ip), Port: 8080})
		}
		eventually(t, func() (bool, error) {
			if err := api.Get(ctx, client.ObjectKeyFromObject(v), v); err != nil {
				return false, err
			}
			seen := map[service.Protocol]bool{}
			for _, e := range dump() {
				if e.Key.VIP.String() != v.Spec.VIP {
					continue
				}
				if e.Unsupported || e.Recreate || e.Key.Port != 18080 || !slices.Equal(e.Backends, backends) {
					return false, fmt.Errorf("unexpected %+v", e)
				}
				seen[e.Key.Protocol] = true
			}
			if !seen[service.TCP] || !seen[service.UDP] || !meta.IsStatusConditionTrue(v.Status.Conditions, "Ready") || v.Status.BackendCount != int32(2*len(ips)) {
				return false, fmt.Errorf("status %+v", v.Status)
			}
			return true, nil
		})
		t.Log(v.Spec.VIP, ips, "writes", writes.Load())
	}
	wait(a, "192.0.2.2")
	wait(b, "192.0.2.2")
	if writes.Load() != 4 {
		t.Fatal("duplicate initial writes")
	}
	cli("show cnat translation")
	out, err := exec.Command("python3", "../../scripts/goal008/traffic.py").CombinedOutput()
	t.Log(string(out))
	must(err)
	for _, ips := range [][]string{{"192.0.2.2", "192.0.2.3"}, {"192.0.2.3"}, {"192.0.2.4"}} {
		ep.Endpoints = nil
		for _, ip := range ips {
			ep.Endpoints = append(ep.Endpoints, discoveryv1.Endpoint{Addresses: []string{ip}})
		}
		must(api.Update(ctx, ep))
		wait(a, ips...)
		wait(b, "192.0.2.2")
	}
	shutdown()
	shutdown = func() {}
	before := dumps.Load()
	shutdown = launch()
	eventually(t, func() (bool, error) { return dumps.Load() >= before+2, nil })
	wait(a, "192.0.2.4")
	wait(b, "192.0.2.2")
	if writes.Load() != 10 {
		t.Fatalf("unexpected writes %d", writes.Load())
	}
	tr := service.Translation{Key: service.TranslationKey{VIP: netip.MustParseAddr(a.Spec.VIP), Protocol: service.TCP, Port: 18080}, Backends: []service.Backend{{Address: netip.MustParseAddr("192.0.2.5"), Port: 8080}}}
	must(probe.Upsert(ctx, tr))
	wait(a, "192.0.2.4")
	if writes.Load() != 11 {
		t.Fatal("drift not repaired exactly once")
	}
	tr.Key.VIP = netip.MustParseAddr("198.19.0.83")
	id, err := probe.UpsertID(ctx, tr)
	must(err)
	foreign, _ := create(83)
	eventually(t, func() (bool, error) {
		err := api.Get(ctx, client.ObjectKeyFromObject(foreign), foreign)
		return meta.IsStatusConditionFalse(foreign.Status.Conditions, "Applied") && !ownsDevice(foreign), err
	})
	must(api.Delete(ctx, foreign))
	found := false
	for _, e := range dump() {
		if e.ID == id && e.Key == tr.Key && slices.Equal(e.Backends, tr.Backends) {
			found = true
		}
	}
	if !found || len(dump()) != 5 {
		t.Fatal("unknown translation touched")
	}
	must(probe.DeleteID(ctx, id))
	stop()
	eventually(t, func() (bool, error) {
		err := api.Get(ctx, client.ObjectKeyFromObject(a), a)
		return meta.IsStatusConditionFalse(a.Status.Conditions, "Ready"), err
	})
	start()
	wait(a, "192.0.2.4")
	wait(b, "192.0.2.2")
	deleted := func(v *network.VPPService) {
		eventually(t, func() (bool, error) {
			err := api.Get(ctx, client.ObjectKeyFromObject(v), v)
			return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
		})
	}
	must(api.Delete(ctx, a))
	deleted(a)
	wait(b, "192.0.2.2")
	if len(dump()) != 2 || writes.Load() != 17 {
		t.Fatal("scoped delete")
	}
	stop()
	must(api.Delete(ctx, b))
	eventually(t, func() (bool, error) {
		err := api.Get(ctx, client.ObjectKeyFromObject(b), b)
		cond := meta.FindStatusCondition(b.Status.Conditions, "Ready")
		return cond != nil && cond.Reason == "CleanupFailed" && controllerutil.ContainsFinalizer(b, DeviceFinalizer), err
	})
	start()
	deleted(b)
	if len(dump()) != 0 {
		t.Fatal("residual translations")
	}
	t.Log("final dump empty", "writes", writes.Load(), "dumps", dumps.Load())
}
