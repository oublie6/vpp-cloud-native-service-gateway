// Package dataplane owns one exclusive device session and its observed state.
package dataplane

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"sync/atomic"
	"time"

	"github.com/oublie6/vpp-cloud-native-service-gateway/internal/service"
)

type Entry struct {
	service.Translation
	ID uint32
	// 非 Maglev 规则须按当前 ID 删除后重建。无法安全识别的规则仅隔离所在 VIP。
	Recreate    bool
	Unsupported bool
}

// Session must not reconnect transparently. IDs are valid only in this session
// and while the exclusive-writer assumption holds.
type Session interface {
	DumpEntries(context.Context) ([]Entry, error)
	UpsertID(context.Context, service.Translation) (uint32, error)
	DeleteID(context.Context, uint32) error
	Close()
}

type OpenFunc func() (Session, error)

type Request struct {
	VIP     netip.Addr
	Desired []service.Service
	Claimed []service.TranslationKey
	// Reserve must durably persist new claims before returning success.
	Reserve   func(context.Context, []service.TranslationKey) error
	Authorize func(context.Context) error
	Cleanup   bool
}

type Result struct {
	Epoch    uint64
	Changes  int
	Verified bool
}

type Manager struct {
	gate        chan struct{}
	blocked     map[netip.Addr]bool
	open        OpenFunc
	interval    time.Duration
	session     Session
	epoch       uint64
	lastDump    time.Time
	actual      map[netip.Addr]map[service.TranslationKey]Entry
	dirty       map[netip.Addr]bool
	closed      bool
	dumpStarted time.Time
	current     atomic.Uint64
	changes     chan struct{}
	retry       time.Time
	backoff     time.Duration
	recovering  bool
}

func New(open OpenFunc, interval time.Duration) *Manager {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	return &Manager{changes: make(chan struct{}, 1), gate: make(chan struct{}, 1), open: open, interval: interval}
}

func (m *Manager) invalidate() {
	if m.session != nil {
		m.current.Store(0)
		connected.Set(0)
		m.notify()
		m.session.Close()
	}
	connected.Set(0)
	m.session = nil
	m.actual = nil
	m.blocked = nil
	m.dirty = nil
	m.lastDump = time.Time{}
	m.dumpStarted = time.Time{}
}

func (m *Manager) Close() {
	m.gate <- struct{}{}
	defer func() { <-m.gate }()
	m.closed = true
	m.invalidate()
}

