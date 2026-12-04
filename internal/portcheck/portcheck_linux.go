//go:build linux

// Package portcheck 判断本机某个 TCP 端口是否处于 LISTEN 状态。
//
// 实现方式是读取内核的 /proc/net/tcp 与 /proc/net/tcp6,不发起任何连接,
// 因此与服务绑定的地址无关: 绑定 0.0.0.0、127.0.0.1 或某个具体内网 IP 的端口都能识别,
// 效果等同于 `netstat -lnt | grep :端口`,也不依赖 ss/netstat/nc 等外部命令。仅支持 Linux。
package portcheck

import (
	"bufio"
	"io"
	"os"
	"strconv"
	"strings"
)

// stateListen 是 /proc/net/tcp 中 LISTEN 状态的十六进制编码。
const stateListen = "0A"

var procFiles = []string{"/proc/net/tcp", "/proc/net/tcp6"}

// IsListening 报告本机是否有进程在监听该端口(IPv4 或 IPv6)。
func IsListening(port int) bool {
	for _, p := range procFiles {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		ok := parseListening(f, port)
		f.Close()
		if ok {
			return true
		}
	}
	return false
}

// parseListening 解析 /proc/net/tcp 格式的内容。每行形如:
//
//	sl  local_address rem_address   st ...
//	 0: 00000000:2260 00000000:0000 0A ...
//
// local_address 的端口是十六进制,st 为 0A 表示 LISTEN。
func parseListening(r io.Reader, port int) bool {
	sc := bufio.NewScanner(r)
	sc.Scan() // 跳过标题行
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 || fields[3] != stateListen {
			continue
		}
		local := fields[1]
		i := strings.LastIndexByte(local, ':')
		if i < 0 {
			continue
		}
		p, err := strconv.ParseUint(local[i+1:], 16, 16)
		if err == nil && int(p) == port {
			return true
		}
	}
	return false
}

// Check 在启动时验证端口检测能力是否可用(仅检查能否读取 procfs)。
func Check() error {
	for _, p := range procFiles {
		if f, err := os.Open(p); err == nil {
			f.Close()
			return nil
		}
	}
	return os.ErrNotExist
}
