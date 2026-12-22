package acceptance_test

import (
	"context"
	"os"
	"testing"
	"time"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	gatewaycontroller "github.com/oublie6/vpp-cloud-native-service-gateway/internal/controller"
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
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

type staleListClient struct{ client.Client }

func (c staleListClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if v, ok := list.(*network.VPPServiceList); ok {
		v.Items = nil
		return nil
	}
	return c.Client.List(ctx, list, opts...)
}

func TestAcceptanceStaleCacheOrphan(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := network.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "test", Name: "target", UID: "service-uid"}}
	stale := &network.VPPService{ObjectMeta: metav1.ObjectMeta{Name: "vip-198-19-0-60", UID: "cr-uid"}, Spec: network.VPPServiceSpec{VIP: "198.19.0.60", ServiceRef: network.ServiceReference{Namespace: "test", Name: "target"}, SourceUID: svc.UID, LoadBalancer: network.LoadBalancerSpec{Algorithm: "Maglev"}}}
	api := fake.NewClientBuilder().WithScheme(scheme).WithObjects(svc, stale).
		WithIndex(&network.VPPService{}, gatewaycontroller.SourceNamespaceField, func(o client.Object) []string {
			return []string{o.(*network.VPPService).Spec.ServiceRef.Namespace}
		}).
		WithIndex(&network.VPPService{}, gatewaycontroller.SourceNameField, func(o client.Object) []string {
			return []string{o.(*network.VPPService).Spec.ServiceRef.Name}
		}).Build()
	r := &gatewaycontroller.NativeServiceReconciler{Client: staleListClient{api}, APIReader: api, AllowedNamespaces: map[string]bool{"test": true}}
	result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)})
	if err != nil {
		t.Fatal(err)
	}
	var got network.VPPService
	if err := api.Get(ctx, client.ObjectKeyFromObject(stale), &got); !apierrors.IsNotFound(err) {
		t.Fatalf("orphan retained despite authoritative read: %v", err)
	}
	if result.RequeueAfter <= 0 {
		t.Fatal("expected follow-up after orphan cleanup")
	}
	t.Log("stale cache omission repaired through direct scoped API query")
}

func TestAcceptanceForeignEndpointOwner(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("envtest assets required; run with KUBEBUILDER_ASSETS")
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer env.Stop()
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
	if err := gatewaycontroller.RegisterIndexes(ctx, mgr.GetFieldIndexer()); err != nil {
		t.Fatal(err)
	}
	r := &gatewaycontroller.VPPServiceReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Planner: gatewaycontroller.LogPlanner{}}
	if err := r.SetupNamed(mgr, 4, "vpp-service-"+string(uuid.NewUUID())); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	defer func() { cancel(); <-done }()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "acceptance"}}
	if err := api.Create(ctx, ns); err != nil {
		t.Fatal(err)
	}
	mkSvc := func(name string) *corev1.Service {
		s := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: ns.Name, Name: name}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "udp", Protocol: corev1.ProtocolUDP, Port: 8080}}}}
		if err := api.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	target := mkSvc("target")
	foreign := mkSvc("foreign")
	v := &network.VPPService{ObjectMeta: metav1.ObjectMeta{Name: "vip-198-19-0-50"}, Spec: network.VPPServiceSpec{VIP: "198.19.0.50", ServiceRef: network.ServiceReference{Namespace: ns.Name, Name: target.Name}, LoadBalancer: network.LoadBalancerSpec{Algorithm: "Maglev"}}}
	if err := api.Create(ctx, v); err != nil {
		t.Fatal(err)
	}
	name := "udp"
	port := int32(8080)
	proto := corev1.ProtocolUDP
	sl := &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: ns.Name, Name: "foreign-slice", Labels: map[string]string{discoveryv1.LabelServiceName: target.Name}, OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "Service", Name: foreign.Name, UID: foreign.UID}}}, AddressType: discoveryv1.AddressTypeIPv4, Ports: []discoveryv1.EndpointPort{{Name: &name, Port: &port, Protocol: &proto}}, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"192.0.2.50"}}}}
	if err := api.Create(ctx, sl); err != nil {
		t.Fatal(err)
	}
	// A valid slice forces a positive plan update, proving the cache processed
	// the endpoints; the foreign slice must not inflate the backend count.
	valid := sl.DeepCopy()
	valid.ObjectMeta = metav1.ObjectMeta{Namespace: ns.Name, Name: "valid-slice", Labels: map[string]string{discoveryv1.LabelServiceName: target.Name}, OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "Service", Name: target.Name, UID: target.UID}}}
	valid.Endpoints = []discoveryv1.Endpoint{{Addresses: []string{"192.0.2.51"}}}
	if err := api.Create(ctx, valid); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if err := api.Get(ctx, client.ObjectKeyFromObject(v), v); err == nil && meta.IsStatusConditionTrue(v.Status.Conditions, "Planned") && v.Status.BackendCount == 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if v.Status.BackendCount != 1 || !meta.IsStatusConditionTrue(v.Status.Conditions, "Planned") {
		t.Fatalf("expected one valid backend, status=%+v", v.Status)
	}
	if err := api.Delete(ctx, valid); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if err := api.Get(ctx, client.ObjectKeyFromObject(v), v); err == nil && meta.IsStatusConditionTrue(v.Status.Conditions, "Planned") && v.Status.BackendCount == 0 {
			t.Log("valid backend removed; foreign-owned slice never contributes to final desired state")
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("foreign backend not excluded; status=%+v", v.Status)
}
