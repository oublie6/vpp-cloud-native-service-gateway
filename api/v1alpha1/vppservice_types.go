package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type ServiceReference struct {
	// +kubebuilder:validation:MinLength=1
	Namespace string `json:"namespace"`
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

type LoadBalancerSpec struct {
	// +kubebuilder:default=Maglev
	// +kubebuilder:validation:Enum=Maglev
	Algorithm string `json:"algorithm"`
}

// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec is immutable"
type VPPServiceSpec struct {
	// +kubebuilder:validation:Pattern=`^198\.19\.[0-9]{1,3}\.[0-9]{1,3}$`
	VIP string `json:"vip"`

	ServiceRef ServiceReference `json:"serviceRef"`

	// +kubebuilder:default={algorithm:Maglev}
	// +optional
	LoadBalancer LoadBalancerSpec `json:"loadBalancer,omitempty"`

	// SourceUID is set only for resources generated from a native Service.
	// An empty value denotes a resource declared explicitly by an administrator.
	// +optional
	SourceUID types.UID `json:"sourceUID,omitempty"`
}

type VPPServiceStatus struct {
	ObservedGeneration int64     `json:"observedGeneration,omitempty"`
	ServiceUID         types.UID `json:"serviceUID,omitempty"`
	DesiredHash        string    `json:"desiredHash,omitempty"`
	AppliedHash        string    `json:"appliedHash,omitempty"`
	BackendCount       int32     `json:"backendCount,omitempty"`
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster,shortName=vpps
// +kubebuilder:subresource:status
// +kubebuilder:selectablefield:JSONPath=".spec.serviceRef.namespace"
// +kubebuilder:selectablefield:JSONPath=".spec.serviceRef.name"
type VPPService struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   VPPServiceSpec   `json:"spec"`
	Status VPPServiceStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type VPPServiceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []VPPService `json:"items"`
}
