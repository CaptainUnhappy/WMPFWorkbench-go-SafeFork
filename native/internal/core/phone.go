package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// confirm_phone_dialog talks to the native phone-auth hook embedded in the
// observer (tools/native_phone_hook.js). The hook runs inside the WeChat AppEx
// browser shell, where the wx.getPhoneNumber authorization dialog is drawn with
// Chromium Views and is therefore invisible to CDP. All coordination between
// this process and the hook happens through small token files in TempDir, the
// same idiom jump.go uses for the native AppID hook.
//
// Two files carry the conversation:
//   - wmpf-phone-auto.flag        persistent auto-allow switch (missing = ON)
//   - wmpf-phone-action[-sid].txt manual allow/deny request  ("<kind>@<epochMs>")
//   - wmpf-phone-result[-sid].txt manual action the hook took ("<kind>@<epochMs>")
const phoneAutoFlagName = "wmpf-phone-auto.flag"

// phoneActionResultTTL bounds how long a queued manual action stays valid. It is
// embedded in the token so a stale request can never fire on a later dialog.
const phoneActionResultTTL = 60 * time.Second

func phoneAutoFlagPath() string { return filepath.Join(os.TempDir(), phoneAutoFlagName) }

// phoneControlPaths lists the action/result files for a call. The unsuffixed
// file is always written so the hook resolves it even when the caller omitted
// session_id; the suffixed file is added when a session id is known, matching
// the sid-first lookup order the hook uses.
func phoneControlPaths(prefix, sid string) []string {
	dir := os.TempDir()
	paths := []string{filepath.Join(dir, prefix+".txt")}
	if validSessionID(sid) {
		paths = append(paths, filepath.Join(dir, prefix+"-"+sid+".txt"))
	}
	return paths
}

func phoneActionPaths(sid string) []string { return phoneControlPaths("wmpf-phone-action", sid) }

// phoneAutoEnabled reports the persistent auto-allow switch. An absent flag
// means "installed default", which is ON: the phone dialog is answered before
// it renders unless a caller explicitly turned it off with auto=false.
func phoneAutoEnabled() bool {
	raw, err := os.ReadFile(phoneAutoFlagPath())
	if err != nil {
		return true
	}
	return strings.TrimSpace(string(raw)) != "0"
}

func setPhoneAutoFlag(enabled bool) error {
	value := "0"
	if enabled {
		value = "1"
	}
	return os.WriteFile(phoneAutoFlagPath(), []byte(value), 0600)
}

func clearPhoneDialogForSession(sid string) {
	if !validSessionID(sid) {
		return
	}
	dir := os.TempDir()
	_ = os.Remove(filepath.Join(dir, "wmpf-phone-action-"+sid+".txt"))
	_ = os.Remove(filepath.Join(dir, "wmpf-phone-result-"+sid+".txt"))
}

type phoneArgs struct {
	Action    string
	Auto      bool
	HasAction bool
	HasAuto   bool
	SessionID string
	TimeoutMS int
}

func validatePhoneArgs(args map[string]any) (phoneArgs, error) {
	out := phoneArgs{}
	if raw, ok := args["action"]; ok {
		s, ok := raw.(string)
		if !ok {
			return out, errors.New("action must be a string")
		}
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "allow" && s != "deny" {
			return out, errors.New("action must be \"allow\" or \"deny\"")
		}
		out.Action = s
		out.HasAction = true
	}
	if raw, ok := args["auto"]; ok {
		b, ok := raw.(bool)
		if !ok {
			return out, errors.New("auto must be a boolean")
		}
		out.Auto = b
		out.HasAuto = true
	}
	// A bare call is the common case: confirm whatever dialog is on screen. The
	// switch is deliberately left untouched, so "不带开关参数=单纯手动能力".
	if !out.HasAction && !out.HasAuto {
		out.Action = "allow"
		out.HasAction = true
	}
	out.SessionID = strings.TrimSpace(str(args, "session_id"))
	out.TimeoutMS = 5000
	if raw, ok := args["timeout_ms"]; ok {
		switch v := raw.(type) {
		case float64:
			out.TimeoutMS = int(v)
		case int:
			out.TimeoutMS = v
		case int64:
			out.TimeoutMS = int(v)
		default:
			return out, errors.New("timeout_ms must be an integer")
		}
	}
	if out.TimeoutMS < 1000 || out.TimeoutMS > 60000 {
		return out, errors.New("timeout_ms must be between 1000 and 60000")
	}
	return out, nil
}

func phoneToken(kind string) string {
	return fmt.Sprintf("%s@%d", kind, time.Now().UnixMilli())
}

// readPhoneResultFile returns the first fresh token written by the hook. The
// token carries a timestamp, so a leftover value from an earlier call can be
// ignored once it ages past the TTL.
func readPhoneResultFile(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
	if line == "" {
		return ""
	}
	parts := strings.SplitN(line, "@", 2)
	if len(parts) != 2 {
		return ""
	}
	ts, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return ""
	}
	if time.Since(time.UnixMilli(ts)) > phoneActionResultTTL {
		return ""
	}
	return line
}

// matchPhoneResult checks every candidate result path for the exact token of
// the in-flight call so a late receipt from an earlier timed-out call cannot
// confirm a newer request.
func matchPhoneResult(sid, expected string) bool {
	if expected == "" {
		return false
	}
	for _, path := range phoneControlPaths("wmpf-phone-result", sid) {
		if readPhoneResultFile(path) == expected {
			return true
		}
	}
	return false
}
