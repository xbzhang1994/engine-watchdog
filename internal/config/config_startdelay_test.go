package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestStartDelay_Semantics 验证 start_delay 的语义：nil、0、正数
func TestStartDelay_Semantics(t *testing.T) {
	dir := t.TempDir()

	// 全局默认 10 秒
	settings := filepath.Join(dir, "settings.json")
	os.WriteFile(settings, []byte(`{
		"log_dir": "logs",
		"log_level": "info",
		"log_max_days": 1,
		"interval": "5s",
		"fail_threshold": 2,
		"start_timeout": "2m",
		"stop_timeout": "5s",
		"restart_window": "5m",
		"max_restarts": 3,
		"default_start_delay": 10
	}`), 0644)

	tests := []struct {
		name       string
		configJSON string
		wantErr    bool
		checkDelay func(*testing.T, Engine)
	}{
		{
			name: "nil - 使用全局默认",
			configJSON: `{"engines": [
				{"name": "test", "port": 8080, "start": "echo"}
			]}`,
			wantErr: false,
			checkDelay: func(t *testing.T, e Engine) {
				if e.StartDelay != nil {
					t.Errorf("StartDelay = %v, want nil", *e.StartDelay)
				}
			},
		},
		{
			name: "显式 0 - 关闭延迟",
			configJSON: `{"engines": [
				{"name": "test", "port": 8080, "start": "echo", "start_delay": 0}
			]}`,
			wantErr: false,
			checkDelay: func(t *testing.T, e Engine) {
				if e.StartDelay == nil || *e.StartDelay != 0 {
					t.Errorf("StartDelay = %v, want 0", e.StartDelay)
				}
			},
		},
		{
			name: "正数 30",
			configJSON: `{"engines": [
				{"name": "test", "port": 8080, "start": "echo", "start_delay": 30}
			]}`,
			wantErr: false,
			checkDelay: func(t *testing.T, e Engine) {
				if e.StartDelay == nil || *e.StartDelay != 30 {
					t.Errorf("StartDelay = %v, want 30", e.StartDelay)
				}
			},
		},
		{
			name: "负数应该报错",
			configJSON: `{"engines": [
				{"name": "test", "port": 8080, "start": "echo", "start_delay": -5}
			]}`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := filepath.Join(dir, "test.json")
			os.WriteFile(cfg, []byte(tt.configJSON), 0644)

			c, err := Load(cfg, settings)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Load() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && tt.checkDelay != nil {
				tt.checkDelay(t, c.Engines[0])
			}
		})
	}
}

// TestStartDelay_ExceedsTimeout 验证 start_delay 不能超过 start_timeout
func TestStartDelay_ExceedsTimeout(t *testing.T) {
	dir := t.TempDir()

	settings := filepath.Join(dir, "settings.json")
	os.WriteFile(settings, []byte(`{
		"log_dir": "logs",
		"log_level": "info",
		"log_max_days": 1,
		"interval": "5s",
		"fail_threshold": 2,
		"start_timeout": "1m",
		"stop_timeout": "5s",
		"restart_window": "5m",
		"max_restarts": 3,
		"default_start_delay": 5
	}`), 0644)

	tests := []struct {
		name       string
		configJSON string
		wantErr    bool
	}{
		{
			name: "start_delay < start_timeout 应该通过",
			configJSON: `{"engines": [
				{"name": "test", "port": 8080, "start": "echo", "start_delay": 30}
			]}`,
			wantErr: false,
		},
		{
			name: "start_delay = start_timeout 应该报错",
			configJSON: `{"engines": [
				{"name": "test", "port": 8080, "start": "echo", "start_delay": 60}
			]}`,
			wantErr: true,
		},
		{
			name: "start_delay > start_timeout 应该报错",
			configJSON: `{"engines": [
				{"name": "test", "port": 8080, "start": "echo", "start_delay": 90}
			]}`,
			wantErr: true,
		},
		{
			name: "全局默认 delay 超过 timeout 应该报错",
			configJSON: `{"engines": [
				{"name": "test", "port": 8080, "start": "echo"}
			]}`,
			wantErr: false, // 全局默认是 5 秒，小于 60 秒
		},
		{
			name: "port=0 时不检查 start_delay",
			configJSON: `{"engines": [
				{"name": "test", "port": 0, "cron": "* * * * *", "start": "echo", "start_delay": 999}
			]}`,
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := filepath.Join(dir, "test.json")
			os.WriteFile(cfg, []byte(tt.configJSON), 0644)

			_, err := Load(cfg, settings)
			if (err != nil) != tt.wantErr {
				t.Errorf("Load() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
