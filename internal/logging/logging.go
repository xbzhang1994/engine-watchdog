// Package logging 提供按天切割、带等级、自动清理过期文件的日志。
//
// 切割发生在写入时: 每次写日志先比较当天日期,日期变了就关闭旧文件、打开新文件,
// 不依赖后台定时器,也不会泄漏文件句柄。
package logging

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// FilePrefix 是主日志文件名前缀,完整文件名形如 engine-watchdog-2026-12-03.log。
const FilePrefix = "engine-watchdog-"

// Level 是日志等级。
type Level int

// 日志等级,数值越大越重要。
const (
	Debug Level = iota
	Info
	Warn
	Error
)

func (l Level) String() string {
	switch l {
	case Debug:
		return "DEBUG"
	case Info:
		return "INFO"
	case Warn:
		return "WARN"
	default:
		return "ERROR"
	}
}

// ParseLevel 解析等级名称,不区分大小写。
func ParseLevel(s string) (Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return Debug, nil
	case "info":
		return Info, nil
	case "warn", "warning":
		return Warn, nil
	case "error":
		return Error, nil
	}
	return Info, fmt.Errorf("未知的日志等级 %q", s)
}

// Logger 是并发安全的按天切割日志。
type Logger struct {
	mu    sync.Mutex
	dir   string
	level Level
	now   func() time.Time
	file  *os.File
	day   string
}

// New 创建日志器并打开当天的日志文件,目录不存在时自动创建。
func New(dir string, level Level) (*Logger, error) {
	return newLogger(dir, level, time.Now)
}

func newLogger(dir string, level Level, now func() time.Time) (*Logger, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建日志目录失败: %w", err)
	}
	l := &Logger{dir: dir, level: level, now: now}
	if err := l.rotateLocked(now()); err != nil {
		return nil, fmt.Errorf("打开日志文件失败: %w", err)
	}
	return l, nil
}

// rotateLocked 在日期变化(或首次)时切换到当天的日志文件。调用方须持有 l.mu(或尚未共享 l)。
func (l *Logger) rotateLocked(t time.Time) error {
	day := t.Format("2006-01-02")
	if l.file != nil && day == l.day {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(l.dir, FilePrefix+day+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if l.file != nil {
		l.file.Close()
	}
	l.file, l.day = f, day
	return nil
}

func (l *Logger) logf(level Level, format string, args ...any) {
	if level < l.level {
		return
	}
	t := l.now()
	msg := strings.TrimRight(fmt.Sprintf(format, args...), "\n")
	// 多行内容(例如命令输出的末尾几行)缩进显示,便于和日志行区分。
	msg = strings.ReplaceAll(msg, "\n", "\n    ")
	line := fmt.Sprintf("%s %-5s %s\n", t.Format("2006-01-02 15:04:05"), level, msg)

	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.rotateLocked(t); err != nil {
		// 切换失败时继续写旧文件,不丢日志。
		fmt.Fprintf(os.Stderr, "日志切换失败: %v\n", err)
	}
	if l.file != nil {
		l.file.WriteString(line)
	}
}

// Debugf 记录调试信息。
func (l *Logger) Debugf(format string, args ...any) { l.logf(Debug, format, args...) }

// Infof 记录一般信息。
func (l *Logger) Infof(format string, args ...any) { l.logf(Info, format, args...) }

// Warnf 记录警告。
func (l *Logger) Warnf(format string, args ...any) { l.logf(Warn, format, args...) }

// Errorf 记录错误。
func (l *Logger) Errorf(format string, args ...any) { l.logf(Error, format, args...) }

// Close 关闭当前日志文件。
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

// Cleanup 删除 dir 下匹配 patterns 且修改时间早于 maxDays 天前的文件,返回被删除的文件名。
func Cleanup(dir string, maxDays int, now time.Time, patterns ...string) ([]string, error) {
	cutoff := now.AddDate(0, 0, -maxDays)
	var removed []string
	var firstErr error
	for _, p := range patterns {
		files, err := filepath.Glob(filepath.Join(dir, p))
		if err != nil {
			return removed, err
		}
		for _, f := range files {
			info, err := os.Stat(f)
			if err != nil || info.IsDir() || !info.ModTime().Before(cutoff) {
				continue
			}
			if err := os.Remove(f); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			removed = append(removed, filepath.Base(f))
		}
	}
	return removed, firstErr
}

// RunCleanup 启动时清理一次,之后每 24 小时清理一次,直到 ctx 结束。
func RunCleanup(ctx context.Context, dir string, maxDays int, patterns []string, log *Logger) {
	run := func() {
		removed, err := Cleanup(dir, maxDays, time.Now(), patterns...)
		for _, name := range removed {
			log.Infof("已删除超过 %d 天的旧日志: %s", maxDays, name)
		}
		if err != nil {
			log.Warnf("清理旧日志时出错: %v", err)
		}
	}
	run()
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}
