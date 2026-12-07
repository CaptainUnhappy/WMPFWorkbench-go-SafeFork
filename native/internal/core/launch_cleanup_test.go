package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"wmpfworkbench/internal/hostruntime"
)

func TestWaitBridgeReadyFailsFastOnTerminalState(t *testing.T) {
	s := &Service{
		Runtime: &sessionRuntime{
			rows: []map[string]any{
				{
					"session_id":    "s-err",
					"state":         "error",
					"ready_failure": "login_required",
					"error":         "账号登录失败（error_code=-10）",
				},
			},
		},
	}
	start := time.Now()
	_, err := s.waitBridgeReady(context.Background(), "s-err")
	if time.Since(start) > 2*time.Second {
		t.Fatalf("waitBridgeReady did not fail fast: elapsed=%v", time.Since(start))
	}
	var failure *hostruntime.ReadyFailure
	if !errors.As(err, &failure) || failure.Reason != "login_required" {
		t.Fatalf("expected login_required ReadyFailure, got %v", err)
	}
}

func TestWaitBridgeReadyReturnsWatchdogFailureOnTimeout(t *testing.T) {
	s := &Service{
		Runtime: &sessionRuntime{
			rows: []map[string]any{
				{
					"session_id":    "s-stuck",
					"state":         "running",
					"setup_seen":    false,
					"cdp_websocket": "ws://127.0.0.1:62000",
				},
			},
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err := s.waitBridgeReady(ctx, "s-stuck")
	var failure *hostruntime.ReadyFailure
	if !errors.As(err, &failure) || failure.Reason != "watchdog" {
		t.Fatalf("expected watchdog ReadyFailure on timeout, got %v", err)
	}
	if !recoverableReadyFailure(failure.Reason) {
		t.Fatalf("watchdog must be recoverable")
	}
}

func TestWaitBridgeReadyAcceptsCDPOkFallback(t *testing.T) {
	s := &Service{
		Runtime: &sessionRuntime{
			rows: []map[string]any{
				{
					"session_id":    "s-cdp",
					"state":         "debug_ready",
					"setup_seen":    false,
					"cdp_ok":        true,
					"cdp_websocket": "ws://127.0.0.1:62000",
				},
			},
		},
	}
	row, err := s.waitBridgeReady(context.Background(), "s-cdp")
	if err != nil {
		t.Fatalf("expected cdp_ok fallback to succeed, got %v", err)
	}
	if row.(map[string]any)["session_id"] != "s-cdp" {
		t.Fatalf("unexpected row: %#v", row)
	}
}

func TestWaitTargetActiveFailsFastOnTerminalState(t *testing.T) {
	s := &Service{
		Runtime: &sessionRuntime{
			rows: []map[string]any{
				{
					"session_id":   "s-dead",
					"state":        "closed",
					"active_appid": "wx1644df8e4fe6f725",
					"error":        "host exited",
				},
			},
		},
	}
	start := time.Now()
	err := s.waitTargetActive(context.Background(), "s-dead", "wxde8ac0a21135c07d")
	if time.Since(start) > 2*time.Second {
		t.Fatalf("waitTargetActive did not fail fast: elapsed=%v", time.Since(start))
	}
	if err == nil || !strings.Contains(err.Error(), "state=closed") {
		t.Fatalf("expected terminal state error, got %v", err)
	}
}

func TestWaitBudgetReservesTimeForRestartAttempt(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	wctx, wcancel := waitBudget(parent, false, true)
	defer wcancel()
	deadline, ok := wctx.Deadline()
	if !ok {
		t.Fatal("expected bounded deadline when allowRestart is true")
	}
	rem := time.Until(deadline)
	if rem > 61*time.Second || rem < 55*time.Second {
		t.Fatalf("expected ~60s budget for first attempt out of 120s, got %v", rem)
	}
}
