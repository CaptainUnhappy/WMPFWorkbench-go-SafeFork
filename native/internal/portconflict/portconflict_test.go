package portconflict

import (
	"errors"
	"net"
	"strings"
	"testing"
)

func TestDescribeReportsBusyPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	addr := listener.Addr().String()
	if _, secondErr := net.Listen("tcp", addr); secondErr == nil {
		t.Fatal("second listen unexpectedly succeeded")
	} else if !IsInUse(secondErr) {
		t.Fatalf("IsInUse=false for %v", secondErr)
	} else {
		msg := Describe(addr, secondErr).Error()
		if !strings.Contains(msg, "已被占用") {
			t.Fatalf("message must say the port is taken: %s", msg)
		}
		if !strings.Contains(msg, addr) {
			t.Fatalf("message must name the address: %s", msg)
		}
		if !strings.Contains(msg, "原始错误") {
			t.Fatalf("message must keep the raw error: %s", msg)
		}
	}
}

func TestDescribeLeavesOtherErrorsAlone(t *testing.T) {
	original := errors.New("boom")
	if got := Describe("127.0.0.1:1", original); got != original {
		t.Fatalf("unexpected rewrite: %v", got)
	}
	if IsInUse(original) {
		t.Fatal("unrelated error treated as a port conflict")
	}
}
