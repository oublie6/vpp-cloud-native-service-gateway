package acceptance_test

import (
	"testing"
	"time"

	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/kube"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestRound2DesiredOwnerMatrix(t *testing.T) {
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "test", Name: "target", UID: "new", Annotations: map[string]string{kube.VIPAnnotation: "198.19.0.80"}}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "udp", Protocol: corev1.ProtocolUDP, Port: 8080}}}}
	name, proto, port := "udp", corev1.ProtocolUDP, int32(8080)
	match := metav1.OwnerReference{APIVersion: "v1", Kind: "Service", Name: "target", UID: "new"}
	for _, tc := range []struct {
		name     string
		label    string
		owners   []metav1.OwnerReference
		deleting bool
		want     int
	}{
		{name: "valid owner", label: "target", owners: []metav1.OwnerReference{match}, want: 1},
		{name: "manual ownerless", label: "target", want: 1},
		{name: "old UID", label: "target", owners: []metav1.OwnerReference{{APIVersion: "v1", Kind: "Service", Name: "target", UID: "old"}}},
		{name: "foreign service", label: "target", owners: []metav1.OwnerReference{{APIVersion: "v1", Kind: "Service", Name: "foreign", UID: "foreign"}}},
		{name: "wrong API version", label: "target", owners: []metav1.OwnerReference{{APIVersion: "other/v1", Kind: "Service", Name: "target", UID: "new"}}},
		{name: "two conflicting owners", label: "target", owners: []metav1.OwnerReference{match, {APIVersion: "v1", Kind: "Service", Name: "foreign", UID: "foreign"}}},
		{name: "non Service owner", label: "target", owners: []metav1.OwnerReference{{APIVersion: "example.io/v1", Kind: "Other", Name: "other", UID: "other"}}, want: 1},
		{name: "label mismatch", label: "foreign", owners: []metav1.OwnerReference{match}},
		{name: "deleting slice", label: "target", owners: []metav1.OwnerReference{match}, deleting: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slice := &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: "test", Name: "slice", Labels: map[string]string{discoveryv1.LabelServiceName: tc.label}, OwnerReferences: tc.owners}, AddressType: discoveryv1.AddressTypeIPv4, Ports: []discoveryv1.EndpointPort{{Name: &name, Protocol: &proto, Port: &port}}, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"192.0.2.80"}}}}
			if tc.deleting {
				now := metav1.NewTime(time.Now())
				slice.DeletionTimestamp = &now
			}
			got, err := kube.BuildDesired([]*corev1.Service{svc}, []*discoveryv1.EndpointSlice{slice})
			if err != nil || len(got) != 1 || len(got[0].Backends) != tc.want {
				t.Fatalf("desired=%+v err=%v, want %d backends", got, err, tc.want)
			}
		})
	}
}
