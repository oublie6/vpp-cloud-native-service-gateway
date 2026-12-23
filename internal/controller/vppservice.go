package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"time"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/dataplane"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/kube"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/service"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// Planner has no device write capability. Implementations must be concurrency-safe.
type Planner interface {
	Plan(context.Context, client.ObjectKey, []service.Service) error
}

type LogPlanner struct{}

func (LogPlanner) Plan(ctx context.Context, key client.ObjectKey, desired []service.Service) error {
	ctrl.LoggerFrom(ctx).Info("planned VPPService (no device writes)", "resource", key.String(), "translations", len(desired))
	return nil
}

type VPPServiceReconciler struct {
	client.Client
	APIReader         client.Reader
	Planner           Planner
	Device            *dataplane.Manager
	DeviceID          string
	AllowedNamespaces map[string]bool
}

func (r *VPPServiceReconciler) requests(ctx context.Context, key string) []reconcile.Request {
	if key == "" {
		return nil
	}
	var list network.VPPServiceList
	if err := r.List(ctx, &list, client.MatchingFields{ServiceRefIndex: key}); err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "map Service to VPPService")
		return nil // periodic per-resource reconciliation repairs missed events
	}
	out := make([]reconcile.Request, 0, len(list.Items))
	for _, v := range list.Items {
		out = append(out, reconcile.Request{NamespacedName: client.ObjectKey{Name: v.Name}})
	}
	return out
}

func (r *VPPServiceReconciler) SetupWithManager(mgr ctrl.Manager, workers int) error {
	return r.SetupNamed(mgr, workers, "vpp-service")
}

// SetupNamed 为同进程的不同 Manager 分配独立名称，保留 controller-runtime 的唯一性校验。
func (r *VPPServiceReconciler) SetupNamed(mgr ctrl.Manager, workers int, name string) error {
	b := ctrl.NewControllerManagedBy(mgr).
		Named(name).
		For(&network.VPPService{}, builder.WithPredicates(predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
			return e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() ||
				!reflect.DeepEqual(e.ObjectOld.GetOwnerReferences(), e.ObjectNew.GetOwnerReferences()) ||
				!reflect.DeepEqual(e.ObjectOld.GetDeletionTimestamp(), e.ObjectNew.GetDeletionTimestamp()) ||
				!reflect.DeepEqual(e.ObjectOld.GetFinalizers(), e.ObjectNew.GetFinalizers()) ||
				e.ObjectOld.GetAnnotations()[ClaimAnnotation] != e.ObjectNew.GetAnnotations()[ClaimAnnotation]
		}})).
		Watches(&corev1.Service{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
			return r.requests(ctx, refKey(obj.GetNamespace(), obj.GetName()))
		})).
		Watches(&discoveryv1.EndpointSlice{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
			keys := endpointKeys(obj)
			if len(keys) == 0 {
				return nil
			}
			return r.requests(ctx, keys[0])
		})).
		WithOptions(controller.Options{MaxConcurrentReconciles: workers})
	if r.Device != nil {
		events := make(chan event.GenericEvent, 1)
		b.WatchesRawSource(source.Channel(events, &handler.EnqueueRequestForObject{}))
		if err := mgr.Add(manager.RunnableFunc(r.Device.RunHealth)); err != nil {
			return err
		}
		if err := mgr.Add(manager.RunnableFunc(func(ctx context.Context) error { return r.deviceEvents(ctx, events) })); err != nil {
			return err
		}
	}
	return b.Complete(r)
}

func (r *VPPServiceReconciler) status(ctx context.Context, v *network.VPPService, resolved, planned bool, reason, message string, hash string, count int32) error {
	before := v.DeepCopy()
	v.Status.ObservedGeneration = v.Generation
	v.Status.DesiredHash = hash
	v.Status.AppliedHash = ""
	v.Status.BackendCount = count
	flag := metav1.ConditionFalse
	if resolved {
		flag = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&v.Status.Conditions, metav1.Condition{Type: "ResolvedRefs", Status: flag, Reason: reason, Message: message, ObservedGeneration: v.Generation})
	if planned {
		flag = metav1.ConditionTrue
	} else {
		flag = metav1.ConditionFalse
	}
	meta.SetStatusCondition(&v.Status.Conditions, metav1.Condition{Type: "Planned", Status: flag, Reason: reason, Message: message, ObservedGeneration: v.Generation})
	meta.SetStatusCondition(&v.Status.Conditions, metav1.Condition{Type: "Ready", Status: metav1.ConditionFalse, Reason: "PlanningOnly", Message: "Goal007 never writes VPP", ObservedGeneration: v.Generation})
	meta.RemoveStatusCondition(&v.Status.Conditions, "Applied")
	meta.RemoveStatusCondition(&v.Status.Conditions, "Verified")
	if reflect.DeepEqual(before.Status, v.Status) {
		return nil
	}
	return r.Status().Update(ctx, v)
}

