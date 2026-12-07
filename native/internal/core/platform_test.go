package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"wmpfworkbench/internal/config"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TEMP", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TMPDIR", dir)
	return &Service{Config: config.New(filepath.Join(dir, "config.json"))}
}

// The product default is "android": a fresh install has no android_mode key and
// the GUI checkbox ships checked, so a launch without any prior setting must
// still report a mobile platform.
func TestAndroidModeDefaultsOn(t *testing.T) {
	s := newTestService(t)
	if !s.androidModeEnabled() {
		t.Fatal("android mode must default to on when the key is absent")
	}
	s.syncAndroidMode(context.Background())
	if got := platformRawFlag(); got != "android" {
		t.Fatalf("flag after default sync=%q want android", got)
	}
	if platformTargetFromFlag() != "android" {
		t.Fatal("spoof target should be android by default")
	}
}

func TestAndroidModeOffFromConfig(t *testing.T) {
	s := newTestService(t)
	if _, err := s.Config.Update(context.Background(), map[string]any{"android_mode": false}); err != nil {
		t.Fatal(err)
	}
	if s.androidModeEnabled() {
		t.Fatal("android mode should follow the config value")
	}
	s.syncAndroidMode(context.Background())
	if got := platformRawFlag(); got != "0" {
		t.Fatalf("flag after disabling=%q want 0", got)
	}
	if platformTargetFromFlag() != "" {
		t.Fatal("spoof target should be empty when disabled")
	}
}

// platform.spoof must keep the durable switch in step with the runtime flag so
// the GUI checkbox and later MCP launches agree.
func TestPlatformSpoofUpdatesConfig(t *testing.T) {
	s := newTestService(t)
	if _, err := s.platformSpoof(context.Background(), platformArgs{Value: "off", HasValue: true}); err != nil {
		t.Fatal(err)
	}
	if s.androidModeEnabled() {
		t.Fatal("config should be false after value=off")
	}
	if _, err := s.platformSpoof(context.Background(), platformArgs{Value: "android", HasValue: true}); err != nil {
		t.Fatal(err)
	}
	if !s.androidModeEnabled() {
		t.Fatal("config should be true after value=android")
	}
}

func TestPlatformEffectiveMapping(t *testing.T) {
	cases := map[string]string{
		"":         "windows",
		"0":        "windows",
		"off":      "windows",
		"windows":  "windows",
		"android":  "android",
		" ANDROID": "android",
	}
	for raw, want := range cases {
		if got := platformEffective(raw); got != want {
			t.Fatalf("platformEffective(%q)=%q want %q", raw, got, want)
		}
	}
}

func TestValidatePlatformArgs(t *testing.T) {
	args, err := validatePlatformArgs(map[string]any{})
	if err != nil || args.HasValue {
		t.Fatalf("bare call must be read-only: %#v err=%v", args, err)
	}
	for _, value := range []string{"android", "off", "0", "windows", "OFF"} {
		if _, err := validatePlatformArgs(map[string]any{"value": value}); err != nil {
			t.Fatalf("value %q rejected: %v", value, err)
		}
	}
	for _, bad := range []any{"ios", "", 1, nil} {
		if _, err := validatePlatformArgs(map[string]any{"value": bad}); err == nil {
			if s, _ := bad.(string); s == "" {
				continue // empty string is the documented read-only spelling
			}
			t.Fatalf("value %#v accepted", bad)
		}
	}
}

func TestPlatformSpoofWritesAndClearsFlag(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TEMP", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TMPDIR", dir)
	s := &Service{}

	read, err := s.platformSpoof(context.Background(), platformArgs{})
	if err != nil {
		t.Fatal(err)
	}
	state := read.(map[string]any)
	if state["enabled"] != false || state["platform"] != "windows" || state["changed"] != false {
		t.Fatalf("unexpected initial state: %#v", state)
	}

	on, err := s.platformSpoof(context.Background(), platformArgs{Value: "android", HasValue: true})
	if err != nil {
		t.Fatal(err)
	}
	if on.(map[string]any)["platform"] != "android" || on.(map[string]any)["changed"] != true {
		t.Fatalf("android not applied: %#v", on)
	}
	raw, err := os.ReadFile(platformFlagPath())
	if err != nil || string(raw) != "android" {
		t.Fatalf("flag=%q err=%v", raw, err)
	}

	off, err := s.platformSpoof(context.Background(), platformArgs{Value: "off", HasValue: true})
	if err != nil {
		t.Fatal(err)
	}
	if off.(map[string]any)["platform"] != "windows" {
		t.Fatalf("off did not restore windows: %#v", off)
	}
	raw, err = os.ReadFile(platformFlagPath())
	if err != nil || string(raw) != "0" {
		t.Fatalf("flag after off=%q err=%v", raw, err)
	}
}
