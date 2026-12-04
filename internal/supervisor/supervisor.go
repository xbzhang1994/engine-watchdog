// Package supervisor 是看门狗的核心: 为每个引擎运行端口检测(自动拉起)和 cron 定时重启。
//
// 两个功能相互独立: port 为 0 就不做端口检测,cron 为空就不做定时重启。
// 但它们共用同一份 stop/start 命令,所以每个引擎同一时刻只允许一个重启动作在执行(busy 标志):
//
//   - 定时重启期间端口必然会短暂关闭,端口检测发现 busy 时直接跳过,不计入失败次数,也不会触发自动拉起;
//   - 自动拉起进行中到点的 cron 任务会被跳过并记录日志,等下一个周期再执行。
package supervisor

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"watch-dog/internal/config"
	"watch-dog/internal/logging"
	"watch-dog/internal/portcheck"
	"watch-dog/internal/shell"
)

// CommandRunner 是执行 stop/start 命令的能力,测试中可替换。
type CommandRunner interface {
	Run(ctx context.Context, label, command string, timeout time.Duration) (string, error)
	Start(label, command string, onExit func(path string, err error)) (string, error)
}

const (
	srcHealth = "HEALTH" // 端口检测触发的自动拉起
	srcCron   = "CRON"   // 定时任务触发的重启

	tailLines      = 20
	initialBackoff = 30 * time.Second
	maxBackoff     = 5 * time.Minute
)

// engineState 是单个引擎的运行状态。
type engineState struct {
	cfg config.Engine

	mu        sync.Mutex
	busy      string      // 非空表示正在执行重启,值为触发来源
	failCount int         // 连续检测失败次数
	restarts  []time.Time // 窗口内自动拉起的时间点
	gaveUp    bool        // 已达到重启次数上限,等窗口过去后才会再尝试
	backoff   time.Duration
	notBefore time.Time // 自动拉起失败后的退避截止时间
}

// Supervisor 管理所有引擎。
type Supervisor struct {
	cfg    *config.Config
	log    *logging.Logger
	runner CommandRunner

	// 以下字段仅测试中替换。
	listening func(port int) bool
	stopPause time.Duration // stop 执行后、start 前的等待
	pollEvery time.Duration // 等待端口就绪时的轮询间隔
	now       func() time.Time

	engines []*engineState
}

// New 创建 Supervisor。命令输出写入日志目录。
func New(cfg *config.Config, log *logging.Logger) *Supervisor {
	s := &Supervisor{
		cfg:       cfg,
		log:       log,
		runner:    shell.New(cfg.Settings.LogDir),
		listening: portcheck.IsListening,
		stopPause: 2 * time.Second,
		pollEvery: 2 * time.Second,
		now:       time.Now,
	}
	for _, e := range cfg.Engines {
		s.engines = append(s.engines, &engineState{cfg: e})
	}
	return s
}

// Run 启动所有检测和定时任务,阻塞到 ctx 结束。
func (s *Supervisor) Run(ctx context.Context) {
	c := cron.New() // 使用本机时区,标准 5 段表达式
	var wg sync.WaitGroup

	for _, e := range s.engines {
		e := e
		cfg := e.cfg
		portDesc, cronDesc := "未启用", "未启用"
		if cfg.Port > 0 {
			portDesc = fmt.Sprintf("端口 %d, 每 %v 检测一次", cfg.Port, s.cfg.Settings.Interval.Std())
		}
		if cfg.Cron != "" {
			cronDesc = cfg.Cron
		}
		s.log.Infof("引擎 %s: 自动拉起=%s; 定时重启=%s", cfg.Name, portDesc, cronDesc)

		if cfg.Cron != "" {
			// 表达式已在加载配置时校验过。
			if _, err := c.AddFunc(cfg.Cron, func() { s.cronJob(ctx, e) }); err != nil {
				s.log.Errorf("[CRON][%s] 注册定时任务失败: %v", cfg.Name, err)
			}
		}
		if cfg.Port > 0 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.healthLoop(ctx, e)
			}()
		}
	}
	c.Start()

	<-ctx.Done()
	<-c.Stop().Done() // 等待进行中的定时任务退出(任务内部感知 ctx,会很快结束)
	wg.Wait()
}

