//go:build !linux

package portcheck

import "os"

// IsListening 在非 Linux 平台始终返回 false。
// 看门狗的生产环境仅支持 Linux,其他平台的编译仅用于开发测试。
func IsListening(port int) bool {
	return false
}

// Check 在非 Linux 平台返回错误。
func Check() error {
	return os.ErrNotExist
}
