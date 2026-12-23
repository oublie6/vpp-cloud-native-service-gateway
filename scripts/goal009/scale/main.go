// 逻辑地址独立于设备。64 个 key 一组映射至独立内存会话，避免把十万 VIP 送入真实写路径。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/prometheus/client_golang/prometheus"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/dataplane"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/kube"
	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/service"
	core "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
)

var width = 64
var registry = prometheus.NewRegistry()

func locks() (wait, hold float64) {
	metrics, err := registry.Gather()
	if err != nil {
		panic(err)
	}
	for _, metric := range metrics {
		switch metric.GetName() {
		case "vpp_manager_wait_seconds":
			wait = metric.Metric[0].Histogram.GetSampleSum()
		case "vpp_manager_hold_seconds":
			hold = metric.Metric[0].Histogram.GetSampleSum()
		}
	}
	return
}

type device struct {
	entries              map[service.TranslationKey]dataplane.Entry
	mgr                  *dataplane.Manager
	id                   uint32
	writes, dumps, scans int
	fail                 bool
	dumpNS               int64
}

func (d *device) Close() {}
func (d *device) DumpEntries(context.Context) ([]dataplane.Entry, error) {
	start := time.Now()
	d.dumps++
	if d.fail {
		d.fail = false
		return nil, fmt.Errorf("injected disconnect")
	}
	d.scans += len(d.entries)
	out := make([]dataplane.Entry, 0, len(d.entries))
	for _, v := range d.entries {
		out = append(out, v)
	}
	d.dumpNS += time.Since(start).Nanoseconds()
	return out, nil
}
func (d *device) UpsertID(_ context.Context, v service.Translation) (uint32, error) {
	d.id++
	d.writes++
	d.entries[v.Key] = dataplane.Entry{Translation: v, ID: d.id}
	return d.id, nil
}
func (d *device) DeleteID(_ context.Context, id uint32) error {
	for k, v := range d.entries {
		if v.ID == id {
			delete(d.entries, k)
			d.writes++
			return nil
		}
	}
	return fmt.Errorf("missing ID %d", id)
}
func (d *device) restart() {
	if d.mgr != nil {
		d.mgr.Close()
	}
	d.mgr = dataplane.New(func() (dataplane.Session, error) { return d, nil }, time.Second)
}

type object struct {
	logical                 netip.Addr
	key                     service.TranslationKey
	version                 int
	multi, deleted, claimed bool
	model                   []service.Service
}

