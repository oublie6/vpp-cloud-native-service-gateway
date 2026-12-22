package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/service"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/uuid"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// Only the audit channel is wired here: the ordinary CR watch is deliberately
// absent, so removal proves recovery after its event has been lost.
func TestRound2AuditLostEventAcrossPages(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("envtest assets required")
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Error(err)
		}
	})
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := network.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	api, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := api.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "round2"}}); err != nil {
		t.Fatal(err)
	}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "round2", Name: "target"}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 8080}}}}
	if err := api.Create(ctx, svc); err != nil {
		t.Fatal(err)
	}
	makeCR := func(ip string, uid string) *network.VPPService {
		name, ok := canonicalName(ip)
		if !ok {
			t.Fatalf("invalid test VIP %s", ip)
		}
		return &network.VPPService{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: network.VPPServiceSpec{VIP: ip, ServiceRef: network.ServiceReference{Namespace: "round2", Name: "target"}, SourceUID: types.UID(uid), LoadBalancer: network.LoadBalancerSpec{Algorithm: "Maglev"}}}
	}
	// The orphan sorts after 200 explicit resources, so its audit event requires
	// the second API page. Explicit resources must remain untouched.
	for i := 1; i <= 200; i++ {
		if err := api.Create(ctx, makeCR(fmt.Sprintf("198.19.1.%d", i), "")); err != nil {
			t.Fatal(err)
		}
	}
	orphan := makeCR("198.19.2.250", string(svc.UID))
	if err := api.Create(ctx, orphan); err != nil {
		t.Fatal(err)
	}
	foreign := makeCR("198.19.2.251", "")
	foreign.Spec.ServiceRef.Name = "other"
	if err := api.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	scoped, err := listSourceResources(ctx, api, client.ObjectKey{Namespace: "round2", Name: "target"})
	if err != nil || len(scoped) != 201 {
		t.Fatalf("server field selector and pagination: count=%d err=%v", len(scoped), err)
	}
	// Kubernetes must reject a stale RV precondition before any controller
	// attempts to delete a resource that has changed identity or version.
	stale := orphan.DeepCopy()
	orphan.Annotations = map[string]string{"round2.example/update": "1"}
	if err := api.Update(ctx, orphan); err != nil {
		t.Fatal(err)
	}
	uid, rv := stale.UID, stale.ResourceVersion
	if err := api.Delete(ctx, stale, client.Preconditions{UID: &uid, ResourceVersion: &rv}); !apierrors.IsConflict(err) {
		t.Fatalf("stale RV delete should conflict, got %v", err)
	}
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0"})
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan event.GenericEvent, 8)
	audit := &orphanAudit{reader: mgr.GetAPIReader(), events: events, interval: 100 * time.Millisecond}
	if err := mgr.Add(audit); err != nil {
		t.Fatal(err)
	}
	native := &NativeServiceReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), AllowedNamespaces: map[string]bool{"round2": true}}
	mapGenerated := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
		v := obj.(*network.VPPService)
		return []reconcile.Request{{NamespacedName: client.ObjectKey{Namespace: v.Spec.ServiceRef.Namespace, Name: v.Spec.ServiceRef.Name}}}
	})
	if err := ctrl.NewControllerManagedBy(mgr).Named("round2-audit-"+string(uuid.NewUUID())).
		For(&corev1.Service{}, builder.WithPredicates(predicate.NewPredicateFuncs(func(client.Object) bool { return false }))).
		WatchesRawSource(source.Channel(events, mapGenerated)).Complete(native); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("manager did not stop")
		}
	})
	eventually(t, func() (bool, error) {
		var got network.VPPService
		err := api.Get(ctx, client.ObjectKeyFromObject(orphan), &got)
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	})
	var explicit network.VPPService
	if err := api.Get(ctx, client.ObjectKey{Name: "vip-198-19-1-1"}, &explicit); err != nil {
		t.Fatalf("explicit resource removed: %v", err)
	}
	t.Log("audit page 2 queued lost event through Manager WorkQueue; orphan removed; explicit resource retained")
}

type failingAuditReader struct{ client.Reader }

func (failingAuditReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return errors.New("injected API list failure")
}

func TestRound2AuditQueryFailureQueuesNothing(t *testing.T) {
	events := make(chan event.GenericEvent, 1)
	audit := &orphanAudit{reader: failingAuditReader{}, events: events}
	if err := audit.scan(context.Background()); err == nil {
		t.Fatal("expected API error")
	}
	if len(events) != 0 {
		t.Fatal("API query failure queued a deletion candidate")
	}
}

type countedReader struct {
	client.Reader
	lists atomic.Int64
}

