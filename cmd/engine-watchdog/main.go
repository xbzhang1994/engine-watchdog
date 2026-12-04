// engine-watchdog 守护本机引擎进程: 端口不通时自动拉起,并支持按 cron 定时重启。
// 生产环境仅支持 Linux; Windows 编译仅用于开发测试。用法见 README.md。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"watch-dog/internal/config"
	"watch-dog/internal/logging"
	"watch-dog/internal/portcheck"
	"watch-dog/internal/shell"
	"watch-dog/internal/supervisor"
)

// version 由构建时 -ldflags "-X main.version=xxx" 注入。
var version = "dev"

func main() { os.Exit(run()) }

func run() int {
	configPath := flag.String("config", "config.json", "引擎配置文件路径")
	settingsPath := flag.String("settings", "", "全局参数文件路径, 默认取 config.json 同目录下的 settings.json(不存在则全部用默认值)")
	showVersion := flag.Bool("version", false, "打印版本后退出")
	checkOnly := flag.Bool("check", false, "只校验配置, 不启动")
	flag.Parse()

	if *showVersion {
		fmt.Println("engine-watchdog", version)
		return 0
	}

	cfg, err := config.Load(*configPath, *settingsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "配置错误: %v\n", err)
		return 1
	}
	if *checkOnly {
		fmt.Printf("配置有效: %d 个引擎, 日志目录 %s\n", len(cfg.Engines), cfg.Settings.LogDir)
		return 0
	}

	// 在启动时验证端口检测能力是否可用(配置了 port 的引擎需要)。
	for _, e := range cfg.Engines {
		if e.Port > 0 {
			if err := portcheck.Check(); err != nil {
				fmt.Fprintf(os.Stderr, "端口检测不可用: %v\n看门狗需要读取 /proc/net/tcp, 当前平台或环境不支持。\n", err)
				return 1
			}
			break
		}
	}

	level, _ := logging.ParseLevel(cfg.Settings.LogLevel) // 已在加载时校验
	log, err := logging.New(cfg.Settings.LogDir, level)
	if err != nil {
		fmt.Fprintf(os.Stderr, "初始化日志失败: %v\n", err)
		return 1
	}
	defer log.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	s := cfg.Settings
	log.Infof("engine-watchdog %s 启动, pid=%d", version, os.Getpid())
	log.Infof("引擎配置: %s", cfg.ConfigPath)
	if cfg.SettingsPath != "" {
		log.Infof("全局参数: %s", cfg.SettingsPath)
	} else {
		log.Infof("全局参数: 未找到 %s, 使用默认值", config.DefaultSettingsFile)
	}
	log.Infof("日志目录=%s 等级=%s 保留=%d天 | 检测间隔=%v 失败阈值=%d 启动超时=%v 停止超时=%v 重启上限=%d次/%v 启动延迟=%ds",
		s.LogDir, s.LogLevel, s.LogMaxDays, s.Interval.Std(), s.FailThreshold,
		s.StartTimeout.Std(), s.StopTimeout.Std(), s.MaxRestarts, s.RestartWindow.Std(), s.DefaultStartDelay)
	log.Infof("shell=%s", shell.DefaultShell())

	// 主日志和命令输出文件都放在日志目录下,按同一个保留天数清理。
	go logging.RunCleanup(ctx, s.LogDir, s.LogMaxDays,
		[]string{logging.FilePrefix + "*.log", shell.FilePrefix + "*.log"}, log)

	supervisor.New(cfg, log).Run(ctx)
	log.Infof("收到退出信号, 看门狗已停止(被守护的引擎不受影响)")
	return 0
}
