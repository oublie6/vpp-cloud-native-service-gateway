package dataplane

import (
	"context"
	"time"
)

func (m *Manager) Current(epoch uint64) bool { return epoch != 0 && m.current.Load() == epoch }
func (m *Manager) Changes() <-chan struct{}  { return m.changes }
func (m *Manager) notify() {
	select {
	case m.changes <- struct{}{}:
	default:
	}
}

// RunHealth 与写操作共用串行域。只在设备模式启动，首次连接仍由 Sync 建立。
func (m *Manager) RunHealth(ctx context.Context) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			m.check(ctx)
		}
	}
}
func (m *Manager) check(ctx context.Context) {
	select {
	case m.gate <- struct{}{}:
		defer func() { <-m.gate }()
	case <-ctx.Done():
		return
	}
	if m.closed || m.epoch == 0 {
		return
	}
	ctx, cancelCheck := context.WithTimeout(ctx, 5*time.Second)
	defer cancelCheck()
	if m.session == nil {
		_ = m.refresh(ctx, true)
		return
	}
	if p, ok := m.session.(interface{ Ping(context.Context) error }); ok {
		probe, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
		defer cancel()
		start := time.Now()
		err := p.Ping(probe)
		recordRPC("ping", start, err)
		if err != nil {
			m.invalidate()
			return
		}
	}
	// 重连后首批修复仅补一次共享读回，其余仍由正常周期审计。
	if m.recovering && len(m.dirty) > 0 {
		m.recovering = false
		if m.refresh(ctx, true) == nil {
			m.notify()
		}
	}
}
