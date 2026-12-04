// Package portcheck 判断本机某个 TCP 端口是否处于 LISTEN 状态。
//
// Linux 实现读取 /proc/net/tcp 与 /proc/net/tcp6,不发起连接,因此与服务绑定的地址无关。
// 其他平台返回 false 和 Check() 错误,仅用于开发环境编译和不依赖端口检测的单元测试。
package portcheck
