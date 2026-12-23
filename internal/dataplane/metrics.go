package dataplane

import (
	"github.com/prometheus/client_golang/prometheus"
	"time"
)

// 仅按固定操作类型和结果分组。一个 Operator 独占一台设备。
var (
	rpcSeconds      = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "vpp_rpc_seconds", Help: "Duration of device operations."}, []string{"operation", "result"})
	waitSeconds     = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "vpp_manager_wait_seconds", Help: "Time waiting for the device gate.", Buckets: prometheus.ExponentialBuckets(0.000001, 4, 13)})
	holdSeconds     = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "vpp_manager_hold_seconds", Help: "Time holding the device gate.", Buckets: prometheus.ExponentialBuckets(0.000001, 4, 13)})
	connected       = prometheus.NewGauge(prometheus.GaugeOpts{Name: "vpp_session_connected", Help: "Last known session state."})
	epoch           = prometheus.NewGauge(prometheus.GaugeOpts{Name: "vpp_session_epoch", Help: "Session number in this process."})
	lastDump        = prometheus.NewGauge(prometheus.GaugeOpts{Name: "vpp_last_dump_timestamp_seconds", Help: "Last validated full dump."})
	observed        = prometheus.NewGauge(prometheus.GaugeOpts{Name: "vpp_observed_backends", Help: "Managed range backend paths in last dump."})
	repairs         = prometheus.NewCounter(prometheus.CounterOpts{Name: "vpp_translation_changes_total", Help: "Acknowledged corrections including desired changes and drift."})
	CleanupFailures = prometheus.NewCounter(prometheus.CounterOpts{Name: "vpp_finalizer_failures_total", Help: "Failed finalizer attempts."})
)

func RegisterMetrics(reg prometheus.Registerer) {
	reg.MustRegister(rpcSeconds, waitSeconds, holdSeconds, connected, epoch, lastDump, observed, repairs, CleanupFailures)
}
func recordRPC(op string, start time.Time, err error) {
	result := "success"
	if err != nil {
		result = "error"
	}
	rpcSeconds.WithLabelValues(op, result).Observe(time.Since(start).Seconds())
}
