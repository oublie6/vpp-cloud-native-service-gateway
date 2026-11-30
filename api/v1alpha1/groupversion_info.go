// Package v1alpha1 defines the VPP control plane API.
// +kubebuilder:object:generate=true
// +groupName=networking.vpp.example.io
package v1alpha1

import (
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

var GroupVersion = schema.GroupVersion{Group: "networking.vpp.example.io", Version: "v1alpha1"}

var SchemeBuilder = &scheme.Builder{GroupVersion: GroupVersion}

var AddToScheme = SchemeBuilder.AddToScheme

func init() {
	SchemeBuilder.Register(&VPPService{}, &VPPServiceList{})
}
