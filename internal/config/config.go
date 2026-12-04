// Package config 读取并校验看门狗的两个配置文件:
//
//   - 引擎配置(config.json): 要守护的引擎列表,必填。
//   - 全局参数(settings.json): 日志目录/等级、检测间隔等,可省略,省略时全部使用默认值。
//
// 两个文件都使用严格解析: 出现未知字段(例如拼错的键名、旧版的 "fail-threshold")会直接报错,
// 避免"配置写错了却静默按默认值运行"。
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// DefaultSettingsFile 是未用 -settings 指定时,在 config.json 同目录下查找的全局参数文件名。
const DefaultSettingsFile = "settings.json"

// Duration 是 JSON 中以字符串书写的时间长度,例如 "10s"、"5m"、"1h30m"。
type Duration time.Duration

// Std 转换为标准库的 time.Duration。
func (d Duration) Std() time.Duration { return time.Duration(d) }

// UnmarshalJSON 只接受字符串形式,避免把数字误当成纳秒。
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errors.New(`时间必须写成字符串, 例如 "10s"、"5m"`)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("无效的时间 %q: %v", s, err)
	}
	*d = Duration(v)
	return nil
}

// Settings 是全局参数(settings.json)。
type Settings struct {
	LogDir            string   `json:"log_dir"`             // 日志目录,相对路径以 config.json 所在目录为基准
	LogLevel          string   `json:"log_level"`           // debug / info / warn / error
	LogMaxDays        int      `json:"log_max_days"`        // 日志保留天数,超期文件自动删除
	Interval          Duration `json:"interval"`            // 端口检测间隔
	FailThreshold     int      `json:"fail_threshold"`      // 连续失败多少次判定宕机并重启
	StartTimeout      Duration `json:"start_timeout"`       // 执行 start 后等待端口就绪的最长时间
	StopTimeout       Duration `json:"stop_timeout"`        // stop 命令的最长执行时间,超时强杀
	RestartWindow     Duration `json:"restart_window"`      // 自动重启次数统计窗口
	MaxRestarts       int      `json:"max_restarts"`        // 窗口内允许的最大自动重启次数
	DefaultStartDelay int      `json:"default_start_delay"` // 启动后等待多少秒再检测端口,默认 5
}

// DefaultSettings 返回默认全局参数。
func DefaultSettings() Settings {
	return Settings{
		LogDir:            "logs",
		LogLevel:          "info",
		LogMaxDays:        30,
		Interval:          Duration(10 * time.Second),
		FailThreshold:     3,
		StartTimeout:      Duration(5 * time.Minute),
		StopTimeout:       Duration(30 * time.Second),
		RestartWindow:     Duration(10 * time.Minute),
		MaxRestarts:       5,
		DefaultStartDelay: 5,
	}
}

var validLevels = map[string]bool{"debug": true, "info": true, "warn": true, "error": true}

func (s *Settings) validate() error {
	s.LogLevel = strings.ToLower(strings.TrimSpace(s.LogLevel))
	switch {
	case strings.TrimSpace(s.LogDir) == "":
		return errors.New("log_dir 不能为空")
	case !validLevels[s.LogLevel]:
		return fmt.Errorf("log_level %q 无效, 可选: debug / info / warn / error", s.LogLevel)
	case s.LogMaxDays < 1:
		return errors.New("log_max_days 必须 >= 1")
	case s.Interval <= 0:
		return errors.New("interval 必须大于 0")
	case s.FailThreshold < 1:
		return errors.New("fail_threshold 必须 >= 1")
	case s.StartTimeout <= 0:
		return errors.New("start_timeout 必须大于 0")
	case s.StopTimeout <= 0:
		return errors.New("stop_timeout 必须大于 0")
	case s.RestartWindow <= 0:
		return errors.New("restart_window 必须大于 0")
	case s.MaxRestarts < 1:
		return errors.New("max_restarts 必须 >= 1")
	case s.DefaultStartDelay < 0:
		return errors.New("default_start_delay 必须 >= 0")
	}
	return nil
}

// Engine 是一个被守护的引擎。port 与 cron 相互独立,至少配置一个。
type Engine struct {
	Name       string `json:"name"`        // 必填,仅限字母数字和 . _ -,会用在日志文件名里
	Port       int    `json:"port"`        // 为 0/省略: 不做端口检测与自动拉起
	Cron       string `json:"cron"`        // 为空/省略: 不做定时重启;标准 5 段表达式 "分 时 日 月 周"
	Stop       string `json:"stop"`        // 停止命令,可为空
	Start      string `json:"start"`       // 启动命令,必填
	StartDelay *int   `json:"start_delay"` // 启动后等待多少秒再检测端口,nil=使用全局默认,0=关闭延迟,>0=具体秒数
}

type engineFile struct {
	Engines []Engine `json:"engines"`
}

