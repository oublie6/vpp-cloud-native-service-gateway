package controller

import (
	"testing"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestCanonicalName(t *testing.T) {
	for _, tc := range []struct {
		vip  string
		name string
	}{
		{"198.19.0.20", "vip-198-19-0-20"},
		{"198.18.0.20", ""},
		{"198.19.256.1", ""},
		{"198.19.00.20", ""},
		{"::ffff:198.19.0.20", ""},
	} {
		name, ok := canonicalName(tc.vip)
		if name != tc.name || ok != (tc.name != "") {
			t.Errorf("canonicalName(%q) = %q, %v", tc.vip, name, ok)
		}
	}
}

func TestIndexesAndValidation(t *testing.T) {
	v := &network.VPPService{
		ObjectMeta: metav1.ObjectMeta{Name: "vip-198-19-0-20"},
		Spec: network.VPPServiceSpec{
			VIP:        "198.19.0.20",
			ServiceRef: network.ServiceReference{Namespace: "test", Name: "echo"},
		},
	}
	if err := validateResource(v); err != nil {
		t.Fatal(err)
	}
	if keys := serviceRefKeys(v); len(keys) != 1 || keys[0] != "test/echo" {
		t.Fatalf("unexpected reference index: %v", keys)
	}
	v.Name = "wrong"
	if err := validateResource(v); err == nil {
		t.Fatal("noncanonical name accepted")
	}
	slice := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{Namespace: "test", Labels: map[string]string{discoveryv1.LabelServiceName: "echo"}},
	}
	if keys := endpointKeys(slice); len(keys) != 1 || keys[0] != "test/echo" {
		t.Fatalf("unexpected endpoint index: %v", keys)
	}
	delete(slice.Labels, discoveryv1.LabelServiceName)
	if keys := endpointKeys(slice); len(keys) != 0 {
		t.Fatalf("unassociated slice indexed: %v", keys)
	}
}