func (o *object) backends() []service.Backend {
	v := []service.Backend{{Address: netip.MustParseAddr("192.0.2.1"), Port: uint16(8000 + o.version)}}
	if o.multi {
		v = append(v, service.Backend{Address: netip.MustParseAddr("192.0.2.2"), Port: 8080})
	}
	return v
}
func (o *object) plan() []service.Service {
	if o.deleted {
		return nil
	}
	name := o.logical.String()
	svc := &core.Service{ObjectMeta: meta.ObjectMeta{Name: name, Namespace: "bench", Annotations: map[string]string{kube.VIPAnnotation: o.key.VIP.String()}}, Spec: core.ServiceSpec{Ports: []core.ServicePort{{Port: 80, Protocol: core.ProtocolTCP}}}}
	var eps []*discovery.EndpointSlice
	for _, b := range o.backends() {
		p := int32(b.Port)
		eps = append(eps, &discovery.EndpointSlice{ObjectMeta: meta.ObjectMeta{Namespace: "bench", Labels: map[string]string{discovery.LabelServiceName: name}}, AddressType: discovery.AddressTypeIPv4, Ports: []discovery.EndpointPort{{Port: &p}}, Endpoints: []discovery.Endpoint{{Addresses: []string{b.Address.String()}}}})
	}
	desired, err := kube.BuildDesired([]*core.Service{svc}, eps)
	if err != nil {
		panic(err)
	}
	return desired
}
func (o *object) sync(d *device, model bool) {
	plan := o.plan()
	if model {
		var store service.Store
		if _, err := store.Replace(plan); err != nil {
			panic(err)
		}
		_, o.model = store.Snapshot()
		return
	}
	req := dataplane.Request{VIP: o.key.VIP, Desired: plan, Cleanup: o.deleted, Authorize: func(context.Context) error { return nil }, Reserve: func(_ context.Context, keys []service.TranslationKey) error {
		if len(keys) != 1 || keys[0] != o.key || o.claimed {
			return fmt.Errorf("invalid reservation")
		}
		o.claimed = true
		return nil
	}}
	if o.claimed {
		req.Claimed = []service.TranslationKey{o.key}
	}
	if _, err := d.mgr.Sync(context.Background(), req); err != nil {
		panic(err)
	}
	if o.deleted {
		o.claimed = false
	}
}
func cpu() float64 {
	var u syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
		panic(err)
	}
	return float64(u.Utime.Nano()+u.Stime.Nano()) / 1e9
}
func run(n, workers int, model bool) {
	objects := make([]object, n)
	devices := make([]device, (n+width-1)/width)
	for i := range devices {
		d := &devices[i]
		d.entries = make(map[service.TranslationKey]dataplane.Entry)
		d.restart()
	}
	for i := range objects {
		objects[i] = object{logical: netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)}), key: service.TranslationKey{VIP: netip.AddrFrom4([4]byte{198, 19, byte((i%width + 1) >> 8), byte(i%width + 1)}), Port: 80, Protocol: service.TCP}}
	}
	phases := []string{"init", "steady", "one", "ten", "burst", "repeat", "slices", "delete", "recreate", "restart", "drift"}
	if single {
		phases = append(phases, "epoch")
	}
	for _, phase := range phases {
		count := n
		switch phase {
		case "one":
			count = max(1, n/100)
		case "ten":
			count = n / 10
		case "delete", "recreate":
			count = n / 2
		case "restart":
			for i := range devices {
				devices[i].restart()
			}
		case "drift":
			for i := 0; i < n; i += 100 {
				delete(devices[i/width].entries, objects[i].key)
				objects[i].model = nil
			}
			if !model {
				time.Sleep(time.Second)
			}
		}
		for i := range devices {
			devices[i].writes = 0
			devices[i].dumps = 0
			devices[i].dumpNS = 0
			devices[i].scans = 0
		}
		q := workqueue.NewTyped[int]()
		added := make([]time.Time, n)
		wait := make([]int64, n)
		lat := make([]int64, n)
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		c := cpu()
		w0, h0 := locks()
		start := time.Now()
		if phase == "epoch" {
			d := &devices[0]
			d.fail = true
			_, err := d.mgr.Sync(context.Background(), dataplane.Request{VIP: netip.MustParseAddr("198.19.255.254"), Cleanup: true, Reserve: func(context.Context, []service.TranslationKey) error { return nil }, Authorize: func(context.Context) error { return nil }})
			if err == nil || d.fail {
				panic("missing disconnect")
			}
			for k, e := range d.entries {
				d.id++
				e.ID = d.id
				d.entries[k] = e
			}
		}
		for i := 0; i < count; i++ {
			k := i
			if phase == "repeat" {
				k = 0
			}
			o := &objects[k]
			switch phase {
			case "one", "ten", "burst":
				o.version++
			case "repeat":
				o.version = i % 1000
			case "slices":
				o.multi = true
			case "delete":
				o.deleted = true
			case "recreate":
				o.deleted = false
			}
			if added[k].IsZero() {
				added[k] = time.Now()
			}
			q.Add(k)
		}
		input := time.Since(start)
		depth := q.Len()
		q.ShutDown()
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				for {
					i, stop := q.Get()
					if stop {
						return
					}
					wait[i] = time.Since(added[i]).Microseconds()
					objects[i].sync(&devices[i/width], model)
					lat[i] = time.Since(added[i]).Microseconds()
					q.Done(i)
				}
			})
		}
		wg.Wait()
		elapsed := time.Since(start)
		used := cpu() - c
		runtime.ReadMemStats(&b)
		w1, h1 := locks()
		scans, writes, dumps, paths := 0, 0, 0, 0
		var dumpNS int64
		for i := range devices {
			d := &devices[i]
			scans += d.scans
			writes += d.writes
			dumps += d.dumps
			dumpNS += d.dumpNS
		}
		for i := range objects {
			o := &objects[i]
			e, found := devices[i/width].entries[o.key]
			key, backends := e.Key, e.Backends
			if model {
				found = len(o.model) > 0
				if found {
					key = o.model[0].Key
					backends = o.model[0].Backends
				}
			} else if o.claimed == o.deleted {
				panic("ledger mismatch")
			}
			if o.deleted == found || found && (key != o.key || !slices.Equal(o.backends(), backends)) {
				panic(fmt.Sprintf("%s mismatch %d", phase, i))
			}
			paths += len(backends)
		}
		slices.Sort(lat[:depth])
		slices.Sort(wait[:depth])
		var usage syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
			panic(err)
		}
		result := map[string]any{"scans": scans, "wait_s": w1 - w0, "hold_s": h1 - h0, "model": model, "n": n, "workers": workers, "phase": phase, "paths": paths, "events": count, "depth": depth, "dedup": 1 - float64(depth)/float64(count), "input_rate": float64(count) / input.Seconds(), "qps": float64(depth) / elapsed.Seconds(), "seconds": elapsed.Seconds(), "p50_us": lat[depth/2], "p95_us": lat[depth*95/100], "p99_us": lat[depth*99/100], "queue_p95_us": wait[depth*95/100], "cpu_seconds": used, "heap_bytes": b.HeapAlloc, "max_rss_kib": usage.Maxrss, "gc": b.NumGC - a.NumGC, "alloc_op": (b.Mallocs - a.Mallocs) / uint64(depth), "goroutines": runtime.NumGoroutine(), "api": 0, "writes": writes, "dumps": dumps, "dump_ns": dumpNS, "retries": 0, "verified": n}
		if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
			panic(err)
		}
	}
	for i := range devices {
		devices[i].mgr.Close()
	}
}

var single bool

func main() {
	dataplane.RegisterMetrics(registry)
	flag.BoolVar(&single, "single", false, "single fake device")
	n := flag.Int("n", 1000, "logical services")
	w := flag.Int("workers", 4, "workers")
	model := flag.Bool("model", false, "memory only")
	flag.Parse()
	if single {
		if *model || *n > 65532 {
			panic("invalid single")
		}
		width = *n
	}
	if *n < 64 || *n > 1<<24 || *w < 1 || *w > 64 {
		panic("invalid size")
	}
	run(*n, *w, *model)
}
