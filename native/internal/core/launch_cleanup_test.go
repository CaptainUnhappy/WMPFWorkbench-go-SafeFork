package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"wmpfworkbench/internal/hostruntime"
	"wmpfworkbench/internal/launch"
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

type fakeWaitRuntime struct {
	launchCount   int
	closed        []string
	closeCtxAlive []bool
	waitFn        func(attempt int, ctx context.Context, sid string) (any, error)
	rows          []map[string]any
}

func (r *fakeWaitRuntime) Launch(_ context.Context, appid, _ string, _ int, _ *bool) (any, error) {
	r.launchCount++
	sid := fmt.Sprintf("sess-attempt-%d", r.launchCount)
	row := map[string]any{
		"session_id":    sid,
		"appid":         appid,
		"active_appid":  appid,
		"state":         "running",
		"cdp_websocket": "",
	}
	r.rows = append(r.rows, row)
	return row, nil
}

func (r *fakeWaitRuntime) WaitReady(ctx context.Context, sid string) (any, error) {
	return r.waitFn(r.launchCount, ctx, sid)
}

func (r *fakeWaitRuntime) CloseSession(ctx context.Context, sid string) (any, error) {
	r.closed = append(r.closed, sid)
	r.closeCtxAlive = append(r.closeCtxAlive, ctx.Err() == nil)
	for _, row := range r.rows {
		if row["session_id"] == sid {
			row["state"] = "closed"
		}
	}
	return map[string]any{"ok": true, "session_id": sid, "state": "closed"}, nil
}

func (r *fakeWaitRuntime) Sessions() []map[string]any { return r.rows }
func (r *fakeWaitRuntime) Close()                     {}