// Config 是加载后的完整配置。
type Config struct {
	ConfigPath   string   // config.json 的绝对路径
	SettingsPath string   // 实际使用的 settings.json 路径;为空表示未找到,使用默认值
	Settings     Settings // LogDir 已解析为绝对路径
	Engines      []Engine
}

// Load 加载并校验配置。settingsPath 为空时在 configPath 同目录下找 settings.json,
// 找不到则使用默认值;显式指定了 settingsPath 但文件不存在则报错。
func Load(configPath, settingsPath string) (*Config, error) {
	absCfg, err := filepath.Abs(configPath)
	if err != nil {
		return nil, err
	}
	baseDir := filepath.Dir(absCfg)

	s := DefaultSettings()
	explicit := settingsPath != ""
	if !explicit {
		settingsPath = filepath.Join(baseDir, DefaultSettingsFile)
	}
	usedSettings := settingsPath
	if err := decodeFile(settingsPath, &s); err != nil {
		if explicit || !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("读取全局参数失败: %w", err)
		}
		usedSettings = ""
	}
	if err := s.validate(); err != nil {
		return nil, fmt.Errorf("全局参数无效: %w", err)
	}
	if !filepath.IsAbs(s.LogDir) {
		s.LogDir = filepath.Join(baseDir, s.LogDir)
	}

	var ef engineFile
	if err := decodeFile(absCfg, &ef); err != nil {
		return nil, fmt.Errorf("读取引擎配置失败: %w", err)
	}
	if err := validateEngines(ef.Engines); err != nil {
		return nil, fmt.Errorf("引擎配置无效(%s): %w", absCfg, err)
	}

	// 跨配置校验: start_delay 不能超过 start_timeout
	startTimeoutSec := int(s.StartTimeout.Std().Seconds())
	for _, e := range ef.Engines {
		if e.Port == 0 {
			continue // 未配置端口则不检测,延迟无意义
		}
		delay := s.DefaultStartDelay
		if e.StartDelay != nil {
			delay = *e.StartDelay
		}
		if delay >= startTimeoutSec {
			return nil, fmt.Errorf("引擎 %s: start_delay (%ds) 必须小于 start_timeout (%ds)",
				e.Name, delay, startTimeoutSec)
		}
	}

	return &Config{ConfigPath: absCfg, SettingsPath: usedSettings, Settings: s, Engines: ef.Engines}, nil
}

// decodeFile 严格解析 JSON 文件: 拒绝未知字段、空文件和末尾多余内容,并忽略 UTF-8 BOM。
func decodeFile(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(data)) == 0 {
		return fmt.Errorf("%s: 文件为空", path)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("%s: JSON 末尾有多余内容", path)
	}
	return nil
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func validateEngines(engines []Engine) error {
	if len(engines) == 0 {
		return errors.New("engines 不能为空")
	}
	names := map[string]bool{}
	ports := map[int]string{}
	for i, e := range engines {
		if e.Name == "" {
			return fmt.Errorf("engines[%d]: name 不能为空", i)
		}
		where := fmt.Sprintf("engines[%d](%s)", i, e.Name)

		// 标准化空白符,避免纯空格值绕过验证后在运行时失败
		cronTrimmed := strings.TrimSpace(e.Cron)
		startTrimmed := strings.TrimSpace(e.Start)
		stopTrimmed := strings.TrimSpace(e.Stop)

		switch {
		case !nameRe.MatchString(e.Name):
			return fmt.Errorf("%s: name 只能包含字母、数字和 . _ -, 且以字母或数字开头", where)
		case names[e.Name]:
			return fmt.Errorf("%s: name 重复", where)
		case e.Port < 0 || e.Port > 65535:
			return fmt.Errorf("%s: port %d 无效", where, e.Port)
		case e.Port == 0 && cronTrimmed == "":
			return fmt.Errorf("%s: port 和 cron 至少配置一个, 否则这个引擎什么都不会做", where)
		case startTrimmed == "":
			return fmt.Errorf("%s: start 不能为空", where)
		case e.StartDelay != nil && *e.StartDelay < 0:
			return fmt.Errorf("%s: start_delay 必须 >= 0", where)
		}

		// 验证通过后写回标准化的值
		engines[i].Cron = cronTrimmed
		engines[i].Start = startTrimmed
		engines[i].Stop = stopTrimmed

		names[e.Name] = true
		if e.Port > 0 {
			if prev, dup := ports[e.Port]; dup {
				return fmt.Errorf("%s: port %d 与 %s 重复", where, e.Port, prev)
			}
			ports[e.Port] = e.Name
		}
		if cronTrimmed != "" {
			if _, err := cron.ParseStandard(cronTrimmed); err != nil {
				return fmt.Errorf("%s: cron %q 无效(需要 5 段 \"分 时 日 月 周\"): %v", where, cronTrimmed, err)
			}
		}
	}
	return nil
}