func (r *VPPServiceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var v network.VPPService
	if err := r.APIReader.Get(ctx, req.NamespacedName, &v); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !v.DeletionTimestamp.IsZero() {
		err := r.finalizeDevice(ctx, &v)
		if err != nil {
			dataplane.CleanupFailures.Inc()
			err = errors.Join(err, r.deviceStatus(ctx, &v, false, false, false, "CleanupFailed", "", 0))
		}
		return ctrl.Result{}, err
	}
	if r.Device == nil && ownsDevice(&v) {
		return ctrl.Result{}, errors.Join(fmt.Errorf("device-owned resource requires device mode"), r.deviceStatus(ctx, &v, false, false, false, "DeviceModeDisabled", "", 0))
	}
	periodic := ctrl.Result{RequeueAfter: 5 * time.Minute}
	var checkSource func(context.Context) error
	fail := func(reason, message string) (ctrl.Result, error) {
		if r.Device != nil {
			var cleanupErr error
			if ownsDevice(&v) {
				_, cleanupErr = r.syncDevice(ctx, &v, nil, false, checkSource)
			}
			statusErr := r.deviceStatus(ctx, &v, false, false, false, reason, "", 0)
			return ctrl.Result{RequeueAfter: deviceRecheck - time.Second/2 + rand.N(time.Second)}, errors.Join(cleanupErr, statusErr)
		}
		return periodic, r.status(ctx, &v, false, false, reason, message, "", 0)
	}
	if err := validateResource(&v); err != nil {
		return fail("InvalidSpec", err.Error())
	}
	var svc corev1.Service
	key := client.ObjectKey{Namespace: v.Spec.ServiceRef.Namespace, Name: v.Spec.ServiceRef.Name}
	if err := r.APIReader.Get(ctx, key, &svc); err != nil {
		if apierrors.IsNotFound(err) {
			checkSource = func(ctx context.Context) error {
				var current corev1.Service
				if err := r.APIReader.Get(ctx, key, &current); apierrors.IsNotFound(err) {
					return nil
				} else if err != nil {
					return err
				}
				return fmt.Errorf("Service appeared during cleanup")
			}
			return fail("ServiceNotFound", "referenced Service is missing")
		}
		if r.Device != nil {
			return ctrl.Result{}, errors.Join(err, r.deviceStatus(ctx, &v, false, false, false, "SourceReadFailed", "", 0))
		}
		return ctrl.Result{}, err
	}
	checkSource = func(ctx context.Context) error {
		var current corev1.Service
		if err := r.APIReader.Get(ctx, key, &current); err != nil {
			return err
		}
		if current.UID != svc.UID || current.ResourceVersion != svc.ResourceVersion {
			return fmt.Errorf("Service changed before device operation")
		}
		return nil
	}
	if !svc.DeletionTimestamp.IsZero() {
		return fail("ServiceDeleting", "referenced Service is deleting")
	}
	if v.Spec.SourceUID != "" && (v.Spec.SourceUID != svc.UID || !r.AllowedNamespaces[svc.Namespace] || svc.Annotations[kube.VIPAnnotation] != v.Spec.VIP) {
		return fail("SourceMismatch", "generated resource no longer matches authorized Service")
	}
	if v.Status.ServiceUID != "" && v.Status.ServiceUID != svc.UID {
		return fail("UIDMismatch", "Service was recreated; delete and recreate VPPService to bind again")
	}
	if v.Status.ServiceUID == "" {
		if ownsDevice(&v) {
			return ctrl.Result{}, errors.Join(fmt.Errorf("missing persisted Service binding"), r.deviceStatus(ctx, &v, false, false, false, "MissingBinding", "", 0))
		}
		v.Status.ServiceUID = svc.UID
		if err := r.Status().Update(ctx, &v); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: time.Millisecond}, nil
	}
	var slices discoveryv1.EndpointSliceList
	if err := r.List(ctx, &slices, client.MatchingFields{EndpointIndex: refKey(key.Namespace, key.Name)}); err != nil {
		if r.Device != nil {
			return ctrl.Result{}, errors.Join(err, r.deviceStatus(ctx, &v, false, false, false, "EndpointReadFailed", "", 0))
		}
		return ctrl.Result{}, err
	}
	if r.Device != nil {
		checkService := checkSource
		checkSource = func(ctx context.Context) error {
			if err := checkService(ctx); err != nil {
				return err
			}
			return verifyEndpoints(ctx, r.APIReader, key, slices.Items)
		}
	}
	input := svc.DeepCopy()
	if input.Annotations == nil {
		input.Annotations = map[string]string{}
	}
	input.Annotations[kube.VIPAnnotation] = v.Spec.VIP
	refs := make([]*discoveryv1.EndpointSlice, 0, len(slices.Items))
	for i := range slices.Items {
		refs = append(refs, &slices.Items[i])
	}
	desired, err := kube.BuildDesired([]*corev1.Service{input}, refs)
	if err != nil {
		return fail("InvalidDesired", err.Error())
	}
	store := &service.Store{}
	if _, err := store.Replace(desired); err != nil {
		return fail("InvalidDesired", err.Error())
	}
	_, desired = store.Snapshot()
	data, err := json.Marshal(desired)
	if err != nil {
		return ctrl.Result{}, err
	}
	digest := sha256.Sum256(data)
	hash := hex.EncodeToString(digest[:])
	var count int32
	for _, item := range desired {
		count += int32(len(item.Backends))
	}
	if r.Device != nil {
		// Persisted Goal007 hash is not evidence of actual device state.
		result, err := r.syncDevice(ctx, &v, desired, false, checkSource)
		if err == nil && !r.Device.Current(result.Epoch) {
			err = fmt.Errorf("device epoch changed before status")
		}
		if err != nil {
			return ctrl.Result{}, errors.Join(err, r.deviceStatus(ctx, &v, true, false, false, "DeviceSyncFailed", hash, count))
		}
		reason := "AwaitingReadback"
		if result.Verified {
			reason = "DataplaneVerified"
		}
		return ctrl.Result{RequeueAfter: deviceRecheck - time.Second/2 + rand.N(time.Second)}, r.deviceStatus(ctx, &v, true, true, result.Verified, reason, hash, count)
	}
	if v.Status.DesiredHash != hash || !meta.IsStatusConditionTrue(v.Status.Conditions, "Planned") {
		if r.Planner == nil {
			return ctrl.Result{}, fmt.Errorf("planner not configured")
		}
		if err := r.Planner.Plan(ctx, req.NamespacedName, desired); err != nil {
			statusErr := r.status(ctx, &v, true, false, "PlanningFailed", "planner failed; reconciliation will retry", hash, count)
			return ctrl.Result{}, errors.Join(err, statusErr)
		}
	}
	return periodic, r.status(ctx, &v, true, true, "PlanComputed", "desired state computed without device writes", hash, count)
}

