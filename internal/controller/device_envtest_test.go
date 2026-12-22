package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/dataplane"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/service"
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

type lifecycleDevice struct {
	mu          sync.Mutex
	entries     map[service.TranslationKey]dataplane.Entry
	unavailable bool
	nextID      uint32
	check       func(context.Context) error
}

func (d *lifecycleDevice) DumpEntries(context.Context) ([]dataplane.Entry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unavailable {
		return nil, errors.New("device unavailable")
	}
	var entries []dataplane.Entry
	for _, e := range d.entries {
		entries = append(entries, e)
	}
	return entries, nil
}
func (d *lifecycleDevice) UpsertID(ctx context.Context, tr service.Translation) (uint32, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unavailable {
		return 0, errors.New("device unavailable")
	}
	if err := d.check(ctx); err != nil {
		return 0, err
	}
	d.nextID++
	d.entries[tr.Key] = dataplane.Entry{Translation: tr, ID: d.nextID}
	return d.nextID, nil
}
func (d *lifecycleDevice) DeleteID(_ context.Context, id uint32) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unavailable {
		return errors.New("device unavailable")
	}
	for key, entry := range d.entries {
		if entry.ID == id {
			delete(d.entries, key)
			return nil
		}
	}
	return fmt.Errorf("missing translation ID %d", id)
}
func (*lifecycleDevice) Close() {}
func (d *lifecycleDevice) setUnavailable(value bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.unavailable = value
}
func (d *lifecycleDevice) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.entries)
}

// 首次账本更新前提交并发元数据，使 API Server 真正拒绝过期 RV。
type staleReservation struct {
	client.Client
	injected atomic.Bool
	conflict atomic.Bool
}

func (c *staleReservation) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if obj.GetAnnotations()[ClaimAnnotation] != "" && c.injected.CompareAndSwap(false, true) {
		next := obj.(*network.VPPService).DeepCopy()
		next.Annotations = map[string]string{"other": "preserve"}
		next.Finalizers = nil
		if err := c.Client.Update(ctx, next); err != nil {
			return err
		}
		err := c.Client.Update(ctx, obj, opts...)
		c.conflict.Store(apierrors.IsConflict(err))
		return err
	}
	return c.Client.Update(ctx, obj, opts...)
}

