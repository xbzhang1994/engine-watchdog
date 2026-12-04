// Package shell 在 bash 中执行 stop/start 命令,并把输出落到日志目录。
//
// 设计要点:
//
//  1. 命令文本放在环境变量 WATCHDOG_COMMAND 里,bash 的命令行固定为 `bash -c 'eval "$WATCHDOG_COMMAND"'`。
//     如果写成 `bash -c "命令"`,bash 自己的命令行就包含命令文本,stop 命令写成 `pkill -f '某个jar名'` 时
//     pkill 会把执行它的 bash 一起杀掉(早期版本出现过 "signal: terminated")。
//  2. 命令的 stdin 是 /dev/null。脚本里如果有交互提示(例如 "yes or no"),读到 EOF 后直接继续或退出,不会卡住,
//     也不会像 `bash -s` 那样把后续脚本内容当成输入吞掉。
//  3. 每条命令放在独立的会话(setsid)中。超时可以整组强杀;start 启动的引擎也不属于看门狗的进程组,
//     看门狗退出不会连带杀掉引擎。
package shell

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// FilePrefix 是命令输出文件的前缀,完整文件名形如 cmd-<label>-20261203-140000.log。
const FilePrefix = "cmd-"

// envCommand 是传递命令文本的环境变量名。
const envCommand = "WATCHDOG_COMMAND"

// Runner 执行命令。
type Runner struct {
	Dir   string           // 命令输出文件目录
	Shell string           // 默认自动查找: bash,找不到则用 sh
	Now   func() time.Time // 默认 time.Now
}

// New 创建 Runner,命令输出写入 dir。
func New(dir string) *Runner { return &Runner{Dir: dir} }

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// newOutput 创建本次命令的输出文件,并写入时间和命令作为文件头。
func (r *Runner) newOutput(label, command string) (*os.File, string, error) {
	if err := os.MkdirAll(r.Dir, 0o755); err != nil {
		return nil, "", fmt.Errorf("创建输出目录失败: %w", err)
	}
	t := r.now()
	base := fmt.Sprintf("%s%s-%s", FilePrefix, label, t.Format("20060102-150405"))
	for i := 0; i < 1000; i++ {
		name := base + ".log"
		if i > 0 {
			name = fmt.Sprintf("%s-%d.log", base, i)
		}
		path := filepath.Join(r.Dir, name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return nil, "", fmt.Errorf("创建输出文件失败: %w", err)
		}
		fmt.Fprintf(f, "# %s\n# %s\n", t.Format("2006-01-02 15:04:05"), command)
		return f, path, nil
	}
	return nil, "", fmt.Errorf("无法为 %s 创建不重名的输出文件", base)
}

// shellCandidates 是未指定 Shell 时依次尝试的绝对路径,优先 bash,其次 POSIX sh。
var shellCandidates = []string{"/bin/bash", "/usr/bin/bash", "/usr/local/bin/bash", "/bin/sh", "/usr/bin/sh"}

// pickShell 返回第一个存在的 shell。exists 判断路径是否存在,lookPath 在 PATH 中查找命令。
// 都找不到时返回 /bin/sh,让启动时的错误信息指向一个明确的路径。
func pickShell(exists func(string) bool, lookPath func(string) (string, error)) string {
	for _, p := range shellCandidates[:3] {
		if exists(p) {
			return p
		}
	}
	if p, err := lookPath("bash"); err == nil {
		return p
	}
	for _, p := range shellCandidates[3:] {
		if exists(p) {
			return p
		}
	}
	if p, err := lookPath("sh"); err == nil {
		return p
	}
	return "/bin/sh"
}

// DefaultShell 返回当前机器上实际会用到的 shell 路径。
func DefaultShell() string {
	return pickShell(func(p string) bool {
		info, err := os.Stat(p)
		return err == nil && !info.IsDir()
	}, exec.LookPath)
}

func (r *Runner) command(script string, out *os.File) *exec.Cmd {
	sh := r.Shell
	if sh == "" {
		sh = DefaultShell()
	}
	cmd := exec.Command(sh, "-c", `eval "$`+envCommand+`"`)
	cmd.Env = append(os.Environ(), envCommand+"="+script)
	cmd.Stdin = nil // /dev/null
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.SysProcAttr = procAttr()
	return cmd
}

// Run 执行命令并等待结束,超过 timeout 或 ctx 取消时强制终止整个进程组。
// 返回输出文件路径。命令以非 0 退出时 err 为 *exec.ExitError。
func (r *Runner) Run(ctx context.Context, label, command string, timeout time.Duration) (string, error) {
	f, path, err := r.newOutput(label, command)
	if err != nil {
		return "", err
	}
	defer f.Close()

	cmd := r.command(command, f)
	if err := cmd.Start(); err != nil {
		return path, fmt.Errorf("启动 shell 失败: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return path, err
	case <-timer.C:
		killGroup(cmd)
		<-done
		return path, fmt.Errorf("执行超时(%v), 已强制终止", timeout)
	case <-ctx.Done():
		killGroup(cmd)
		<-done
		return path, ctx.Err()
	}
}

// Start 启动命令后立即返回,不等待它结束(start 脚本可能常驻,也可能把引擎放到后台后退出)。
// 命令结束后调用 onExit(可为 nil),参数是输出文件路径和退出错误。
// 返回输出文件路径,引擎的控制台输出会持续写入该文件。
func (r *Runner) Start(label, command string, onExit func(path string, err error)) (string, error) {
	f, path, err := r.newOutput(label, command)
	if err != nil {
		return "", err
	}
	cmd := r.command(command, f)
	err = cmd.Start()
	f.Close() // 子进程已持有自己的文件描述符
	if err != nil {
		return path, fmt.Errorf("启动 shell 失败: %w", err)
	}
	go func() {
		err := cmd.Wait()
		if onExit != nil {
			onExit(path, err)
		}
	}()
	return path, nil
}

// Tail 返回文件最后 n 行;文件不存在或为空时返回空串。
func Tail(path string, n int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const window = 16 << 10
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	off := info.Size() - window
	if off < 0 {
		off = 0
	}
	buf := make([]byte, info.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && err != io.EOF {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(buf), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
