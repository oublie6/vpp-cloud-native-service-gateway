package controller

import (
	"context"
	"net/netip"
	"strings"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/service"
	discoveryv1 "k8s.io/api/discovery/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	ServiceRefIndex = "vpp.serviceRef"
	EndpointIndex   = "vpp.endpointService"
)

func refKey(namespace, name string) string {
	return namespace + "/" + name
}

func canonicalName(vip string) (string, bool) {
	ip, err := netip.ParseAddr(vip)
	if err != nil || !ip.Is4() || ip.String() != vip || !service.IsManagedVIP(ip) {
		return "", false
	}
	return "vip-" + strings.ReplaceAll(vip, ".", "-"), true
}

func serviceRefKeys(obj client.Object) []string {
	v := obj.(*network.VPPService)
	return []string{refKey(v.Spec.ServiceRef.Namespace, v.Spec.ServiceRef.Name)}
}

func endpointKeys(obj client.Object) []string {
	s := obj.(*discoveryv1.EndpointSlice)
	name := s.Labels[discoveryv1.LabelServiceName]
	if name == "" {
		return nil
	}
	return []string{refKey(s.Namespace, name)}
}

func RegisterIndexes(ctx context.Context, index client.FieldIndexer) error {
	if err := index.IndexField(ctx, &network.VPPService{}, ServiceRefIndex, serviceRefKeys); err != nil {
		return err
	}
	return index.IndexField(ctx, &discoveryv1.EndpointSlice{}, EndpointIndex, endpointKeys)
}