func (m *Manager) refresh(ctx context.Context, force bool) error {
	if m.closed {
		return fmt.Errorf("dataplane manager closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.session == nil {
		if m.open == nil {
			return fmt.Errorf("dataplane connector missing")
		}
		if time.Now().Before(m.retry) {
			return fmt.Errorf("device reconnect backoff")
		}
		s, err := m.open()
		if err != nil {
			m.backoff = min(2*time.Second, max(250*time.Millisecond, 2*m.backoff))
			m.retry = time.Now().Add(m.backoff)
			return err
		}
		if s == nil {
			return fmt.Errorf("nil dataplane session")
		}
		m.session = s
		m.epoch++
		m.backoff = 0
		epoch.Set(float64(m.epoch))
		force = true
	}
	if !force && time.Since(m.lastDump) < m.interval {
		return nil
	}
	start := time.Now()
	entries, err := m.session.DumpEntries(ctx)
	recordRPC("dump", start, err)
	if err != nil {
		m.invalidate()
		return err
	}
	next := make(map[netip.Addr]map[service.TranslationKey]Entry, len(entries))
	m.blocked = make(map[netip.Addr]bool)
	ids := make(map[uint32]bool, len(entries))
	paths := 0
	for _, entry := range entries {
		if !service.IsManagedVIP(entry.Key.VIP) {
			continue
		}
		if entry.Unsupported || entry.Key.Validate() != nil {
			m.blocked[entry.Key.VIP] = true
			continue
		}
		vip := entry.Key.VIP
		if _, ok := next[vip][entry.Key]; ok || ids[entry.ID] || entry.ID == ^uint32(0) {
			m.invalidate()
			return fmt.Errorf("duplicate dataplane key or invalid/duplicate ID")
		}
		ids[entry.ID] = true
		paths += len(entry.Backends)
		if next[vip] == nil {
			// 单端口常见路径只复用已逐字段匹配的桶。整表仍重新检查缺失、冲突及 ID。
			prev := m.actual[vip]
			if old, ok := prev[entry.Key]; ok && len(prev) == 1 && old.ID == entry.ID && old.Recreate == entry.Recreate && slices.Equal(old.Backends, entry.Backends) {
				next[vip] = prev
				continue
			}
			next[vip] = make(map[service.TranslationKey]Entry)
		}
		entry.Backends = slices.Clone(entry.Backends)
		next[entry.Key.VIP][entry.Key] = entry
	}
	m.actual = next
	m.dirty = make(map[netip.Addr]bool)
	m.dumpStarted = start
	m.lastDump = time.Now()
	if m.current.Swap(m.epoch) == 0 {
		connected.Set(1)
		if m.epoch > 1 {
			m.recovering = true
			m.notify()
		}
	}
	lastDump.SetToCurrentTime()
	observed.Set(float64(paths))
	return nil
}

func keyLess(a, b service.TranslationKey) int {
	if a.Port != b.Port {
		return int(a.Port) - int(b.Port)
	}
	if a.Protocol < b.Protocol {
		return -1
	}
	if a.Protocol > b.Protocol {
		return 1
	}
	return 0
}

func (m *Manager) Sync(ctx context.Context, req Request) (Result, error) {
	// 只读观察无需预授权。每次预留和设备副作用仍在锁内直接校验。
	result, err := m.apply(ctx, req)
	if err != nil {
		return result, err
	}
	// WorkQueue 同 key 串行。最终状态复核只读取 API，不能阻塞其他 VIP 的设备访问。
	if err := req.Authorize(ctx); err != nil {
		result.Verified = false
		return result, err
	}
	if !m.Current(result.Epoch) {
		result.Verified = false
		return result, fmt.Errorf("device epoch changed during authorization")
	}
	return result, nil
}

func (m *Manager) apply(ctx context.Context, req Request) (Result, error) {
	var result Result
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if !service.IsManagedVIP(req.VIP) || req.Authorize == nil || req.Reserve == nil {
		return result, fmt.Errorf("invalid scoped request")
	}
	if req.Cleanup && len(req.Desired) != 0 {
		return result, fmt.Errorf("cleanup must have empty desired")
	}
	store := &service.Store{}
	if _, err := store.Replace(req.Desired); err != nil {
		return result, err
	}
	_, desired := store.Snapshot()
	claimed := make(map[service.TranslationKey]bool)
	for _, key := range req.Claimed {
		if key.VIP != req.VIP || key.Validate() != nil || claimed[key] {
			return result, fmt.Errorf("invalid or duplicate claim")
		}
		claimed[key] = true
	}
	want := make(map[service.TranslationKey]service.Translation)
	for _, item := range desired {
		if item.Key.VIP != req.VIP {
			return result, fmt.Errorf("cross-VIP desired state")
		}
		if len(item.Backends) != 0 {
			want[item.Key] = service.Translation{Key: item.Key, Backends: item.Backends}
		}
	}
	var reserve []service.TranslationKey
	for key := range want {
		if !claimed[key] {
			reserve = append(reserve, key)
		}
	}
	// 新预留或撤销旧端口前必须获取当前连接的 ID，避免误删复用该 ID 的其他 VIP。
	force := req.Cleanup
	for key := range claimed {
		if _, ok := want[key]; !ok {
			force = true
		}
	}
	queued := time.Now()
	select {
	case m.gate <- struct{}{}:
		entered := time.Now()
		waitSeconds.Observe(entered.Sub(queued).Seconds())
		defer func() { <-m.gate; holdSeconds.Observe(time.Since(entered).Seconds()) }()
	case <-ctx.Done():
		return result, ctx.Err()
	}
	for _, entry := range m.actual[req.VIP] {
		if entry.Recreate {
			force = true
		}
	}
	// 仅共享本请求排队之后才启动的 dump。删除、重建及同 VIP 有未验证写入时不共享。
	if len(reserve) > 0 && (!m.dumpStarted.After(queued) || m.dirty[req.VIP]) {
		force = true
	}
	if err := m.refresh(ctx, force); err != nil {
		return result, err
	}
	result.Epoch = m.epoch
	have := m.actual[req.VIP]
	if m.blocked[req.VIP] {
		return result, fmt.Errorf("unsupported translation at VIP %s", req.VIP)
	}
	for key := range have {
		if !claimed[key] {
			return result, fmt.Errorf("unknown translation at reserved VIP: %v", key)
		}
	}
	if len(reserve) > 0 {
		slices.SortFunc(reserve, keyLess)
		if err := req.Authorize(ctx); err != nil {
			return result, err
		}
		if err := req.Reserve(ctx, reserve); err != nil {
			return result, err
		}
		for _, key := range reserve {
			claimed[key] = true
		}
	}
	if have == nil {
		have = make(map[service.TranslationKey]Entry)
		m.actual[req.VIP] = have
	}
	var remove []service.TranslationKey
	for key := range have {
		if _, ok := want[key]; !ok || have[key].Recreate {
			remove = append(remove, key)
		}
	}
	slices.SortFunc(remove, keyLess)
	for _, key := range remove {
		if err := req.Authorize(ctx); err != nil {
			return result, err
		}
		start := time.Now()
		err := m.session.DeleteID(ctx, have[key].ID)
		recordRPC("delete", start, err)
		if err != nil {
			m.invalidate()
			return result, err
		}
		delete(have, key)
		m.dirty[req.VIP] = true
		result.Changes++
		repairs.Inc()
	}
	if len(remove) > 0 || req.Cleanup {
		if err := m.refresh(ctx, true); err != nil {
			return result, err
		}
		have = m.actual[req.VIP]
		if m.blocked[req.VIP] {
			return result, fmt.Errorf("unsupported translation after deletion")
		}
		for key, entry := range have {
			if _, ok := want[key]; !ok || !claimed[key] || entry.Recreate {
				return result, fmt.Errorf("unexpected translation after deletion: %v", key)
			}
		}
		if have == nil {
			have = make(map[service.TranslationKey]Entry)
			m.actual[req.VIP] = have
		}
	}
	for _, item := range desired {
		expected, ok := want[item.Key]
		if !ok {
			continue
		}
		if current, exists := have[item.Key]; exists && slices.Equal(current.Backends, expected.Backends) {
			continue
		}
		if err := req.Authorize(ctx); err != nil {
			return result, err
		}
		start := time.Now()
		id, err := m.session.UpsertID(ctx, expected)
		recordRPC("upsert", start, err)
		if err != nil {
			m.invalidate()
			return result, err
		}
		if id == ^uint32(0) {
			m.invalidate()
			return result, fmt.Errorf("invalid translation ID")
		}
		have[item.Key] = Entry{Translation: expected, ID: id}
		m.dirty[req.VIP] = true
		result.Changes++
		repairs.Inc()
	}
	// Only a successful dump after the last write can establish verification.
	// ACK-derived cache entries alone are not verification evidence.
	result.Verified = !m.dirty[req.VIP]
	return result, nil
}
