package controller

import (
	"context"
	"fmt"
	"time"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/kube"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type NativeServiceReconciler struct {
	client.Client
	APIReader         client.Reader
	AllowedNamespaces map[string]bool
}

func (r *NativeServiceReconciler) SetupWithManager(mgr ctrl.Manager, workers int) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("native-service").
		For(&corev1.Service{}).
		Watches(&network.VPPService{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
			v := obj.(*network.VPPService)
			return []reconcile.Request{{NamespacedName: client.ObjectKey{Namespace: v.Spec.ServiceRef.Namespace, Name: v.Spec.ServiceRef.Name}}}
		}), builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		WithOptions(controller.Options{MaxConcurrentReconciles: workers}).
		Complete(r)
}

func (r *NativeServiceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var svc corev1.Service
	err := r.APIReader.Get(ctx, req.NamespacedName, &svc)
	if err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, err
	}
	var target, vip string
	if err == nil && svc.DeletionTimestamp.IsZero() && r.AllowedNamespaces[svc.Namespace] {
		vip = svc.Annotations[kube.VIPAnnotation]
		target, _ = canonicalName(vip)
		if target != "" {
			if _, err := kube.BuildDesired([]*corev1.Service{&svc}, nil); err != nil {
				target = ""
			}
		}
	}
	var resources network.VPPServiceList
	if err := r.List(ctx, &resources, client.MatchingFields{ServiceRefIndex: refKey(req.Namespace, req.Name)}); err != nil {
		return ctrl.Result{}, err
	}
	for _, item := range resources.Items {
		if item.Spec.SourceUID == "" {
			continue
		}
		var current network.VPPService
		if err := r.APIReader.Get(ctx, client.ObjectKey{Name: item.Name}, &current); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return ctrl.Result{}, err
		}
		if current.UID != item.UID || current.Spec.SourceUID == "" ||
			current.Spec.ServiceRef.Namespace != req.Namespace || current.Spec.ServiceRef.Name != req.Name {
			continue
		}
		if current.Name == target && current.Spec.SourceUID == svc.UID {
			continue
		}
		// 删除前确认 Service 状态没有变化；UID/RV precondition 防止删除重建后的资源。
		var latest corev1.Service
		readErr := r.APIReader.Get(ctx, req.NamespacedName, &latest)
		if readErr != nil && !apierrors.IsNotFound(readErr) {
			return ctrl.Result{}, readErr
		}
		if (err == nil) != (readErr == nil) || (readErr == nil && (latest.UID != svc.UID || latest.ResourceVersion != svc.ResourceVersion)) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		if current.DeletionTimestamp.IsZero() {
			uid, rv := current.UID, current.ResourceVersion
			if err := r.Delete(ctx, &current, client.Preconditions{UID: &uid, ResourceVersion: &rv}); err != nil && !apierrors.IsNotFound(err) {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	if target == "" {
		return ctrl.Result{}, nil
	}
	var latest corev1.Service
	if err := r.APIReader.Get(ctx, req.NamespacedName, &latest); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if latest.UID != svc.UID || latest.ResourceVersion != svc.ResourceVersion {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	obj := &network.VPPService{
		ObjectMeta: metav1.ObjectMeta{Name: target},
		Spec: network.VPPServiceSpec{
			VIP: vip,
			ServiceRef: network.ServiceReference{
				Namespace: svc.Namespace,
				Name:      svc.Name,
			},
			LoadBalancer: network.LoadBalancerSpec{Algorithm: "Maglev"},
			SourceUID:    svc.UID,
		},
	}
	// Avoid a failed Create RPC on every unrelated Service update.
	var existing network.VPPService
	if err := r.APIReader.Get(ctx, client.ObjectKey{Name: target}, &existing); err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
		if err := r.Create(ctx, obj); err == nil {
			return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
		} else if !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, err
		}
		if err := r.APIReader.Get(ctx, client.ObjectKey{Name: target}, &existing); err != nil {
			return ctrl.Result{}, err
		}
	}
	if existing.Spec != obj.Spec || !existing.DeletionTimestamp.IsZero() {
		ctrl.LoggerFrom(ctx).Info("VIP ownership conflict", "vip", vip, "service", req.String())
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}
	return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
}

func validateResource(v *network.VPPService) error {
	name, ok := canonicalName(v.Spec.VIP)
	if !ok || name != v.Name || v.Namespace != "" {
		return fmt.Errorf("invalid VIP or canonical resource name")
	}
	if v.Spec.ServiceRef.Namespace == "" || v.Spec.ServiceRef.Name == "" {
		return fmt.Errorf("invalid Service reference")
	}
	if a := v.Spec.LoadBalancer.Algorithm; a != "" && a != "Maglev" {
		return fmt.Errorf("unsupported load-balancing algorithm %q", a)
	}
	if len(v.OwnerReferences) != 0 {
		return fmt.Errorf("VPPService does not support owner references")
	}
	return nil
}
