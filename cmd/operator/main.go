package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	network "github.com/oublie6/vpp-cloud-native-service-gateway/api/v1alpha1"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/controller"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/dataplane"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/vppcnat"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func run() error {
	namespaces := flag.String("allowed-namespaces", "", "comma-separated opt-in namespaces; default denies native annotations")
	workers := flag.Int("workers", 4, "maximum concurrent reconciles per controller")
	leader := flag.Bool("leader-elect", false, "enable Kubernetes Lease election")
	leaderNamespace := flag.String("leader-election-namespace", "vpp-system", "namespace containing the election Lease and RoleBinding")
	health := flag.String("health-probe-bind-address", ":8081", "health probe address")
	metrics := flag.String("metrics-bind-address", "0", "metrics listener; disabled by default")
	socket := flag.String("device-socket", "", "explicit isolated experimental VPP socket; empty means planning-only")
	deviceID := flag.String("device-id", "", "stable isolated device identity, required for device mode")
	exclusive := flag.Bool("confirm-exclusive-experiment", false, "confirm isolated instance and stopped legacy/external writers")
	flag.Parse()
	if *socket != "" && (!*exclusive || strings.TrimSpace(*deviceID) == "" || *leader) {
		return fmt.Errorf("device mode requires stable device-id, exclusive experiment confirmation, and single instance without leader election")
	}
	if *socket == "" && (*exclusive || *deviceID != "") {
		return fmt.Errorf("device flags require device-socket")
	}
	if *leader && strings.TrimSpace(*leaderNamespace) == "" {
		return fmt.Errorf("leader-election-namespace must not be empty")
	}
	if *workers < 1 || *workers > 64 {
		return fmt.Errorf("workers must be in [1,64]")
	}
	ctrl.SetLogger(zap.New(zap.UseDevMode(false)))
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}
	if err := network.AddToScheme(scheme); err != nil {
		return err
	}
	cfg, err := ctrl.GetConfig()
	if err != nil {
		return err
	}
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                  scheme,
		Metrics:                 metricsserver.Options{BindAddress: *metrics},
		HealthProbeBindAddress:  *health,
		LeaderElection:          *leader,
		LeaderElectionID:        "vpp-operator.networking.vpp.example.io",
		LeaderElectionNamespace: *leaderNamespace,
	})
	if err != nil {
		return err
	}
	allowed := map[string]bool{}
	for _, ns := range strings.Split(*namespaces, ",") {
		if ns = strings.TrimSpace(ns); ns != "" {
			allowed[ns] = true
		}
	}
	if err := controller.RegisterIndexes(context.Background(), mgr.GetFieldIndexer()); err != nil {
		return err
	}
	native := &controller.NativeServiceReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), AllowedNamespaces: allowed}
	if err := native.SetupWithManager(mgr, *workers); err != nil {
		return err
	}
	vpp := &controller.VPPServiceReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Planner: controller.LogPlanner{}, AllowedNamespaces: allowed}
	if *socket != "" {
		dataplane.RegisterMetrics(ctrlmetrics.Registry)
		path, unlock, err := lockDeviceSocket(*socket)
		if err != nil {
			return err
		}
		defer unlock()
		device := dataplane.New(func() (dataplane.Session, error) {
			return vppcnat.Connect(path)
		}, 15*time.Second)
		defer device.Close()
		vpp.Device = device
		vpp.DeviceID = *deviceID
	}
	if err := vpp.SetupWithManager(mgr, *workers); err != nil {
		return err
	}
	if err := mgr.AddHealthzCheck("ping", healthz.Ping); err != nil {
		return err
	}
	if err := mgr.AddReadyzCheck("ping", healthz.Ping); err != nil {
		return err
	}
	return mgr.Start(ctrl.SetupSignalHandler())
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
