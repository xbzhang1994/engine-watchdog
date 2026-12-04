package supervisor

import (
	"context"
	"testing"
	"time"

	"watch-dog/internal/config"
	"watch-dog/internal/logging"
)

// TestCheck_BackoffResetOnRecovery 验证端口恢复时清除退避状态 (BUG-1)
func TestCheck_BackoffResetOnRecovery(t *testing.T) {
	log, _ := logging.New(t.TempDir(), logging.Info)
	defer log.Close()

	cfg := &config.Config{
		Settings: config.DefaultSettings(),
		Engines: []config.Engine{
			{Name: "test", Port: 8080, Start: "echo start"},
		},
	}

	s := New(cfg, log)
	s.listening = func(port int) bool { return false }
	s.now = func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }

	e := s.engines[0]

	// 模拟一次失败的自动拉起,触发退避
	e.mu.Lock()
	e.backoff = 2 * time.Minute
	e.notBefore = s.now().Add(2 * time.Minute)
	e.failCount = 2
	e.gaveUp = false
	e.mu.Unlock()

	// 端口恢复
	s.listening = func(port int) bool { return true }
	ctx := context.Background()
	s.check(ctx, e)

	// 验证退避和失败状态都被清除
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.backoff != 0 {
		t.Errorf("backoff 未被清除: got %v, want 0", e.backoff)
	}
	if !e.notBefore.IsZero() {
		t.Errorf("notBefore 未被清除: got %v, want zero", e.notBefore)
	}
	if e.failCount != 0 {
		t.Errorf("failCount 未被清除: got %d, want 0", e.failCount)
	}
	if e.gaveUp {
		t.Errorf("gaveUp 未被清除")
	}
}

// TestCheck_BackoffNotResetWhenBusy 验证正在重启时端口检测不干扰状态
func TestCheck_BackoffNotResetWhenBusy(t *testing.T) {
	log, _ := logging.New(t.TempDir(), logging.Info)
	defer log.Close()

	cfg := &config.Config{
		Settings: config.DefaultSettings(),
		Engines: []config.Engine{
			{Name: "test", Port: 8080, Start: "echo start"},
		},
	}

	s := New(cfg, log)
	s.listening = func(port int) bool { return false }
	s.now = func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }

	e := s.engines[0]

	// 模拟正在重启
	e.mu.Lock()
	e.busy = srcHealth
	e.failCount = 3
	e.mu.Unlock()

	ctx := context.Background()
	s.check(ctx, e)

	// 验证 failCount 未被重置(因为正在重启,跳过了检测)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.failCount != 3 {
		t.Errorf("failCount 不应该被改变: got %d, want 3", e.failCount)
	}
}

// TestNoteResult_BackoffEscalation 验证自动拉起失败时的退避递增
func TestNoteResult_BackoffEscalation(t *testing.T) {
	log, _ := logging.New(t.TempDir(), logging.Info)
	defer log.Close()

	cfg := &config.Config{
		Settings: config.DefaultSettings(),
		Engines:  []config.Engine{{Name: "test", Port: 8080, Start: "echo start"}},
	}

	s := New(cfg, log)
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }

	e := s.engines[0]

	// 第一次失败: 30s
	s.noteResult(e, srcHealth, false)
	e.mu.Lock()
	if e.backoff != initialBackoff {
		t.Errorf("第一次退避 = %v, want %v", e.backoff, initialBackoff)
	}
	if e.notBefore != now.Add(initialBackoff) {
		t.Errorf("notBefore = %v, want %v", e.notBefore, now.Add(initialBackoff))
	}
	e.mu.Unlock()

	// 第二次失败: 1m
	s.noteResult(e, srcHealth, false)
	e.mu.Lock()
	if e.backoff != 2*initialBackoff {
		t.Errorf("第二次退避 = %v, want %v", e.backoff, 2*initialBackoff)
	}
	e.mu.Unlock()

	// 成功后清除
	s.noteResult(e, srcHealth, true)
	e.mu.Lock()
	if e.backoff != 0 || !e.notBefore.IsZero() {
		t.Errorf("成功后退避未清除: backoff=%v, notBefore=%v", e.backoff, e.notBefore)
	}
	e.mu.Unlock()
}

// TestNoteResult_CronDoesNotSetBackoff 验证 cron 重启不设置退避
func TestNoteResult_CronDoesNotSetBackoff(t *testing.T) {
	log, _ := logging.New(t.TempDir(), logging.Info)
	defer log.Close()

	cfg := &config.Config{
		Settings: config.DefaultSettings(),
		Engines:  []config.Engine{{Name: "test", Port: 8080, Start: "echo start"}},
	}

	s := New(cfg, log)
	s.now = func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }

	e := s.engines[0]

	// cron 触发的重启失败不应设置退避
	s.noteResult(e, srcCron, false)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.backoff != 0 || !e.notBefore.IsZero() {
		t.Errorf("cron 失败不应设置退避: backoff=%v, notBefore=%v", e.backoff, e.notBefore)
	}
}