func TestDeviceFinalizerLifecycle(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("envtest assets required")
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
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
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := RegisterIndexes(ctx, mgr.GetFieldIndexer()); err != nil {
		t.Fatal(err)
	}
	crKey := client.ObjectKey{Name: "vip-198-19-0-93"}
	fake := &lifecycleDevice{entries: map[service.TranslationKey]dataplane.Entry{}}
	cas := &staleReservation{Client: mgr.GetClient()}
	writes := &conflictStatusClient{Client: cas}
	var once sync.Once
	fake.check = func(ctx context.Context) error {
		var v network.VPPService
		if err := api.Get(ctx, crKey, &v); err != nil {
			return err
		}
		once.Do(func() { writes.once.Store(true) })
		if !cas.conflict.Load() || v.Annotations["other"] != "preserve" {
			return errors.New("CAS conflict lost")
		}
		if !controllerutil.ContainsFinalizer(&v, DeviceFinalizer) || v.Annotations[ClaimAnnotation] == "" {
			return errors.New("device write before durable ledger/finalizer")
		}
		return nil
	}
	device := dataplane.New(func() (dataplane.Session, error) { return fake, nil }, 20*time.Millisecond)
	t.Cleanup(device.Close)
	r := &VPPServiceReconciler{Client: writes, APIReader: mgr.GetAPIReader(), Device: device, DeviceID: "envtest-device"}
	if err := r.SetupNamed(mgr, 2, "vpp-service-"+string(uuid.NewUUID())); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("manager did not stop")
		}
	})
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "goal008"}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "udp", Protocol: corev1.ProtocolUDP, Port: 8080}}}}
	if err := api.Create(ctx, svc); err != nil {
		t.Fatal(err)
	}
	name, proto, port := "udp", corev1.ProtocolUDP, int32(8080)
	slice := &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "goal008", Labels: map[string]string{discoveryv1.LabelServiceName: svc.Name}, OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "Service", Name: svc.Name, UID: svc.UID}}}, AddressType: discoveryv1.AddressTypeIPv4, Ports: []discoveryv1.EndpointPort{{Name: &name, Protocol: &proto, Port: &port}}, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"192.0.2.93"}}}}
	if err := api.Create(ctx, slice); err != nil {
		t.Fatal(err)
	}
	v := &network.VPPService{ObjectMeta: metav1.ObjectMeta{Name: crKey.Name}, Spec: network.VPPServiceSpec{VIP: "198.19.0.93", ServiceRef: network.ServiceReference{Namespace: svc.Namespace, Name: svc.Name}, LoadBalancer: network.LoadBalancerSpec{Algorithm: "Maglev"}}}
	if err := api.Create(ctx, v); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) {
		if err := api.Get(ctx, crKey, v); err != nil {
			return false, err
		}
		return meta.IsStatusConditionTrue(v.Status.Conditions, "Ready") && v.Status.AppliedHash == v.Status.DesiredHash && fake.count() == 1, nil
	})
	if writes.once.Load() || !cas.conflict.Load() {
		t.Fatal("conflicts not exercised")
	}
	if err := api.Delete(ctx, slice); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) {
		err := api.Get(ctx, crKey, v)
		return fake.count() == 0 && !ownsDevice(v) && meta.IsStatusConditionFalse(v.Status.Conditions, "Ready") && meta.IsStatusConditionTrue(v.Status.Conditions, "Verified"), err
	})
	svc.Spec.Ports[0].Port = 9090
	if err := api.Update(ctx, svc); err != nil {
		t.Fatal(err)
	}
	slice.ResourceVersion = ""
	slice.UID = ""
	if err := api.Create(ctx, slice); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) {
		err := api.Get(ctx, crKey, v)
		claim, e := r.claims(v)
		return e == nil && len(claim.Keys) == 1 && claim.Keys[0].Port == 9090 && fake.count() == 1 && meta.IsStatusConditionTrue(v.Status.Conditions, "Ready"), err
	})
	fake.setUnavailable(true)
	if err := api.Delete(ctx, v); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) {
		if err := api.Get(ctx, crKey, v); err != nil {
			return false, err
		}
		return !v.DeletionTimestamp.IsZero() && controllerutil.ContainsFinalizer(v, DeviceFinalizer), nil
	})
	// Observe that the API object is retained during failed cleanup.
	time.Sleep(300 * time.Millisecond)
	if err := api.Get(ctx, crKey, v); err != nil || fake.count() != 1 {
		t.Fatalf("unavailable device cleanup removed ownership: %v", err)
	}
	fake.setUnavailable(false)
	eventually(t, func() (bool, error) {
		err := api.Get(ctx, crKey, v)
		return apierrors.IsNotFound(err) && fake.count() == 0, client.IgnoreNotFound(err)
	})
	t.Log("real API persisted claims before fake device write; failed cleanup retained finalizer; retry verified deletion")
}

func TestMissingLedgerIdentity(t *testing.T) {
	r := &VPPServiceReconciler{DeviceID: "lab"}
	for _, raw := range []string{`{"keys":[{}]}`, `{"uid":"one","keys":[{}]}`, `{"device":"lab","keys":[{}]}`, `{"device":"lab","uid":"other","keys":[{}]}`} {
		v := &network.VPPService{ObjectMeta: metav1.ObjectMeta{UID: "one", Finalizers: []string{DeviceFinalizer}, Annotations: map[string]string{ClaimAnnotation: raw}}}
		if _, err := r.claims(v); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
