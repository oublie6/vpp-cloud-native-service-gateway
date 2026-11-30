// Code generated scaffold; regenerate with make generate and verify.
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func (in *VPPService) DeepCopyInto(out *VPPService) {
	*out = *in
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *VPPService) DeepCopy() *VPPService {
	if in == nil {
		return nil
	}
	out := new(VPPService)
	in.DeepCopyInto(out)
	return out
}

func (in *VPPService) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *VPPServiceList) DeepCopyInto(out *VPPServiceList) {
	*out = *in
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]VPPService, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *VPPServiceList) DeepCopy() *VPPServiceList {
	if in == nil {
		return nil
	}
	out := new(VPPServiceList)
	in.DeepCopyInto(out)
	return out
}

func (in *VPPServiceList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *VPPServiceStatus) DeepCopyInto(out *VPPServiceStatus) {
	*out = *in
	if in.Conditions != nil {
		out.Conditions = make([]metav1.Condition, len(in.Conditions))
		copy(out.Conditions, in.Conditions)
	}
}
