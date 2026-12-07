package dynamic

import (
	"context"
	"strings"
	"testing"
)

func TestPlatformSpoofInstallAddsAndEvaluatesScript(t *testing.T) {
	cdp := &fakeCDP{}
	m := New(t.TempDir(), func() CDP { return cdp })
	if _, err := m.PlatformSpoofInstall(context.Background(), "android"); err != nil {
		t.Fatal(err)
	}
	if len(cdp.methods) != 2 || cdp.methods[0] != "Page.addScriptToEvaluateOnNewDocument" || cdp.methods[1] != "Runtime.evaluate" {
		t.Fatalf("unexpected CDP methods: %v", cdp.methods)
	}
	for _, want := range []string{"getSystemInfoSync", "getDeviceInfo", "getSystemInfoAsync", "__wmpfPlatformSpoof"} {
		if !strings.Contains(platformSpoofSource, want) {
			t.Fatalf("platformSpoofSource missing %q", want)
		}
	}
	for _, forbid := range []string{"__wxConfig", "getPlatform"} {
		if strings.Contains(platformSpoofSource, forbid) {
			t.Fatalf("platformSpoofSource must not touch %q", forbid)
		}
	}
}
