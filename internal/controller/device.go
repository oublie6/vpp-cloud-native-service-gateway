package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"time"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/dataplane"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/service"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	DeviceFinalizer = "networking.vpp.example.io/dataplane-cleanup"
	ClaimAnnotation = "networking.vpp.example.io/device-claims"
	deviceRecheck   = 5 * time.Second
)

type deviceClaims struct {
	Device string                   `json:"device"`
	UID    string                   `json:"uid"`
	Keys   []service.TranslationKey `json:"keys"`
}

func (r *VPPServiceReconciler) claims(v *network.VPPService) (deviceClaims, error) {
	claim := deviceClaims{Device: r.DeviceID, UID: string(v.UID)}
	if r.DeviceID == "" || v.UID == "" {
		return claim, fmt.Errorf("missing device or resource identity")
	}
	raw := v.Annotations[ClaimAnnotation]
	if raw == "" && !controllerutil.ContainsFinalizer(v, DeviceFinalizer) {
		return claim, nil
	}
	if raw == "" || !controllerutil.ContainsFinalizer(v, DeviceFinalizer) {
		return claim, fmt.Errorf("incomplete device ownership metadata")
	}
	claim = deviceClaims{}
	if err := json.Unmarshal([]byte(raw), &claim); err != nil {
		return claim, fmt.Errorf("invalid device ownership ledger: %w", err)
	}
	if claim.Device != r.DeviceID || claim.UID != string(v.UID) || len(claim.Keys) == 0 {
		return claim, fmt.Errorf("device ownership identity mismatch")
	}
	return claim, nil
}

func ownsDevice(v *network.VPPService) bool {
	return controllerutil.ContainsFinalizer(v, DeviceFinalizer) || v.Annotations[ClaimAnnotation] != ""
}

func (r *VPPServiceReconciler) syncDevice(ctx context.Context, v *network.VPPService, desired []service.Service, cleanup bool, checkSource func(context.Context) error) (dataplane.Result, error) {
	var empty dataplane.Result
	if r.Device == nil {
		return empty, fmt.Errorf("device mode disabled")
	}
	if err := validateResource(v); err != nil {
		return empty, err
	}
	claim, err := r.claims(v)
	if err != nil {
		return empty, err
	}
	vip, err := netip.ParseAddr(v.Spec.VIP)
	if err != nil {
		return empty, err
	}
	authorize := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var current network.VPPService
		if err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(v), &current); err != nil {
			return err
		}
		if current.UID != v.UID || current.ResourceVersion != v.ResourceVersion {
			return fmt.Errorf("VPPService changed before device operation")
		}
		if checkSource != nil {
			return checkSource(ctx)
		}
		return nil
	}
	reserve := func(ctx context.Context, keys []service.TranslationKey) error {
		if !v.DeletionTimestamp.IsZero() {
			return fmt.Errorf("cannot reserve keys for deleting resource")
		}
		if err := authorize(ctx); err != nil {
			return err
		}
		claim.Keys = append(claim.Keys, keys...)
		raw, err := json.Marshal(claim)
		if err != nil {
			return err
		}
		if len(raw) > 120*1024 {
			return fmt.Errorf("device ownership ledger exceeds bound")
		}
		next := v.DeepCopy()
		if next.Annotations == nil {
			next.Annotations = map[string]string{}
		}
		next.Annotations[ClaimAnnotation] = string(raw)
		controllerutil.AddFinalizer(next, DeviceFinalizer)
		// Update is a resourceVersion CAS. No RPC is allowed before success.
		if err := r.Update(ctx, next); err != nil {
			return err
		}
		if next.UID != v.UID || !next.DeletionTimestamp.IsZero() || next.Spec != v.Spec ||
			next.Status.ServiceUID != v.Status.ServiceUID || next.Annotations[ClaimAnnotation] != string(raw) ||
			!controllerutil.ContainsFinalizer(next, DeviceFinalizer) {
			return fmt.Errorf("reservation changed during admission")
		}
		*v = *next
		return authorize(ctx)
	}
	opCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result, err := r.Device.Sync(opCtx, dataplane.Request{
		VIP:       vip,
		Desired:   desired,
		Claimed:   slices.Clone(claim.Keys),
		Reserve:   reserve,
		Authorize: authorize,
		Cleanup:   cleanup,
	})
	if err != nil || cleanup || len(claim.Keys) == 0 {
		return result, err
	}
	// Sync 对撤销的端口已强制回读。释放旧 key，防止将未来的外部规则误认为历史归属。
	active := make(map[service.TranslationKey]bool)
	for _, item := range desired {
		if len(item.Backends) > 0 {
			active[item.Key] = true
		}
	}
	if len(active) == len(claim.Keys) {
		return result, nil
	}
	claim.Keys = slices.DeleteFunc(claim.Keys, func(key service.TranslationKey) bool { return !active[key] })
	next := v.DeepCopy()
	if len(claim.Keys) == 0 {
		delete(next.Annotations, ClaimAnnotation)
		controllerutil.RemoveFinalizer(next, DeviceFinalizer)
	} else {
		raw, err := json.Marshal(claim)
		if err != nil {
			return result, err
		}
		next.Annotations[ClaimAnnotation] = string(raw)
	}
	if err := r.Update(opCtx, next); err != nil {
		return result, err
	}
	*v = *next
	return result, nil
}

func (r *VPPServiceReconciler) finalizeDevice(ctx context.Context, v *network.VPPService) error {
	if !ownsDevice(v) {
		return nil
	}
	if _, err := r.syncDevice(ctx, v, nil, true, nil); err != nil {
		return err
	}
	// Update CAS also protects against concurrent status/metadata changes.
	next := v.DeepCopy()
	delete(next.Annotations, ClaimAnnotation)
	controllerutil.RemoveFinalizer(next, DeviceFinalizer)
	return r.Update(ctx, next)
}

func (r *VPPServiceReconciler) deviceStatus(ctx context.Context, v *network.VPPService, resolved, applied, verified bool, reason, hash string, count int32) error {
	before := v.DeepCopy()
	v.Status.ObservedGeneration = v.Generation
	v.Status.DesiredHash = hash
	v.Status.BackendCount = count
	v.Status.AppliedHash = ""
	if applied {
		v.Status.AppliedHash = hash
	}
	for _, item := range []struct {
		typ string
		ok  bool
	}{
		{"ResolvedRefs", resolved},
		{"Planned", resolved},
		{"Applied", applied},
		{"Verified", verified},
		{"Ready", resolved && applied && verified && count > 0},
	} {
		flag := metav1.ConditionFalse
		if item.ok {
			flag = metav1.ConditionTrue
		}
		meta.SetStatusCondition(&v.Status.Conditions, metav1.Condition{
			Type: item.typ, Status: flag, Reason: reason,
			Message:            "Device mode: Ready requires a nonempty verified desired state",
			ObservedGeneration: v.Generation,
		})
	}
	if reflect.DeepEqual(before.Status, v.Status) {
		return nil
	}
	return r.Status().Update(ctx, v)
}
