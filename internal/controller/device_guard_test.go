package controller

import (
	"context"
	"testing"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/dataplane"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/service"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestDeviceStaleEndpointsAndRecreatedService(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := network.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "s", UID: "first"}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}}}
	port := int32(8080)
	ep := &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "a", UID: "slice", Labels: map[string]string{discoveryv1.LabelServiceName: "s"}}, AddressType: discoveryv1.AddressTypeIPv4, Ports: []discoveryv1.EndpointPort{{Port: &port}}, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"192.0.2.3"}}}}
	v := &network.VPPService{ObjectMeta: metav1.ObjectMeta{Name: "vip-198-19-0-81", UID: "one"}, Spec: network.VPPServiceSpec{VIP: "198.19.0.81", ServiceRef: network.ServiceReference{Namespace: "default", Name: "s"}}, Status: network.VPPServiceStatus{ServiceUID: svc.UID}}
	api := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(v).WithObjects(svc, v, ep).WithIndex(&discoveryv1.EndpointSlice{}, EndpointIndex, endpointKeys).Build()
	dev := &lifecycleDevice{entries: map[service.TranslationKey]dataplane.Entry{}, check: func(context.Context) error { return nil }}
	m := dataplane.New(func() (dataplane.Session, error) { return dev, nil }, 1)
	defer m.Close()
	r := VPPServiceReconciler{Client: api, APIReader: api, Device: m, DeviceID: "lab"}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(v)}
	sync := func() {
		t.Helper()
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	sync()
	sync()
	if dev.count() != 1 {
		t.Fatal("missing initial translation")
	}
	// 索引暂时漏掉 EndpointSlice 时，不能按零后端清理。
	r.Client = staleEndpoints{api}
	if _, err := r.Reconcile(ctx, req); err == nil || dev.count() != 1 {
		t.Fatalf("stale cache accepted: %v", err)
	}
	r.Client = api
	if err := api.Delete(ctx, svc); err != nil {
		t.Fatal(err)
	}
	svc.UID = "second"
	svc.ResourceVersion = ""
	if err := api.Create(ctx, svc); err != nil {
		t.Fatal(err)
	}
	sync()
	sync()
	var got network.VPPService
	if err := api.Get(ctx, req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	if dev.count() != 0 || ownsDevice(&got) || got.Status.ServiceUID != "first" || !meta.IsStatusConditionFalse(got.Status.Conditions, "ResolvedRefs") {
		t.Fatalf("unexpected rebind %+v", got.Status)
	}
}

type staleEndpoints struct{ client.Client }

func (c staleEndpoints) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*discoveryv1.EndpointSliceList); ok {
		return nil
	}
	return c.Client.List(ctx, list, opts...)
}
