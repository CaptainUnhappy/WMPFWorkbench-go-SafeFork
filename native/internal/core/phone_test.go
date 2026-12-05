package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func useIsolatedTemp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
	t.Setenv("TMPDIR", dir)
	return dir
}

func TestValidatePhoneArgs(t *testing.T) {
	bare, err := validatePhoneArgs(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if !bare.HasAction || bare.Action != "allow" || bare.HasAuto || bare.TimeoutMS != 5000 {
		t.Fatalf("unexpected bare args: %#v", bare)
	}

	autoOnly, err := validatePhoneArgs(map[string]any{"auto": false})
	if err != nil {
		t.Fatal(err)
	}
	if autoOnly.HasAction || !autoOnly.HasAuto || autoOnly.Auto {
		t.Fatalf("unexpected auto-only args: %#v", autoOnly)
	}

	if _, err := validatePhoneArgs(map[string]any{"action": "maybe"}); err == nil {
		t.Fatal("invalid action accepted")
	}
	if _, err := validatePhoneArgs(map[string]any{"auto": "yes"}); err == nil {
		t.Fatal("non-boolean auto accepted")
	}
	if _, err := validatePhoneArgs(map[string]any{"timeout_ms": 500}); err == nil {
		t.Fatal("out-of-range timeout accepted")
	}
}

func TestMatchPhoneResultRequiresExactToken(t *testing.T) {
	dir := useIsolatedTemp(t)
	sid := "0123456789abcdef"
	stale := phoneToken("allow")
	want := phoneToken("deny")
	if stale == want {
		want = "deny@" + strings.SplitN(stale, "@", 2)[1] + "1"
	}

	unsuffixed := filepath.Join(dir, "wmpf-phone-result.txt")
	scoped := filepath.Join(dir, "wmpf-phone-result-"+sid+".txt")

	if err := os.WriteFile(unsuffixed, []byte(stale+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if matchPhoneResult(sid, want) {
		t.Fatal("matched stale token from earlier call")
	}

	if err := os.WriteFile(scoped, []byte(want+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if !matchPhoneResult(sid, want) {
		t.Fatal("failed to match exact token in session-scoped result file")
	}
}

func TestConfirmPhoneDialogIgnoresStaleReceiptAndLeavesAutoUntouched(t *testing.T) {
	dir := useIsolatedTemp(t)
	sid := "abcdef0123456789"
	if err := setPhoneAutoFlag(false); err != nil {
		t.Fatal(err)
	}

	svc := &Service{}
	args, err := validatePhoneArgs(map[string]any{
		"action":     "deny",
		"session_id": sid,
		"timeout_ms": 2000,
	})
	if err != nil {
		t.Fatal(err)
	}

	actionPath := filepath.Join(dir, "wmpf-phone-action-"+sid+".txt")
	resultPath := filepath.Join(dir, "wmpf-phone-result-"+sid+".txt")
	done := make(chan struct{})
	go func() {
		defer close(done)
		deadline := time.Now().Add(1500 * time.Millisecond)
		for time.Now().Before(deadline) {
			raw, err := os.ReadFile(actionPath)
			if err == nil {
				token := strings.TrimSpace(string(raw))
				if token != "" {
					// Simulate a late receipt from a prior call first, then the matching one.
					_ = os.WriteFile(resultPath, []byte(phoneToken("allow")+"\n"), 0600)
					time.Sleep(180 * time.Millisecond)
					_ = os.WriteFile(resultPath, []byte(token+"\n"), 0600)
					return
				}
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()

	got, err := svc.confirmPhoneDialog(context.Background(), args)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	res := got.(map[string]any)
	if res["confirmed"] != true || res["result"] != "deny" {
		t.Fatalf("unexpected confirm result: %#v", res)
	}
	if res["auto"] != false || res["auto_changed"] != false {
		t.Fatalf("auto switch unexpectedly mutated: %#v", res)
	}
}