// acquire 尝试占用引擎的重启权。已被占用时返回当前占用者。
func (s *Supervisor) acquire(e *engineState, src string) (bool, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return s.acquireLocked(e, src)
}

func (s *Supervisor) acquireLocked(e *engineState, src string) (bool, string) {
	if e.busy != "" {
		return false, e.busy
	}
	e.busy = src
	e.failCount = 0
	return true, ""
}

func (s *Supervisor) release(e *engineState) {
	e.mu.Lock()
	e.busy = ""
	e.failCount = 0
	e.mu.Unlock()
}

// cronJob 是定时任务触发时的处理。
func (s *Supervisor) cronJob(ctx context.Context, e *engineState) {
	name := e.cfg.Name
	s.log.Infof("[CRON][%s] 定时任务触发", name)
	ok, by := s.acquire(e, srcCron)
	if !ok {
		s.log.Warnf("[CRON][%s] 本次定时重启已跳过: 该引擎正在执行 %s 重启", name, by)
		return
	}
	s.restart(ctx, e, srcCron)
}

func (s *Supervisor) healthLoop(ctx context.Context, e *engineState) {
	t := time.NewTicker(s.cfg.Settings.Interval.Std())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.check(ctx, e)
		}
	}
}

// check 做一次端口检测,连续失败达到阈值时触发自动拉起。
func (s *Supervisor) check(ctx context.Context, e *engineState) {
	set := s.cfg.Settings
	name, port := e.cfg.Name, e.cfg.Port
	tag := fmt.Sprintf("[%s][%s:%d]", srcHealth, name, port)

	if s.listening(port) {
		e.mu.Lock()
		hadFail, wasGaveUp := e.failCount > 0, e.gaveUp
		hadBackoff := e.backoff > 0
		e.failCount, e.gaveUp = 0, false
		e.backoff, e.notBefore = 0, time.Time{}
		e.mu.Unlock()
		switch {
		case wasGaveUp:
			s.log.Infof("%s 端口已恢复, 自动拉起重新启用", tag)
		case hadFail:
			s.log.Infof("%s 端口已恢复, 失败计数清零", tag)
		case hadBackoff:
			s.log.Debugf("%s 端口已恢复, 退避状态清除", tag)
		}
		return
	}

	e.mu.Lock()
	if e.busy != "" {
		// 正在重启: 端口关闭是预期内的,不计入失败。
		e.mu.Unlock()
		s.log.Debugf("%s 端口未监听, 但引擎正在执行 %s 重启, 本轮跳过", tag, e.busy)
		return
	}
	e.failCount++
	n := e.failCount
	e.mu.Unlock()

	s.log.Warnf("%s 端口未监听 (%d/%d)", tag, n, set.FailThreshold)
	if n < set.FailThreshold {
		return
	}

	e.mu.Lock()
	now := s.now()
	window := set.RestartWindow.Std()
	kept := e.restarts[:0]
	for _, t := range e.restarts {
		if now.Sub(t) < window {
			kept = append(kept, t)
		}
	}
	e.restarts = kept
	if len(e.restarts) >= set.MaxRestarts {
		if !e.gaveUp {
			e.gaveUp = true
			s.log.Errorf("%s %v 内已自动重启 %d 次仍未恢复, 暂停自动拉起, 请人工检查引擎; 窗口过后会再次尝试",
				tag, window, len(e.restarts))
		}
		e.failCount = 0
		e.mu.Unlock()
		return
	}
	if now.Before(e.notBefore) {
		wait := e.notBefore.Sub(now).Round(time.Second)
		e.mu.Unlock()
		s.log.Debugf("%s 上次拉起失败, 退避中, %v 后再试", tag, wait)
		return
	}
	ok, _ := s.acquireLocked(e, srcHealth)
	if ok {
		e.restarts = append(e.restarts, now)
	}
	e.mu.Unlock()
	if !ok {
		return
	}
	s.log.Warnf("%s 连续 %d 次未监听, 判定引擎已停止, 开始自动拉起", tag, set.FailThreshold)
	s.restart(ctx, e, srcHealth)
}

