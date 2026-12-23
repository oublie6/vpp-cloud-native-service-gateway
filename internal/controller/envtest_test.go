package controller

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/kube"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/service"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/uuid"
	"k8s.io/apimachinery/pkg/util/yaml"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

type recordingPlanner struct {
	mu    sync.Mutex
	calls map[string]int
	fail  map[string]bool
}

func (p *recordingPlanner) Plan(_ context.Context, key client.ObjectKey, _ []service.Service) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls[key.Name]++
	if p.fail[key.Name] {
		return fmt.Errorf("injected planner failure for %s", key.Name)
	}
	return nil
}

func (p *recordingPlanner) setFailure(key string, fail bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail == nil {
		p.fail = map[string]bool{}
	}
	p.fail[key] = fail
}

func (p *recordingPlanner) count(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[key]
}

func eventually(t *testing.T, f func() (bool, error)) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var err error
	for time.Now().Before(deadline) {
		var ok bool
		ok, err = f()
		if ok && err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("state did not converge: %v", err)
}

func TestManagerIntegration(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("envtest requires KUBEBUILDER_ASSETS; CI sets it explicitly")
	}
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{"../../config/crd/bases"},
		ErrorIfCRDPathMissing: true,
	}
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
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	if err := RegisterIndexes(ctx, mgr.GetFieldIndexer()); err != nil {
		cancel()
		t.Fatal(err)
	}
	allowed := map[string]bool{"test": true}
	planner := &recordingPlanner{calls: map[string]int{}}
	native := &NativeServiceReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), AllowedNamespaces: allowed}
	vpp := &VPPServiceReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Planner: planner, AllowedNamespaces: allowed}
	if err := native.setupNamed(mgr, 4, "native-service-"+string(uuid.NewUUID())); err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := vpp.SetupNamed(mgr, 4, "vpp-service-"+string(uuid.NewUUID())); err != nil {
		cancel()
		t.Fatal(err)
	}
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
	if err := api.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "test"}}); err != nil {
		t.Fatal(err)
	}
	createService := func(name, vip string) *corev1.Service {
		t.Helper()
		s := &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: "test", Name: name, Annotations: map[string]string{kube.VIPAnnotation: vip}},
			Spec: corev1.ServiceSpec{
				Ports: []corev1.ServicePort{{Name: "udp", Protocol: corev1.ProtocolUDP, Port: 8080}},
			},
		}
		if err := api.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	a := createService("a", "198.19.0.20")
	b := createService("b", "198.19.0.21")
	nameA, nameB := "vip-198-19-0-20", "vip-198-19-0-21"
	read := func(name string, owner *corev1.Service, backends int32) (bool, error) {
		var v network.VPPService
		if err := api.Get(ctx, client.ObjectKey{Name: name}, &v); err != nil {
			return false, err
		}
		return v.Spec.SourceUID == owner.UID && v.Status.ServiceUID == owner.UID &&
			v.Status.BackendCount == backends && meta.IsStatusConditionTrue(v.Status.Conditions, "Planned") &&
			meta.IsStatusConditionFalse(v.Status.Conditions, "Ready") && v.Status.AppliedHash == "", nil
	}
	eventually(t, func() (bool, error) { return read(nameA, a, 0) })
	eventually(t, func() (bool, error) { return read(nameB, b, 0) })
	baselineB := planner.count(nameB)

	// The actual API server enforces uniqueness, independent of local informer state.
	duplicate := &network.VPPService{
		ObjectMeta: metav1.ObjectMeta{Name: nameA},
		Spec: network.VPPServiceSpec{
			VIP:          "198.19.0.20",
			ServiceRef:   network.ServiceReference{Namespace: "test", Name: "b"},
			LoadBalancer: network.LoadBalancerSpec{Algorithm: "Maglev"},
		},
	}
	if err := api.Create(ctx, duplicate); !apierrors.IsAlreadyExists(err) {
		t.Fatalf("expected AlreadyExists, got %v", err)
	}
	var immutable network.VPPService
	if err := api.Get(ctx, client.ObjectKey{Name: nameA}, &immutable); err != nil {
		t.Fatal(err)
	}
	immutable.Spec.VIP = "198.19.0.22"
	if err := api.Update(ctx, &immutable); !apierrors.IsInvalid(err) {
		t.Fatalf("expected immutable spec rejection, got %v", err)
	}

	portName := "udp"
	port := int32(8080)
	proto := corev1.ProtocolUDP
	slice := &discoveryv1.EndpointSlice{
		ObjectMeta:  metav1.ObjectMeta{Namespace: "test", Name: "a-1", Labels: map[string]string{discoveryv1.LabelServiceName: "a"}},
		AddressType: discoveryv1.AddressTypeIPv4,
		Ports:       []discoveryv1.EndpointPort{{Name: &portName, Port: &port, Protocol: &proto}},
		Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{"192.0.2.10"}}},
	}
	if err := api.Create(ctx, slice); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) { return read(nameA, a, 1) })
	if planner.count(nameB) != baselineB {
		t.Fatalf("unrelated VIP B was replanned: before=%d after=%d", baselineB, planner.count(nameB))
	}
	slice.Labels[discoveryv1.LabelServiceName] = "b"
	if err := api.Update(ctx, slice); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) { return read(nameA, a, 0) })
	eventually(t, func() (bool, error) { return read(nameB, b, 1) })
	if err := api.Delete(ctx, slice); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) { return read(nameB, b, 0) })

	// Annotation removal releases only the corresponding generated CR.
	if err := api.Get(ctx, client.ObjectKeyFromObject(a), a); err != nil {
		t.Fatal(err)
	}
	delete(a.Annotations, kube.VIPAnnotation)
	if err := api.Update(ctx, a); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) {
		var v network.VPPService
		err := api.Get(ctx, client.ObjectKey{Name: nameA}, &v)
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
	if ok, err := read(nameB, b, 0); !ok || err != nil {
		t.Fatal(fmt.Errorf("VIP B affected by A deletion: %v", err))
	}
	// An explicit CR must never be adopted or removed by the native controller.
	explicit := &network.VPPService{
		ObjectMeta: metav1.ObjectMeta{Name: "vip-198-19-0-30"},
		Spec: network.VPPServiceSpec{
			VIP:          "198.19.0.30",
			ServiceRef:   network.ServiceReference{Namespace: "test", Name: "explicit"},
			LoadBalancer: network.LoadBalancerSpec{Algorithm: "Maglev"},
		},
	}
	if err := api.Create(ctx, explicit); err != nil {
		t.Fatal(err)
	}
	explicitKey := client.ObjectKeyFromObject(explicit)
	condition := func(key client.ObjectKey, typ, reason string, status metav1.ConditionStatus) (bool, error) {
		var v network.VPPService
		if err := api.Get(ctx, key, &v); err != nil {
			return false, err
		}
		c := meta.FindStatusCondition(v.Status.Conditions, typ)
		return c != nil && c.Status == status && c.Reason == reason, nil
	}
	eventually(t, func() (bool, error) {
		return condition(explicitKey, "ResolvedRefs", "ServiceNotFound", metav1.ConditionFalse)
	})
	old := createService("explicit", "198.19.0.30")
	eventually(t, func() (bool, error) {
		var v network.VPPService
		if err := api.Get(ctx, explicitKey, &v); err != nil {
			return false, err
		}
		return v.Spec.SourceUID == "" && v.Status.ServiceUID == old.UID &&
			meta.IsStatusConditionTrue(v.Status.Conditions, "Planned"), nil
	})
	if err := api.Delete(ctx, old); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) {
		return condition(explicitKey, "ResolvedRefs", "ServiceNotFound", metav1.ConditionFalse)
	})
	fresh := createService("explicit", "198.19.0.30")
	if fresh.UID == old.UID {
		t.Fatal("Service identity did not change")
	}
	eventually(t, func() (bool, error) {
		return condition(explicitKey, "ResolvedRefs", "UIDMismatch", metav1.ConditionFalse)
	})
	if err := api.Get(ctx, explicitKey, explicit); err != nil {
		t.Fatal(err)
	}
	if explicit.Status.ServiceUID != old.UID || explicit.Spec.SourceUID != "" {
		t.Fatal("explicit resource was rebound or adopted")
	}

	// An invalid name can pass the schema but must never reach the planner.
	invalid := explicit.DeepCopy()
	invalid.ObjectMeta = metav1.ObjectMeta{Name: "invalid-name"}
	invalid.Status = network.VPPServiceStatus{}
	if err := api.Create(ctx, invalid); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) {
		return condition(client.ObjectKeyFromObject(invalid), "ResolvedRefs", "InvalidSpec", metav1.ConditionFalse)
	})
	if planner.count(invalid.Name) != 0 {
		t.Fatal("invalid resource reached planner")
	}

	// Force an actual concurrent allocation race against the API server.
	raceSpec := func(name string) *network.VPPService {
		return &network.VPPService{
			ObjectMeta: metav1.ObjectMeta{Name: "vip-198-19-0-40"},
			Spec: network.VPPServiceSpec{
				VIP:          "198.19.0.40",
				ServiceRef:   network.ServiceReference{Namespace: "test", Name: name},
				LoadBalancer: network.LoadBalancerSpec{Algorithm: "Maglev"},
			},
		}
	}
	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, name := range []string{"race-a", "race-b"} {
		go func(name string) {
			<-start
			errs <- api.Create(ctx, raceSpec(name))
		}(name)
	}
	close(start)
	winners, conflicts := 0, 0
	for range 2 {
		err := <-errs
		switch {
		case err == nil:
			winners++
		case apierrors.IsAlreadyExists(err):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if winners != 1 || conflicts != 1 {
		t.Fatalf("allocation race: winners=%d conflicts=%d", winners, conflicts)
	}

	// Inject a planning failure after a successful plan; stale Planned=True
	// must be cleared, then an error retry should converge without a new event.
	planner.setFailure(nameB, true)
	failSlice := &discoveryv1.EndpointSlice{
		ObjectMeta:  metav1.ObjectMeta{Namespace: "test", Name: "b-failure", Labels: map[string]string{discoveryv1.LabelServiceName: "b"}},
		AddressType: discoveryv1.AddressTypeIPv4,
		Ports:       []discoveryv1.EndpointPort{{Name: &portName, Port: &port, Protocol: &proto}},
		Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{"192.0.2.22"}}},
	}
	if err := api.Create(ctx, failSlice); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) {
		return condition(client.ObjectKey{Name: nameB}, "Planned", "PlanningFailed", metav1.ConditionFalse)
	})
	planner.setFailure(nameB, false)
	eventually(t, func() (bool, error) { return read(nameB, b, 1) })

	// A metadata-only EndpointSlice update does not change desired state.
	beforeDuplicate := planner.count(nameB)
	if err := api.Get(ctx, client.ObjectKeyFromObject(failSlice), failSlice); err != nil {
		t.Fatal(err)
	}
	failSlice.Annotations = map[string]string{"example.io/noop": "1"}
	if err := api.Update(ctx, failSlice); err != nil {
		t.Fatal(err)
	}
	// Bounded observation window, not a proof against arbitrary scheduling delay.
	time.Sleep(500 * time.Millisecond)
	if planner.count(nameB) != beforeDuplicate {
		t.Fatal("unchanged desired state was replanned")
	}
	// Both native claimants are processed by separate WorkQueue workers.
	// On release, only the remaining claimant can own the canonical CR.
	c1 := createService("claim-one", "198.19.0.70")
	c2 := createService("claim-two", "198.19.0.70")
	claimKey := client.ObjectKey{Name: "vip-198-19-0-70"}
	var claim network.VPPService
	eventually(t, func() (bool, error) {
		if err := api.Get(ctx, claimKey, &claim); err != nil {
			return false, err
		}
		return meta.IsStatusConditionTrue(claim.Status.Conditions, "Planned"), nil
	})
	winner, loser := c1, c2
	if claim.Spec.SourceUID == c2.UID {
		winner, loser = c2, c1
	} else if claim.Spec.SourceUID != c1.UID {
		t.Fatal("unexpected winner identity")
	}
	if err := api.Get(ctx, client.ObjectKeyFromObject(winner), winner); err != nil {
		t.Fatal(err)
	}
	delete(winner.Annotations, kube.VIPAnnotation)
	if err := api.Update(ctx, winner); err != nil {
		t.Fatal(err)
	}
	// Conflict retries have a 30-second interval. This wait is specific to
	// ownership release; no external VPP or real cluster is involved.
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		if ok, _ := read(claimKey.Name, loser, 0); ok {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if ok, err := read(claimKey.Name, loser, 0); !ok || err != nil {
		t.Fatalf("loser did not acquire released VIP: %v", err)
	}
	if err := api.Get(ctx, claimKey, &claim); err != nil {
		t.Fatal(err)
	}
	previousUID := claim.UID
	if err := api.Delete(ctx, &claim); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) {
		if err := api.Get(ctx, claimKey, &claim); err != nil {
			return false, err
		}
		return claim.UID != previousUID && claim.Spec.SourceUID == loser.UID, nil
	})
	if err := api.Get(ctx, client.ObjectKeyFromObject(loser), loser); err != nil {
		t.Fatal(err)
	}
	loser.Annotations[kube.VIPAnnotation] = "198.19.0.71"
	if err := api.Update(ctx, loser); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) {
		ok, err := read("vip-198-19-0-71", loser, 0)
		if err != nil || !ok {
			return false, err
		}
		var previous network.VPPService
		return apierrors.IsNotFound(api.Get(ctx, claimKey, &previous)), nil
	})

	// Native annotation is denied by default outside the configured namespace.
	denied := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "denied", Annotations: map[string]string{kube.VIPAnnotation: "198.19.0.72"}},
		Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 8080}}},
	}
	if err := api.Create(ctx, denied); err != nil {
		t.Fatal(err)
	}
	// Trigger the normal API/queue path using a generated orphan.
	deniedCR := &network.VPPService{
		ObjectMeta: metav1.ObjectMeta{Name: "vip-198-19-0-72"},
		Spec: network.VPPServiceSpec{
			VIP:          "198.19.0.72",
			ServiceRef:   network.ServiceReference{Namespace: "default", Name: "denied"},
			SourceUID:    denied.UID,
			LoadBalancer: network.LoadBalancerSpec{Algorithm: "Maglev"},
		},
	}
	if err := api.Create(ctx, deniedCR); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, error) {
		var got network.VPPService
		err := api.Get(ctx, client.ObjectKeyFromObject(deniedCR), &got)
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	})
	if planner.count(deniedCR.Name) != 0 {
		t.Fatal("unauthorized native resource reached planner")
	}

	t.Run("ScopedLeasePermissions", func(t *testing.T) {
		testScopedLeasePermissions(t, ctx, env, api, scheme)
	})
	t.Logf("actual API and manager: A plans=%d B plans=%d", planner.count(nameA), planner.count(nameB))
}

