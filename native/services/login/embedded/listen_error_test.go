package embedded

import (
	"net"
	"strings"
	"testing"
)

func TestDescribeListenErrorReportsBusyPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	addr := listener.Addr().String()
	_, secondErr := net.Listen("tcp", addr)
	if secondErr == nil {
		t.Fatal("second listen unexpectedly succeeded")
	}
	msg := describeListenError(addr, secondErr).Error()
	if !strings.Contains(msg, "已被占用") || !strings.Contains(msg, addr) {
		t.Fatalf("message must name the busy port: %s", msg)
	}
}