// restart 执行 stop(可选)和 start,并在配置了端口时等待端口就绪。调用前须已 acquire,返回时释放。
func (s *Supervisor) restart(ctx context.Context, e *engineState, src string) {
	defer s.release(e)

	set := s.cfg.Settings
	name, port := e.cfg.Name, e.cfg.Port
	tag := fmt.Sprintf("[%s][%s]", src, name)
	begin := time.Now()

	if e.cfg.Stop != "" {
		s.log.Infof("%s 执行停止命令: %s", tag, e.cfg.Stop)
		path, err := s.runner.Run(ctx, name+"-stop", e.cfg.Stop, set.StopTimeout.Std())
		if err != nil {
			// stop 失败不阻止 start: 常见情况是引擎已经不在了。
			s.log.Warnf("%s 停止命令返回错误(仍继续启动): %v\n%s", tag, err, shell.Tail(path, tailLines))
		} else {
			s.log.Infof("%s 停止命令完成, 输出: %s", tag, path)
		}
		if !sleepCtx(ctx, s.stopPause) {
			return
		}
	} else {
		s.log.Infof("%s 未配置停止命令, 直接启动", tag)
	}

	s.log.Infof("%s 执行启动命令: %s", tag, e.cfg.Start)
	path, err := s.runner.Start(name+"-start", e.cfg.Start, func(p string, err error) {
		if err != nil {
			s.log.Warnf("%s 启动命令已退出, 返回错误: %v\n%s", tag, err, shell.Tail(p, tailLines))
		} else {
			s.log.Debugf("%s 启动命令已退出, 退出码 0", tag)
		}
	})
	if err != nil {
		s.log.Errorf("%s 启动命令执行失败: %v", tag, err)
		s.noteResult(e, src, false)
		return
	}
	s.log.Infof("%s 启动命令已执行, 输出: %s", tag, path)

	if port == 0 {
		s.log.Infof("%s 未配置端口, 不等待就绪", tag)
		return
	}

	// 计算启动延迟
	var startDelay time.Duration
	if e.cfg.StartDelay != nil {
		startDelay = time.Duration(*e.cfg.StartDelay) * time.Second
	} else {
		startDelay = time.Duration(s.cfg.Settings.DefaultStartDelay) * time.Second
	}

	// 启动延迟：先等待应用初始化，不检测端口
	if startDelay > 0 {
		s.log.Debugf("%s 等待 %v 后开始检测端口", tag, startDelay)
		delayTimer := time.NewTimer(startDelay)
		select {
		case <-ctx.Done():
			delayTimer.Stop()
			return
		case <-delayTimer.C:
		}
	}

	// 开始轮询检测
	deadline := time.NewTimer(set.StartTimeout.Std())
	defer deadline.Stop()
	poll := time.NewTicker(s.pollEvery)
	defer poll.Stop()
	for {
		if s.listening(port) {
			s.log.Infof("%s 启动成功, 端口 %d 已就绪, 耗时 %v", tag, port, time.Since(begin).Round(time.Second))
			s.noteResult(e, src, true)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			s.log.Errorf("%s 启动超时: %v 内端口 %d 仍未就绪。启动输出末尾:\n%s",
				tag, set.StartTimeout.Std(), port, shell.Tail(path, tailLines))
			s.noteResult(e, src, false)
			return
		case <-poll.C:
		}
	}
}

// noteResult 记录自动拉起的结果: 失败时设置退避(30s 起翻倍,最长 5 分钟),成功时清除。
func (s *Supervisor) noteResult(e *engineState, src string, ok bool) {
	if src != srcHealth {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if ok {
		e.backoff, e.notBefore = 0, time.Time{}
		return
	}
	if e.backoff == 0 {
		e.backoff = initialBackoff
	} else if e.backoff *= 2; e.backoff > maxBackoff {
		e.backoff = maxBackoff
	}
	e.notBefore = s.now().Add(e.backoff)
}

// sleepCtx 等待 d,ctx 结束时提前返回 false。
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
