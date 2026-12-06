package dynamic

import (
	"context"
	"strings"
	"testing"
)

func TestWxapiSourceDoesNotOverwriteSingleSlotBridgeListeners(t *testing.T) {
	for _, forbidden := range []string{
		"bridge.on(",
		"bridge.subscribe(",
	} {
		if strings.Contains(wxAPISource, forbidden) {
			t.Fatalf("wxAPISource must not call %s: PC adapter WeixinJSBridge.on/subscribe overwrite single-slot handlers", forbidden)
		}
	}
	for _, required := range []string{
		"bridge.subscribeHandler",
		"seenBridges",
		"onRequestTaskStateChange",
		"enrichRequestResult",
	} {
		if !strings.Contains(wxAPISource, required) {
			t.Fatalf("wxAPISource missing %q", required)
		}
	}
}

func TestWxapiCaptureInstallsAndConfiguresCategories(t *testing.T) {
	cdp := &fakeCDP{}
	m := New(t.TempDir(), func() CDP { return cdp })
	if _, err := m.WxapiCapture(context.Background(), map[string]any{"request": true, "bridge": true}); err != nil {
		t.Fatal(err)
	}
	if len(cdp.methods) != 3 || cdp.methods[0] != "Page.addScriptToEvaluateOnNewDocument" || cdp.methods[1] != "Runtime.evaluate" || cdp.methods[2] != "Runtime.evaluate" {
		t.Fatalf("unexpected CDP call sequence: %v", cdp.methods)
	}
}