func (r *countedReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	r.lists.Add(1)
	return r.Reader.List(ctx, list, opts...)
}

func TestRound2AuditRunsOnlyOnLeader(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("envtest assets required")
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Error(err)
		}
	})
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := network.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	api, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "round2-election"}}); err != nil {
		t.Fatal(err)
	}
	var counters [2]*countedReader
	var cancels [2]context.CancelFunc
	var done [2]chan error
	leaseDuration, renewDeadline, retryPeriod := 5*time.Second, 3*time.Second, time.Second
	for i := range 2 {
		mgr, err := ctrl.NewManager(cfg, ctrl.Options{
			Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0",
			LeaderElection: true, LeaderElectionID: "round2-audit-election", LeaderElectionNamespace: "round2-election",
			LeaseDuration: &leaseDuration, RenewDeadline: &renewDeadline, RetryPeriod: &retryPeriod,
			LeaderElectionReleaseOnCancel: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		counter := &countedReader{Reader: mgr.GetAPIReader()}
		counters[i] = counter
		if err := mgr.Add(&orphanAudit{reader: counter, events: make(chan event.GenericEvent, 1), interval: 100 * time.Millisecond}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancels[i] = cancel
		done[i] = make(chan error, 1)
		go func(i int) { done[i] <- mgr.Start(ctx) }(i)
	}
	t.Cleanup(func() {
		for _, cancel := range cancels {
			cancel()
		}
		for _, ch := range done {
			select {
			case err := <-ch:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(10 * time.Second):
				t.Error("election manager did not stop")
			}
		}
	})
	eventually(t, func() (bool, error) { return counters[0].lists.Load()+counters[1].lists.Load() > 0, nil })
	time.Sleep(500 * time.Millisecond)
	a, b := counters[0].lists.Load(), counters[1].lists.Load()
	if (a > 0) == (b > 0) {
		t.Fatalf("expected one audit leader, scans=%d/%d", a, b)
	}
	winner, standby := 0, 1
	if b > 0 {
		winner, standby = 1, 0
	}
	cancels[winner]()
	eventually(t, func() (bool, error) { return counters[standby].lists.Load() > 0, nil })
	t.Logf("only leader scanned; standby took over after cancellation, scans=%d/%d", counters[0].lists.Load(), counters[1].lists.Load())
}

type conflictStatusClient struct {
	client.Client
	once atomic.Bool
}

func (c *conflictStatusClient) Status() client.SubResourceWriter {
	return &conflictStatusWriter{SubResourceWriter: c.Client.Status(), once: &c.once}
}

type conflictStatusWriter struct {
	client.SubResourceWriter
	once *atomic.Bool
}

func (w *conflictStatusWriter) Update(ctx context.Context, obj client.Object, opts ...client.SubResourceUpdateOption) error {
	if w.once.Swap(false) {
		return apierrors.NewConflict(schema.GroupResource{Group: "networking.vpp.example.io", Resource: "vppservices"}, obj.GetName(), errors.New("injected status conflict"))
	}
	return w.SubResourceWriter.Update(ctx, obj, opts...)
}

type round2Planner struct{ calls int }

func (p *round2Planner) Plan(context.Context, client.ObjectKey, []service.Service) error {
	p.calls++
	return nil
}

func TestRound2StatusConflictRecovers(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := network.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "round2", Name: "target", UID: "service-new"}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 8080}}}}
	v := &network.VPPService{ObjectMeta: metav1.ObjectMeta{Name: "vip-198-19-0-81"}, Spec: network.VPPServiceSpec{VIP: "198.19.0.81", ServiceRef: network.ServiceReference{Namespace: "round2", Name: "target"}, LoadBalancer: network.LoadBalancerSpec{Algorithm: "Maglev"}}}
	base := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(v).WithObjects(svc, v).
		WithIndex(&discoveryv1.EndpointSlice{}, EndpointIndex, endpointKeys).Build()
	writes := &conflictStatusClient{Client: base}
	writes.once.Store(true)
	planner := &round2Planner{}
	r := &VPPServiceReconciler{Client: writes, APIReader: base, Planner: planner}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(v)}
	if _, err := r.Reconcile(context.Background(), req); !apierrors.IsConflict(err) {
		t.Fatalf("expected injected conflict, got %v", err)
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	var got network.VPPService
	if err := base.Get(context.Background(), req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	if planner.calls != 1 || got.Status.ServiceUID != svc.UID || !meta.IsStatusConditionTrue(got.Status.Conditions, "Planned") || !meta.IsStatusConditionFalse(got.Status.Conditions, "Ready") || got.Status.AppliedHash != "" {
		t.Fatalf("conflict recovery failed: calls=%d status=%+v", planner.calls, got.Status)
	}
}
