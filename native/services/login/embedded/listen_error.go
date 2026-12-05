package embedded

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"
)

// wsaeaddruse is WSAEADDRINUSE, reported by Windows when the port is taken.
const wsaeaddruse = 10048

// describeListenError explains a busy port instead of surfacing the raw
// "bind: Only one usage of each socket address" text, which reads like an
// unspecified startup failure in the desktop log.
func describeListenError(addr string, err error) error {
	if err == nil {
		return nil
	}
	if !isAddrInUse(err) {
		return err
	}
	detail := fmt.Sprintf("端口 %s 已被占用，登录服务无法启动：请关闭占用该端口的程序，或修改登录端口配置后重试", addr)
	if conn, dialErr := net.DialTimeout("tcp", addr, 300*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		detail += "（该端口当前有程序在监听）"
	}
	return fmt.Errorf("%s。原始错误：%v", detail, err)
}

func isAddrInUse(err error) bool {
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && int(errno) == wsaeaddruse {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{
		"only one usage of each socket address",
		"address already in use",
		"address in use",
		"10048",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}
