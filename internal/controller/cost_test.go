package controller

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/dataplane"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/service"
	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// 只把索引 List 交给内存客户端，直接读取、CAS 和 status 走真实 apiserver。
type indexedClient struct {
	client.Client
	index client.Reader
}

func (c indexedClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	return c.index.List(ctx, list, opts...)
}

type apiCalls struct{ get, list, put, patch, other atomic.Int64 }
type countedTransport struct {
	http.RoundTripper
	calls *apiCalls
}

func (c countedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.Method {
	case "GET":
		if strings.HasSuffix(r.URL.Path, "/endpointslices") {
			c.calls.list.Add(1)
		} else {
			c.calls.get.Add(1)
		}
	case "PUT":
		c.calls.put.Add(1)
	case "PATCH":
		c.calls.patch.Add(1)
	default:
		c.calls.other.Add(1)
	}
	return c.RoundTripper.RoundTrip(r)
}

func TestSteadyCost(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("envtest assets required")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	must(err)
	defer func() { must(env.Stop()) }()
	var calls apiCalls
	cfg.Wrap(func(rt http.RoundTripper) http.RoundTripper { return countedTransport{rt, &calls} })
	cfg.QPS = -1
	scheme := kruntime.NewScheme()
	must(clientgoscheme.AddToScheme(scheme))
	must(network.AddToScheme(scheme))
	api, err := client.New(cfg, client.Options{Scheme: scheme})
	must(err)
	ctx := t.Context()
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cost"}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}}}
	port := int32(8080)
	ep := &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cost", Labels: map[string]string{discoveryv1.LabelServiceName: "cost"}}, AddressType: discoveryv1.AddressTypeIPv4, Ports: []discoveryv1.EndpointPort{{Port: &port}}, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"192.0.2.3"}}}}
	v := &network.VPPService{ObjectMeta: metav1.ObjectMeta{Name: "vip-198-19-0-80"}, Spec: network.VPPServiceSpec{VIP: "198.19.0.80", ServiceRef: network.ServiceReference{Namespace: "default", Name: "cost"}, LoadBalancer: network.LoadBalancerSpec{Algorithm: "Maglev"}}}
	must(api.Create(ctx, svc))
	must(api.Create(ctx, ep))
	must(api.Create(ctx, v))
	idx := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ep).WithIndex(&discoveryv1.EndpointSlice{}, EndpointIndex, endpointKeys).Build()
	reg := prometheus.NewRegistry()
	dataplane.RegisterMetrics(reg)
	stats := func() map[string]float64 {
		out := map[string]float64{}
		families, err := reg.Gather()
		must(err)
		for _, f := range families {
			for _, m := range f.Metric {
				name := f.GetName()
				if h := m.Histogram; h != nil {
					for _, l := range m.Label {
						if l.GetName() == "operation" {
							name += "_" + l.GetValue()
						}
					}
					out[name] += h.GetSampleSum()
					out[name+"_count"] += float64(h.GetSampleCount())
				}
			}
		}
		return out
	}
	dev := &lifecycleDevice{entries: map[service.TranslationKey]dataplane.Entry{}, check: func(context.Context) error { return nil }}
	mgr := dataplane.New(func() (dataplane.Session, error) { return dev, nil }, time.Hour)
	defer mgr.Close()
	r := VPPServiceReconciler{Client: indexedClient{api, idx}, APIReader: api, Device: mgr, DeviceID: "cost"}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(v)}
	run := func() { _, err := r.Reconcile(ctx, req); must(err) }
	run()
	run()
	// 进程重启后初次 dump，确保进入 Verified 稳态。
	mgr.Close()
	mgr = dataplane.New(func() (dataplane.Session, error) { return dev, nil }, time.Hour)
	defer mgr.Close()
	r.Device = mgr
	run()
	must(api.Get(ctx, req.NamespacedName, v))
	if !meta.IsStatusConditionTrue(v.Status.Conditions, "Ready") {
		t.Fatal(v.Status)
	}
	before := stats()
	calls.get.Store(0)
	calls.list.Store(0)
	calls.put.Store(0)
	calls.patch.Store(0)
	calls.other.Store(0)
	const n = 100
	var durations [n]time.Duration
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	start := time.Now()
	for i := range n {
		now := time.Now()
		run()
		durations[i] = time.Since(now)
	}
	elapsed := time.Since(start)
	runtime.ReadMemStats(&b)
	after := stats()
	slices.Sort(durations[:])
	for k, v := range before {
		after[k] -= v
	}
	t.Logf("n=%d get=%d list=%d put=%d patch=%d other=%d qps=%.2f p50=%s p95=%s p99=%s alloc/op=%d B/op=%d gc=%d goroutines=%d metrics=%s", n, calls.get.Load(), calls.list.Load(), calls.put.Load(), calls.patch.Load(), calls.other.Load(), n/elapsed.Seconds(), durations[49], durations[94], durations[98], (b.Mallocs-a.Mallocs)/n, (b.TotalAlloc-a.TotalAlloc)/n, b.NumGC-a.NumGC, runtime.NumGoroutine(), fmt.Sprint(after))
	if calls.get.Load() != 4*n || calls.list.Load() != n {
		t.Fatal("steady API budget or authorization changed")
	}
	if calls.put.Load()+calls.patch.Load()+calls.other.Load() != 0 || dev.nextID != 1 || after["vpp_rpc_seconds_dump_count"] != 0 {
		t.Fatal("unexpected steady operation")
	}
}
