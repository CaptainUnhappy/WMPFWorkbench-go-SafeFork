package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// platform.spoof talks to tools/native_platform_hook.js, which runs inside the
// WeChatAppEx browser shell. The hook attaches instruction-level probes at the
// three WMPF system-info builders (flue+0x264BF9D / 0x264DE24 / 0x2733492) so
// miniapp-facing wx.getSystemInfo/getSystemInfoSync/getSystemInfoAsync/
// getDeviceInfo report a mobile platform while the shared "windows" literal
// (flue+0xB1F15A6) and __wxConfig.platform stay "windows" for the base library.
//
// Like the phone switch, coordination is a flag file in TempDir; the hook polls
// it and applies or reverts the patch live, so no relaunch is needed.
const platformFlagName = "wmpf-mobile-platform.flag"

// platformOffValues are accepted "restore windows" spellings. "windows" is
// included so a caller can name the thing it wants instead of a negation.
var platformOffValues = map[string]bool{"off": true, "0": true, "windows": true}

func platformFlagPath() string { return filepath.Join(os.TempDir(), platformFlagName) }

// platformRawFlag returns the flag contents, or "" when the file is absent.
func platformRawFlag() string {
	raw, err := os.ReadFile(platformFlagPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// platformEffective maps the flag to what the runtime will report. The hook uses
// the same mapping, so this is a description of the applied state, not a guess:
// absent/off -> windows, android -> android.
func platformEffective(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "android":
		return "android"
	default:
		return "windows"
	}
}

type platformArgs struct {
	Value    string
	HasValue bool
}

func validatePlatformArgs(args map[string]any) (platformArgs, error) {
	out := platformArgs{}
	raw, ok := args["value"]
	if !ok {
		return out, nil
	}
	s, ok := raw.(string)
	if !ok {
		return out, errors.New("value must be a string")
	}
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return out, nil
	}
	if s != "android" && !platformOffValues[s] {
		return out, errors.New(`value must be "android" or "off"`)
	}
	out.Value = s
	out.HasValue = true
	return out, nil
}

// platformTargetFromFlag returns the spoof target ("android") when enabled or
// "" when the switch is off.
func platformTargetFromFlag() string {
	if p := platformEffective(platformRawFlag()); p != "windows" {
		return p
	}
	return ""
}

// platformSpoof implements the platform.spoof MCP tool. A bare call only reads
// the switch, so reporting state never changes it.
func (s *Service) platformSpoof(ctx context.Context, args platformArgs) (any, error) {
	raw := platformRawFlag()
	result := map[string]any{
		"ok":        true,
		"enabled":   strings.EqualFold(raw, "android"),
		"platform":  platformEffective(raw),
		"flag":      raw,
		"flag_path": platformFlagPath(),
		"changed":   false,
	}
	if !args.HasValue {
		return result, nil
	}
	value := args.Value
	if platformOffValues[value] {
		value = "0"
	}
	if err := os.WriteFile(platformFlagPath(), []byte(value), 0600); err != nil {
		result["ok"] = false
		result["error"] = "写入平台开关失败: " + err.Error()
		return result, nil
	}
	result["changed"] = true
	result["enabled"] = value == "android"
	result["platform"] = platformEffective(value)
	result["flag"] = value
	if s != nil && s.Dynamic != nil {
		_, _ = s.Dynamic.PlatformSpoofInstall(ctx, platformTargetFromFlag())
	}
	return result, nil
}
