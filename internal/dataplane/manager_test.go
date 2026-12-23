package dataplane

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/service"
)

type fakeDevice struct {
	entries map[service.TranslationKey]Entry
	dumps   int
	writes  int
	nextID  uint32
	loseAck bool
}

func (d *fakeDevice) DumpEntries(context.Context) ([]Entry, error) {
	d.dumps++
	var out []Entry
	for _, e := range d.entries {
		out = append(out, e)
	}
	return out, nil
}
func (d *fakeDevice) UpsertID(_ context.Context, tr service.Translation) (uint32, error) {
	d.writes++
	d.nextID++
	d.entries[tr.Key] = Entry{Translation: tr, ID: d.nextID}
	if d.loseAck {
		d.loseAck = false
		return 0, errors.New("reply lost after commit")
	}
	return d.nextID, nil
}
func (d *fakeDevice) DeleteID(_ context.Context, id uint32) error {
	for key, entry := range d.entries {
		if entry.ID == id {
			delete(d.entries, key)
			d.writes++
			return nil
		}
	}
	return errors.New("unknown ID")
}
func (*fakeDevice) Close() {}

func TestScopedRecoveryAndUnknownOwnership(t *testing.T) {
	ctx := context.Background()
	d := &fakeDevice{entries: map[service.TranslationKey]Entry{}}
	m := New(func() (Session, error) { return d, nil }, time.Hour)
	defer m.Close()
	vip := netip.MustParseAddr("198.19.0.8")
	key := service.TranslationKey{VIP: vip, Protocol: service.UDP, Port: 80}
	other := service.TranslationKey{VIP: netip.MustParseAddr("198.19.0.9"), Protocol: service.UDP, Port: 80}
	d.entries[other] = Entry{ID: 500, Translation: service.Translation{Key: other}}
	req := Request{
		VIP:       vip,
		Desired:   []service.Service{{Owner: "test", Key: key, Backends: []service.Backend{{Address: netip.MustParseAddr("192.0.2.1"), Port: 81}}}},
		Authorize: func(context.Context) error { return nil },
	}
	req.Reserve = func(_ context.Context, keys []service.TranslationKey) error {
		req.Claimed = append(req.Claimed, keys...)
		return nil
	}
	d.loseAck = true
	if _, err := m.Sync(ctx, req); err == nil || len(req.Claimed) != 1 {
		t.Fatalf("expected durable reservation and lost ACK: %v", err)
	}
	result, err := m.Sync(ctx, req)
	if err != nil || !result.Verified || result.Epoch != 2 || d.writes != 1 {
		t.Fatalf("recovery=%+v err=%v writes=%d", result, err, d.writes)
	}
	dumps := d.dumps
	if _, err := m.Sync(ctx, req); err != nil || d.dumps != dumps {
		t.Fatalf("unchanged key should not dump: %v", err)
	}
	req.Desired = nil
	req.Cleanup = true
	if result, err := m.Sync(ctx, req); err != nil || !result.Verified || len(d.entries) != 1 {
		t.Fatalf("cleanup=%+v err=%v entries=%v", result, err, d.entries)
	}
	if _, ok := d.entries[other]; !ok {
		t.Fatal("unrelated translation removed")
	}
	req.Claimed = nil
	d.entries[key] = Entry{ID: 999, Translation: service.Translation{Key: key}}
	if _, err := m.Sync(ctx, req); err == nil || len(d.entries) != 2 {
		t.Fatal("unknown translation was adopted or removed")
	}
}

func TestReservationFailurePreventsWrite(t *testing.T) {
	d := &fakeDevice{entries: map[service.TranslationKey]Entry{}}
	m := New(func() (Session, error) { return d, nil }, time.Hour)
	defer m.Close()
	key := service.TranslationKey{VIP: netip.MustParseAddr("198.19.0.8"), Protocol: service.TCP, Port: 80}
	_, err := m.Sync(context.Background(), Request{
		VIP:       key.VIP,
		Desired:   []service.Service{{Owner: "test", Key: key, Backends: []service.Backend{{Address: netip.MustParseAddr("192.0.2.1"), Port: 81}}}},
		Authorize: func(context.Context) error { return nil },
		Reserve:   func(context.Context, []service.TranslationKey) error { return errors.New("CAS conflict") },
	})
	if err == nil || d.writes != 0 {
		t.Fatalf("reservation failure did not fence write: %v", err)
	}
}