func testScopedLeasePermissions(t *testing.T, ctx context.Context, env *envtest.Environment, api client.Client, scheme *runtime.Scheme) {
	t.Helper()
	for _, item := range []struct {
		path string
		obj  client.Object
	}{
		{"../manager/namespace.yaml", &corev1.Namespace{}},
		{"../manager/service_account.yaml", &corev1.ServiceAccount{}},
		{"role.yaml", &rbacv1.Role{}},
		{"role_binding.yaml", &rbacv1.RoleBinding{}},
	} {
		data, err := os.ReadFile("../../config/leader-election/" + item.path)
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096).Decode(item.obj); err != nil {
			t.Fatal(err)
		}
		if err := api.Create(ctx, item.obj); err != nil {
			t.Fatal(err)
		}
	}
	user, err := env.AddUser(envtest.User{
		Name:   "system:serviceaccount:vpp-system:vpp-operator",
		Groups: []string{"system:serviceaccounts", "system:serviceaccounts:vpp-system", "system:authenticated"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	restricted, err := client.New(user.Config(), client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	holder := "goal007-test"
	lease := &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Namespace: "vpp-system", Name: "vpp-operator.networking.vpp.example.io"},
		Spec:       coordinationv1.LeaseSpec{HolderIdentity: &holder},
	}
	eventually(t, func() (bool, error) {
		err := restricted.Create(ctx, lease)
		return err == nil || apierrors.IsAlreadyExists(err), nil
	})
	key := client.ObjectKeyFromObject(lease)
	if err := restricted.Get(ctx, key, lease); err != nil {
		t.Fatal(err)
	}
	holder = "goal007-renewed"
	lease.Spec.HolderIdentity = &holder
	if err := restricted.Update(ctx, lease); err != nil {
		t.Fatal(err)
	}
	if err := restricted.Get(ctx, key, lease); err != nil || lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity != holder {
		t.Fatalf("Lease renewal not observed: %v", err)
	}
	other := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: key.Name}}
	if err := restricted.Create(ctx, other); !apierrors.IsForbidden(err) {
		t.Fatalf("expected cross-namespace lease create forbidden, got %v", err)
	}
	if err := restricted.Get(ctx, client.ObjectKey{Namespace: "vpp-system", Name: "another-lease"}, &coordinationv1.Lease{}); !apierrors.IsForbidden(err) {
		t.Fatalf("expected unrelated lease get forbidden, got %v", err)
	}
	t.Log("scoped Lease create/get/update authorized; cross-namespace create and unrelated get denied")
}
