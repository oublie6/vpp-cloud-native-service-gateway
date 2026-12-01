package dataplane

import (
	"context"
	"errors"
	"net/netip"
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