func TestRestartAndDriftUseCurrentIDs(t *testing.T) {
	ctx := context.Background()
	d := &fakeDevice{entries: map[service.TranslationKey]Entry{}}
	open := func() (Session, error) { return d, nil }
	key := service.TranslationKey{VIP: netip.MustParseAddr("198.19.0.11"), Protocol: service.TCP, Port: 80}
	tr := service.Translation{Key: key, Backends: []service.Backend{{Address: netip.MustParseAddr("192.0.2.11"), Port: 8080}}}
	req := Request{
		VIP:       key.VIP,
		Desired:   []service.Service{{Owner: "test", Key: key, Backends: tr.Backends}},
		Claimed:   []service.TranslationKey{key},
		Authorize: func(context.Context) error { return nil },
		Reserve:   func(context.Context, []service.TranslationKey) error { return errors.New("unexpected new claim") },
	}
	d.entries[key] = Entry{Translation: tr, ID: 100}
	old := New(open, time.Hour)
	if result, err := old.Sync(ctx, req); err != nil || !result.Verified {
		t.Fatalf("initial sync: %+v %v", result, err)
	}
	old.Close()
	// Device restarts with a different ID; no process-local cache survives.
	d.entries[key] = Entry{Translation: tr, ID: 901}
	next := New(open, time.Nanosecond)
	defer next.Close()
	if result, err := next.Sync(ctx, req); err != nil || !result.Verified || d.writes != 0 {
		t.Fatalf("restart: %+v %v writes=%d", result, err, d.writes)
	}
	delete(d.entries, key)
	if result, err := next.Sync(ctx, req); err != nil || result.Verified || d.writes != 1 {
		t.Fatalf("drift repair: %+v %v writes=%d", result, err, d.writes)
	}
	if result, err := next.Sync(ctx, req); err != nil || !result.Verified || d.writes != 1 {
		t.Fatalf("readback: %+v %v writes=%d", result, err, d.writes)
	}
	// A fresh dump before cleanup must use the newly assigned ID.
	d.entries[key] = Entry{Translation: tr, ID: 902}
	req.Desired, req.Cleanup = nil, true
	if result, err := next.Sync(ctx, req); err != nil || !result.Verified || len(d.entries) != 0 {
		t.Fatalf("cleanup current ID: %+v %v", result, err)
	}
}

// 模拟第二个端口提交后丢回复，及删除后丢回复。
type faultSession struct {
	*fakeDevice
	closed   int
	failDump bool
}

func (f *faultSession) Close() { f.closed++ }
func (f *faultSession) DumpEntries(ctx context.Context) ([]Entry, error) {
	if f.failDump {
		return nil, context.DeadlineExceeded
	}
	return f.fakeDevice.DumpEntries(ctx)
}
func (f *faultSession) UpsertID(ctx context.Context, tr service.Translation) (uint32, error) {
	f.loseAck = f.writes == 1
	return f.fakeDevice.UpsertID(ctx, tr)
}
func (f *faultSession) DeleteID(ctx context.Context, id uint32) error {
	if err := f.fakeDevice.DeleteID(ctx, id); err != nil {
		return err
	}
	if f.writes == 3 {
		return context.DeadlineExceeded
	}
	return nil
}

