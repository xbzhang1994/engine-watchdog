package config

import (
	"strings"
	"testing"
)

// TestValidateEngines_WhitespaceTrimming 验证空白符标准化修复 (BUG-2)
func TestValidateEngines_WhitespaceTrimming(t *testing.T) {
	tests := []struct {
		name    string
		engines []Engine
		wantErr bool
	}{
		{
			name: "纯空格的 cron + port=0 应该被拒绝",
			engines: []Engine{
				{Name: "test", Port: 0, Cron: "   ", Start: "echo start"},
			},
			wantErr: true, // port 和 cron 至少配置一个
		},
		{
			name: "纯空格的 cron + port>0 应该通过(只做健康检查)",
			engines: []Engine{
				{Name: "test", Port: 8080, Cron: "   ", Start: "echo start"},
			},
			wantErr: false,
		},
		{
			name: "纯空格的 start 应该被拒绝",
			engines: []Engine{
				{Name: "test", Port: 8080, Start: "  "},
			},
			wantErr: true, // start 不能为空
		},
		{
			name: "有效的空白前后缀应该被修剪",
			engines: []Engine{
				{Name: "test", Port: 8080, Cron: " 0 4 * * * ", Start: " systemctl start test "},
			},
			wantErr: false,
		},
		{
			name: "空 cron + port > 0 应该通过",
			engines: []Engine{
				{Name: "test", Port: 8080, Cron: "", Start: "echo start"},
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateEngines(tt.engines)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateEngines() error = %v, wantErr %v", err, tt.wantErr)
			}
			// 验证字段被标准化
			if !tt.wantErr && len(tt.engines) > 0 {
				e := tt.engines[0]
				if strings.TrimSpace(e.Cron) != e.Cron {
					t.Errorf("Cron 未被标准化: %q", e.Cron)
				}
				if strings.TrimSpace(e.Start) != e.Start {
					t.Errorf("Start 未被标准化: %q", e.Start)
				}
			}
		})
	}
}

func TestValidateEngines_CronParsing(t *testing.T) {
	tests := []struct {
		name    string
		cron    string
		wantErr bool
	}{
		{"有效的 cron", "0 4 * * *", false},
		{"无效的 cron 段数", "0 4 *", true},
		{"无效的 cron 语法", "* * * * * *", true},
		{"空 cron", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engines := []Engine{
				{Name: "test", Port: 8080, Cron: tt.cron, Start: "echo start"},
			}
			err := validateEngines(engines)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateEngines() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