// 通过 API Server 复核索引快照，涵盖漏项、删除、同名重建与标签迁移。
func verifyEndpoints(ctx context.Context, reader client.Reader, key client.ObjectKey, cached []discoveryv1.EndpointSlice) error {
	var live discoveryv1.EndpointSliceList
	if err := reader.List(ctx, &live, client.InNamespace(key.Namespace), client.MatchingLabels{discoveryv1.LabelServiceName: key.Name}); err != nil {
		return err
	}
	versions := make(map[string]string, len(cached))
	for i := range cached {
		versions[string(cached[i].UID)] = cached[i].ResourceVersion
	}
	if len(versions) != len(live.Items) {
		return fmt.Errorf("EndpointSlice set changed for %s", key)
	}
	for i := range live.Items {
		item := &live.Items[i]
		if rv, ok := versions[string(item.UID)]; !ok || rv != item.ResourceVersion {
			return fmt.Errorf("EndpointSlice %s changed", item.Name)
		}
	}
	return nil
}

// 事件仅提示重新读取，不能直接授权写入。单槽合并设备变化，缓存遍历限速，漏事件由周期复核补偿。
func (r *VPPServiceReconciler) deviceEvents(ctx context.Context, out chan<- event.GenericEvent) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.Device.Changes():
		}
		var list network.VPPServiceList
		if err := r.List(ctx, &list); err != nil {
			ctrl.LoggerFrom(ctx).Error(err, "list VPPServices on device change")
			continue
		}
		for i := range list.Items {
			v := &list.Items[i]
			if !ownsDevice(v) {
				continue
			}
			select {
			case <-ctx.Done():
				return nil
			case out <- event.GenericEvent{Object: v}:
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
}