func TestPartialCommitDeleteTimeoutAndIDReuse(t *testing.T) {
	d := &faultSession{fakeDevice: &fakeDevice{entries: map[service.TranslationKey]Entry{}}}
	m := New(func() (Session, error) { return d, nil }, time.Hour)
	ctx := t.Context()
	r := Request{VIP: netip.MustParseAddr("198.19.0.3"), Authorize: func(context.Context) error { return nil }, Reserve: func(context.Context, []service.TranslationKey) error { return errors.New("unexpected") }}
	for _, p := range []service.Protocol{service.TCP, service.UDP} {
		k := service.TranslationKey{VIP: r.VIP, Protocol: p, Port: 80}
		r.Claimed = append(r.Claimed, k)
		r.Desired = append(r.Desired, service.Service{Owner: "x", Key: k, Backends: []service.Backend{{Address: netip.MustParseAddr("192.0.2.3"), Port: 81}}})
	}
	if got, err := m.Sync(ctx, r); err == nil || got.Changes != 1 || d.closed != 1 {
		t.Fatalf("partial %+v %v", got, err)
	}
	if got, err := m.Sync(ctx, r); err != nil || got.Epoch != 2 || !got.Verified || d.writes != 2 {
		t.Fatalf("retry %+v %v", got, err)
	}
	k := r.Claimed[0]
	old := d.entries[k]
	other := k
	other.VIP = netip.MustParseAddr("198.19.0.5")
	d.entries[other] = Entry{ID: old.ID, Translation: service.Translation{Key: other}}
	old.ID = 90
	d.entries[k] = old
	r.Desired = nil
	if _, err := m.Sync(ctx, r); !errors.Is(err, context.DeadlineExceeded) || d.closed != 2 {
		t.Fatal(err)
	}
	d.failDump = true
	if _, err := m.Sync(ctx, r); err == nil || d.closed != 3 || d.writes != 3 {
		t.Fatal("failed dump did not fence writes")
	}
	d.failDump = false
	if got, err := m.Sync(ctx, r); err != nil || !got.Verified || got.Epoch != 4 || d.writes != 4 || len(d.entries) != 1 || d.entries[other].Key != other {
		t.Fatalf("cleanup %+v %v %v", got, err, d.entries)
	}
	m.Close()
	m.Close()
	if _, err := m.Sync(ctx, r); err == nil || d.closed != 4 {
		t.Fatal("closed manager reused")
	}
}

