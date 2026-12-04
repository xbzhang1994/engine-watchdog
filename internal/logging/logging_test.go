package logging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 跨午夜时必须切到新一天的文件,且两天的内容互不混入。
func TestRotateAcrossMidnight(t *testing.T) {
	dir := t.TempDir()
	cur := time.Date(2026, 12, 3, 23, 59, 58, 0, time.Local)
	l, err := newLogger(dir, Info, func() time.Time { return cur })
	if err != nil {
		t.Fatal(err)
	}
	l.Infof("before midnight")
	cur = time.Date(2026, 12, 4, 0, 0, 1, 0, time.Local)
	l.Infof("after midnight")
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	read := func(day string) string {
		b, err := os.ReadFile(filepath.Join(dir, FilePrefix+day+".log"))
		if err != nil {
			t.Fatalf("读取 %s 的日志失败: %v", day, err)
		}
		return string(b)
	}
	d3, d4 := read("2026-12-03"), read("2026-12-04")
	if !strings.Contains(d3, "before midnight") || strings.Contains(d3, "after midnight") {
		t.Errorf("12-03 日志内容不对: %q", d3)
	}
	if !strings.Contains(d4, "after midnight") || strings.Contains(d4, "before midnight") {
		t.Errorf("12-04 日志内容不对: %q", d4)
	}
}

// 只删除匹配模式且早于保留期的文件。
func TestCleanup(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.Local)
	mk := func(name string, age time.Duration) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(-age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	const day = 24 * time.Hour
	mk("engine-watchdog-2026-11-01.log", 40*day)
	mk("cmd-a-start-20261101-000000.log", 40*day)
	mk("engine-watchdog-2026-12-03.log", 1*day)
	mk("cmd-a-start-20261203-000000.log", 29*day)
	mk("other.log", 40*day)

	removed, err := Cleanup(dir, 30, now, FilePrefix+"*.log", "cmd-*.log")
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 {
		t.Errorf("删除了 %v, 期望 2 个", removed)
	}
	for _, gone := range []string{"engine-watchdog-2026-11-01.log", "cmd-a-start-20261101-000000.log"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Errorf("%s 应该被删除", gone)
		}
	}
	for _, kept := range []string{"engine-watchdog-2026-12-03.log", "cmd-a-start-20261203-000000.log", "other.log"} {
		if _, err := os.Stat(filepath.Join(dir, kept)); err != nil {
			t.Errorf("%s 应该保留: %v", kept, err)
		}
	}
}
