// Package portconflict turns a raw listen error into a message a human can act
// on. Windows reports a busy port as
// "bind: Only one usage of each socket address is normally permitted",
// which reads like a generic startup failure in the GUI log.
package portconflict

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"
)

// wsaeaddruse is WSAEADDRINUSE. Kept as a literal because syscall only exposes
// the Unix spelling on some builds.
const wsaeaddruse = 10048

// IsInUse reports whether err means "something else already listens here".
func IsInUse(err error) bool {
	if err == nil {
		return false
	}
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
		"wsaeaddruse",
		"errno 10048",
	} {
		if strings.Contains(msg, strings.ToLower(marker)) {
			return true
		}
	}
	return false
}

// Describe returns err unchanged unless it is a port conflict, in which case it
// returns an actionable explanation that names the address and says what to do.
func Describe(addr string, err error) error {
	if err == nil {
		return nil
	}
	if !IsInUse(err) {
		return err
	}
	detail := fmt.Sprintf("端口 %s 已被占用，服务无法启动：请关闭占用该端口的程序，或修改端口配置后重试", addr)
	if listening(addr) {
		detail += "（该端口当前有程序在监听）"
	}
	return fmt.Errorf("%s。原始错误：%w", detail, err)
}

// listening probes the address so the message can distinguish "another process
// holds it" from a transient bind failure. Best effort only.
func listening(addr string) bool {
	if host, port, err := net.SplitHostPort(addr); err == nil {
		switch host {
		case "", "0.0.0.0":
			addr = net.JoinHostPort("127.0.0.1", port)
		case "::":
			addr = net.JoinHostPort("::1", port)
		}
	}
	conn, dialErr := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if dialErr != nil {
		return false
	}
	_ = conn.Close()
	return true
}