func TestCanceledWaiter(t *testing.T) {
	m := New(nil, 0)
	m.gate <- struct{}{}
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	if _, err := m.Sync(ctx, Request{VIP: netip.MustParseAddr("198.19.0.8"), Authorize: func(context.Context) error { return nil }, Reserve: func(context.Context, []service.TranslationKey) error { return nil }}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	<-m.gate
	m.Close()
}

func TestIncompatibleVIPAndAlgorithmDrift(t *testing.T) {
	d := &fakeDevice{entries: map[service.TranslationKey]Entry{}}
	m := New(func() (Session, error) { return d, nil }, time.Hour)
	defer m.Close()
	k := service.TranslationKey{VIP: netip.MustParseAddr("198.19.0.8"), Protocol: service.TCP, Port: 80}
	foreign := k
	foreign.VIP = netip.MustParseAddr("198.19.0.9")
	d.entries[foreign] = Entry{ID: 9, Unsupported: true, Translation: service.Translation{Key: foreign}}
	backend := []service.Backend{{Address: netip.MustParseAddr("192.0.2.8"), Port: 8080}}
	d.entries[k] = Entry{ID: 8, Recreate: true, Translation: service.Translation{Key: k, Backends: backend}}
	r := Request{VIP: k.VIP, Claimed: []service.TranslationKey{k}, Desired: []service.Service{{Owner: "x", Key: k, Backends: backend}}, Authorize: func(context.Context) error { return nil }, Reserve: func(context.Context, []service.TranslationKey) error { return errors.New("unexpected") }}
	if got, err := m.Sync(t.Context(), r); err != nil || got.Verified || got.Changes != 2 || d.entries[k].Recreate {
		t.Fatalf("recreate %+v %v", got, err)
	}
	r.VIP = foreign.VIP
	r.Claimed = nil
	r.Desired = nil
	r.Cleanup = true
	if _, err := m.Sync(t.Context(), r); err == nil || len(d.entries) != 2 || d.writes != 2 {
		t.Fatalf("unknown rule cleanup %v", err)
	}
}

func TestReadbackValidationDoesNotHoldDeviceGate(t *testing.T) {
	d := &fakeDevice{entries: map[service.TranslationKey]Entry{}}
	m := New(func() (Session, error) { return d, nil }, time.Hour)
	defer m.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	r := Request{VIP: netip.MustParseAddr("198.19.0.8"), Reserve: func(context.Context, []service.TranslationKey) error { return errors.New("unexpected") }}
	r.Authorize = func(ctx context.Context) error {
		other := r
		other.VIP = netip.MustParseAddr("198.19.0.9")
		other.Authorize = func(context.Context) error { return nil }
		_, err := m.Sync(ctx, other)
		return err
	}
	if res, err := m.Sync(ctx, r); err != nil || !res.Verified {
		t.Fatalf("gate blocked another VIP: %v", err)
	}
	if d.dumps != 1 {
		t.Fatal("expected shared dump")
	}
}

type pingDevice struct {
	*fakeDevice
	err   error
	pings int
}

func (d *pingDevice) Ping(context.Context) error { d.pings++; return d.err }

func TestHealthFence(t *testing.T) {
	d := &pingDevice{fakeDevice: &fakeDevice{}}
	m := New(func() (Session, error) { return d, nil }, time.Hour)
	defer m.Close()
	req := Request{VIP: netip.MustParseAddr("198.19.0.10"), Reserve: func(context.Context, []service.TranslationKey) error { return nil }, Authorize: func(context.Context) error { return nil }}
	ctx := t.Context()
	if _, err := m.Sync(ctx, req); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		m.check(ctx)
	}
	if d.dumps != 1 || d.pings != 10 {
		t.Fatalf("dumps %d pings %d", d.dumps, d.pings)
	}
	req.Authorize = func(context.Context) error {
		d.err = errors.New("disconnected")
		m.check(ctx)
		if m.Current(1) || m.actual != nil || len(m.Changes()) != 1 {
			t.Fatal("stale connection")
		}
		d.err = nil
		m.check(ctx)
		return nil
	}
	if res, err := m.Sync(ctx, req); err == nil || res.Verified || !m.Current(2) || d.dumps != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := m.RunHealth(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestNewClaimMustObserveLateForeignKey(t *testing.T) {
	d := &fakeDevice{entries: map[service.TranslationKey]Entry{}}
	m := New(func() (Session, error) { return d, nil }, time.Hour)
	defer m.Close()
	vip := netip.MustParseAddr("198.19.0.9")
	k := service.TranslationKey{VIP: vip, Protocol: service.UDP, Port: 80}
	r := Request{VIP: vip, Authorize: func(context.Context) error { return nil }, Reserve: func(context.Context, []service.TranslationKey) error { t.Fatal("reserved foreign key"); return nil }}
	if _, err := m.Sync(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	d.entries[k] = Entry{Translation: service.Translation{Key: k}, ID: 42}
	r.Desired = []service.Service{{Owner: "test", Key: k, Backends: []service.Backend{{Address: netip.MustParseAddr("192.0.2.1"), Port: 80}}}}
	if _, err := m.Sync(t.Context(), r); err == nil || d.dumps != 2 || d.writes != 0 {
		t.Fatalf("foreign rule %v dumps %d", err, d.dumps)
	}
}

func TestConcurrentHealthShutdown(t *testing.T) {
	d := &pingDevice{fakeDevice: &fakeDevice{}}
	m := New(func() (Session, error) { return d, nil }, time.Hour)
	ctx := t.Context()
	r := Request{VIP: netip.MustParseAddr("198.19.0.9"), Authorize: func(context.Context) error { return nil }, Reserve: func(context.Context, []service.TranslationKey) error { return nil }}
	if _, err := m.Sync(ctx, r); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 20 {
				m.check(ctx)
				_, _ = m.Sync(ctx, r)
			}
		})
	}
	wg.Go(m.Close)
	wg.Wait()
	if m.current.Load() != 0 || m.session != nil {
		t.Fatal("session survived shutdown")
	}
}