func TestTwoHopTimeoutCleansUpSessionWithFreshContext(t *testing.T) {
	rt := &fakeWaitRuntime{
		waitFn: func(_ int, ctx context.Context, _ string) (any, error) {
			<-ctx.Done()
			return nil, &hostruntime.ReadyFailure{Reason: "watchdog", Detail: ctx.Err().Error()}
		},
	}
	s := &Service{
		Runtime:     rt,
		BridgeAppID: "wx1644df8e4fe6f725",
		Listing: func(context.Context, string) (launch.Listing, error) {
			return launch.Listing{State: "unlisted"}, nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err := s.Call(ctx, "launch", map[string]any{
		"appid":              "wxde8ac0a21135c07d",
		"wait_ready":         true,
		"restart_on_failure": false,
	})
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if len(rt.closed) != 1 || rt.closed[0] != "sess-attempt-1" {
		t.Fatalf("failed two-hop session was not closed: closed=%v", rt.closed)
	}
	if !rt.closeCtxAlive[0] {
		t.Fatal("CloseSession received an already-expired context")
	}
	s.mu.Lock()
	_, stillTracked := s.twoHop["sess-attempt-1"]
	s.mu.Unlock()
	if stillTracked {
		t.Fatal("twoHop entry leaked after failed launch")
	}
	jumpFlag := filepath.Join(os.TempDir(), "wmpf-jump-target-sess-attempt-1.txt")
	if _, statErr := os.Stat(jumpFlag); !os.IsNotExist(statErr) {
		t.Fatalf("session jump flag leaked: %s", jumpFlag)
	}
}

func TestTwoHopTimeoutRestartsAndCleansUpBothWhenRetryAlsoFails(t *testing.T) {
	rt := &fakeWaitRuntime{
		waitFn: func(_ int, _ context.Context, _ string) (any, error) {
			return nil, &hostruntime.ReadyFailure{Reason: "watchdog", Detail: "setup never arrived"}
		},
	}
	s := &Service{
		Runtime:     rt,
		BridgeAppID: "wx1644df8e4fe6f725",
		Listing: func(context.Context, string) (launch.Listing, error) {
			return launch.Listing{State: "unlisted"}, nil
		},
	}

	out, err := s.Call(context.Background(), "launch", map[string]any{
		"appid":              "wxde8ac0a21135c07d",
		"wait_ready":         true,
		"restart_on_failure": true,
	})
	if err == nil {
		t.Fatal("expected error after both attempts timed out")
	}
	if rt.launchCount != 2 {
		t.Fatalf("expected 2 launch attempts (restart on watchdog), got %d", rt.launchCount)
	}
	if len(rt.closed) != 2 || rt.closed[0] != "sess-attempt-1" || rt.closed[1] != "sess-attempt-2" {
		t.Fatalf("expected both failed attempts to be closed, got %v", rt.closed)
	}
	if row, ok := out.(map[string]any); !ok || row["failure_reason"] != "watchdog" {
		t.Fatalf("expected failure_reason=watchdog, got %#v", out)
	}
}

func TestTwoHopJumpFailureCleansUpHiddenBridgeSession(t *testing.T) {
	var rt *fakeWaitRuntime
	rt = &fakeWaitRuntime{
		waitFn: func(_ int, _ context.Context, sid string) (any, error) {
			// Bridge reports ready with an unreachable websocket so connect() fails.
			for _, row := range rt.rows {
				if row["session_id"] == sid {
					row["state"] = "debug_ready"
					row["setup_seen"] = true
					row["cdp_websocket"] = "ws://127.0.0.1:1"
				}
			}
			return rt.rows[0], nil
		},
	}
	s := &Service{
		Runtime:     rt,
		BridgeAppID: "wx1644df8e4fe6f725",
		Listing: func(context.Context, string) (launch.Listing, error) {
			return launch.Listing{State: "unlisted"}, nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := s.Call(ctx, "launch", map[string]any{
		"appid":      "wxde8ac0a21135c07d",
		"wait_ready": true,
	})
	if err == nil {
		t.Fatal("expected connect/jump error")
	}
	if len(rt.closed) != 1 || rt.closed[0] != "sess-attempt-1" {
		t.Fatalf("hidden bridge session was not cleaned up after jump failure: closed=%v", rt.closed)
	}
}

func TestSingleHopFailureCleansUpAndRestartSucceeds(t *testing.T) {
	// Case 1: non-recoverable login_required closes the session and does not retry.
	rt1 := &fakeWaitRuntime{
		waitFn: func(_ int, _ context.Context, _ string) (any, error) {
			return nil, &hostruntime.ReadyFailure{Reason: "login_required", Detail: "-10"}
		},
	}
	s1 := &Service{
		Runtime: rt1,
		Listing: func(context.Context, string) (launch.Listing, error) {
			return launch.Listing{State: "listed", Listed: true}, nil
		},
	}
	if _, err := s1.Call(context.Background(), "launch", map[string]any{
		"appid":              "wx1644df8e4fe6f725",
		"wait_ready":         true,
		"restart_on_failure": true,
	}); err == nil {
		t.Fatal("expected login_required error")
	}
	if rt1.launchCount != 1 || len(rt1.closed) != 1 || rt1.closed[0] != "sess-attempt-1" {
		t.Fatalf("expected 1 launch and 1 close on non-recoverable error, got launches=%d closed=%v", rt1.launchCount, rt1.closed)
	}

	// Case 2: recoverable watchdog closes attempt 1 and succeeds on attempt 2.
	rt2 := &fakeWaitRuntime{
		waitFn: func(attempt int, _ context.Context, sid string) (any, error) {
			if attempt == 1 {
				return nil, &hostruntime.ReadyFailure{Reason: "watchdog", Detail: "timeout"}
			}
			return map[string]any{"session_id": sid, "state": "debug_ready"}, nil
		},
	}
	s2 := &Service{
		Runtime: rt2,
		Listing: func(context.Context, string) (launch.Listing, error) {
			return launch.Listing{State: "listed", Listed: true}, nil
		},
	}
	out, err := s2.Call(context.Background(), "launch", map[string]any{
		"appid":              "wx1644df8e4fe6f725",
		"wait_ready":         true,
		"restart_on_failure": true,
	})
	if err != nil {
		t.Fatalf("expected retry to succeed, got %v", err)
	}
	if rt2.launchCount != 2 || len(rt2.closed) != 1 || rt2.closed[0] != "sess-attempt-1" {
		t.Fatalf("expected attempt 1 closed and attempt 2 active, got launches=%d closed=%v", rt2.launchCount, rt2.closed)
	}
	row := out.(map[string]any)
	if row["restarted"] != true || row["restart_reason"] != "watchdog" {
		t.Fatalf("unexpected retry metadata: %#v", row)
	}
}
