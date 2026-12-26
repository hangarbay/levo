package windows

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/driver"
)

type call struct {
	name string
	args []string
}

type fake struct {
	calls []call
	fn    func(name, script string, args []string) ([]byte, error)
}

func decodePS(encoded string) string {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw)%2 != 0 {
		return "<undecodable>"
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[2*i:])
	}
	return string(utf16.Decode(units))
}

func (f *fake) run(_ context.Context, name string, args []string) ([]byte, error) {
	f.calls = append(f.calls, call{name: name, args: append([]string(nil), args...)})
	script := ""
	if name == "powershell" && len(args) == 4 && args[2] == "-EncodedCommand" {
		script = decodePS(args[3])
	}
	if f.fn != nil {
		return f.fn(name, script, args)
	}
	return nil, fmt.Errorf("unexpected command %s %v", name, args)
}

func (f *fake) driver() *Driver { return NewWithRunner(f.run) }

func cmdErr(name, stderr string) error {
	return &commandError{name: name, stderr: stderr, err: errors.New("exit status 1")}
}

var savePathRE = regexp.MustCompile(`Save\('((?:[^']|'')*)'`)

func extractSavePath(script string) string {
	m := savePathRE.FindStringSubmatch(script)
	if len(m) < 2 {
		return ""
	}
	return strings.ReplaceAll(m[1], "''", "'")
}

func isCaptureScript(script string) bool {
	return strings.Contains(script, "CopyFromScreen")
}

// winFrontmostFn scripts the foreground-window query plus optional handlers.
func winFrontmostFn(app, title string, extra func(name, script string, args []string) ([]byte, error)) func(name, script string, args []string) ([]byte, error) {
	payload := fmt.Sprintf(`{"app":%q,"title":%q}`, app, title)
	return func(name, script string, args []string) ([]byte, error) {
		if script == frontmostScript() {
			return []byte(payload), nil
		}
		if extra != nil {
			return extra(name, script, args)
		}
		return nil, fmt.Errorf("unexpected powershell script:\n%s", script)
	}
}

func writeCapture(script string, data []byte) ([]byte, error) {
	path := extractSavePath(script)
	if path == "" {
		return nil, errors.New("capture script has no Save path")
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, err
	}
	return nil, nil
}

func extraCalls(f *fake) []call {
	if len(f.calls) <= 1 { // one frontmost query
		return nil
	}
	return f.calls[1:]
}

func TestEncodePSRoundTrip(t *testing.T) {
	cases := []string{"", "abc", "Hello, 世界", "line1\nline2'\"" + `\path\file`, "Get-Date"}
	for _, s := range cases {
		if got := decodePS(encodePS(s)); got != s {
			t.Errorf("round-trip(%q) = %q", s, got)
		}
	}
	if got := encodePS("abc"); got != "YQBiAGMA" {
		t.Errorf("encodePS(abc) = %q, want YQBiAGMA", got)
	}
}

func TestPSArgs(t *testing.T) {
	got := psArgs("Write-Output 1")
	want := []string{"-NoProfile", "-NonInteractive", "-EncodedCommand", encodePS("Write-Output 1")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("psArgs = %v, want %v", got, want)
	}
}

func TestEscapeSendKeys(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"plain text 123", "plain text 123"},
		{"a+b", "a{+}b"},
		{"{x}", "{{}x{}}"},
		{"[]()+^%~", "{[}{]}{(}{)}{+}{^}{%}{~}"},
		{"a^b%c~d", "a{^}b{%}c{~}d"},
		{"(hello)", "{(}hello{)}"},
	}
	for _, tc := range cases {
		if got := escapeSendKeys(tc.in); got != tc.want {
			t.Errorf("escapeSendKeys(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPSQuote(t *testing.T) {
	if got := psQuote("a'b"); got != `'a''b'` {
		t.Fatalf("psQuote = %s", got)
	}
	if got := psQuote(`C:\temp\x`); got != `'C:\temp\x'` {
		t.Fatalf("psQuote path = %s", got)
	}
}

func TestDisplayIndex(t *testing.T) {
	if n, ok := displayIndex("display-1"); !ok || n != 1 {
		t.Fatalf("display-1 = %d, %v", n, ok)
	}
	if n, ok := displayIndex("display-2"); !ok || n != 2 {
		t.Fatalf("display-2 = %d, %v", n, ok)
	}
	for _, bad := range []string{"", "display-0", "display-x", "display-", "main"} {
		if _, ok := displayIndex(bad); ok {
			t.Fatalf("displayIndex(%q) should fail", bad)
		}
	}
}

func TestParseWindowsDisplays(t *testing.T) {
	raw := []byte(`[{"primary":false,"x":1920,"y":0,"w":2560,"h":1440},{"primary":true,"x":0,"y":0,"w":1920,"h":1080}]`)
	got, err := parseWindowsDisplays(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.DisplayInfo{
		{DisplayID: "display-1", IsActive: false, Bounds: "1920,0,2560,1440"},
		{DisplayID: "display-2", IsActive: true, Bounds: "0,0,1920,1080"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseWindowsDisplays = %+v, want %+v", got, want)
	}

	// Windows PowerShell emits a single object when only one screen exists.
	single, err := parseWindowsDisplays([]byte(`{"primary":true,"x":0,"y":0,"w":1440,"h":900}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(single, []domain.DisplayInfo{{DisplayID: "display-1", IsActive: true, Bounds: "0,0,1440,900"}}) {
		t.Fatalf("single = %+v", single)
	}

	// No primary flagged: the first screen becomes active.
	none, err := parseWindowsDisplays([]byte(`[{"primary":false,"x":0,"y":0,"w":800,"h":600},{"primary":false,"x":800,"y":0,"w":800,"h":600}]`))
	if err != nil {
		t.Fatal(err)
	}
	if !none[0].IsActive || none[1].IsActive {
		t.Fatalf("no-primary active flags = %+v", none)
	}

	for _, bad := range []string{"", "[]", "not json", "{"} {
		if _, err := parseWindowsDisplays([]byte(bad)); err == nil {
			t.Errorf("parseWindowsDisplays(%q) should error", bad)
		}
	}
}

func TestDisplays(t *testing.T) {
	f := &fake{fn: func(name, script string, args []string) ([]byte, error) {
		if script != displaysScript {
			return nil, fmt.Errorf("unexpected script:\n%s", script)
		}
		return []byte(`[{"primary":true,"x":0,"y":0,"w":1920,"h":1080}]`), nil
	}}
	got, err := f.driver().Displays(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.DisplayInfo{{DisplayID: "display-1", IsActive: true, Bounds: "0,0,1920,1080"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Displays = %+v, want %+v", got, want)
	}
}

func TestDisplaysFallback(t *testing.T) {
	for name, fn := range map[string]func(name, script string, args []string) ([]byte, error){
		"probe error": func(name, script string, args []string) ([]byte, error) {
			return nil, cmdErr("powershell", "boom")
		},
		"garbage": func(name, script string, args []string) ([]byte, error) {
			return []byte("not json"), nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{fn: fn}
			got, err := f.driver().Displays(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			want := []domain.DisplayInfo{{DisplayID: "display-1", IsActive: true, Bounds: "0,0,0,0"}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("fallback = %+v, want %+v", got, want)
			}
		})
	}
}

func TestPermissionsProbes(t *testing.T) {
	t.Run("granted", func(t *testing.T) {
		f := &fake{fn: winFrontmostFn("notepad", "Untitled", func(name, script string, args []string) ([]byte, error) {
			if isCaptureScript(script) {
				return writeCapture(script, []byte("PNG"))
			}
			return nil, fmt.Errorf("unexpected script:\n%s", script)
		})}
		got, err := f.driver().Permissions(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if got[driver.PermissionScreenRecording] != driver.PermissionGranted {
			t.Errorf("screen-recording = %q, want granted", got[driver.PermissionScreenRecording])
		}
		if got[driver.PermissionAccessibility] != driver.PermissionGranted {
			t.Errorf("accessibility = %q, want granted", got[driver.PermissionAccessibility])
		}
		if got[driver.PermissionMicrophone] != driver.PermissionNotDetermined {
			t.Errorf("microphone = %q, want not-determined", got[driver.PermissionMicrophone])
		}
	})

	t.Run("denied", func(t *testing.T) {
		f := &fake{fn: func(name, script string, args []string) ([]byte, error) {
			return nil, cmdErr("powershell", "Access is denied")
		}}
		got, err := f.driver().Permissions(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if got[driver.PermissionScreenRecording] != driver.PermissionDenied {
			t.Errorf("screen-recording = %q, want denied", got[driver.PermissionScreenRecording])
		}
		if got[driver.PermissionAccessibility] != driver.PermissionDenied {
			t.Errorf("accessibility = %q, want denied", got[driver.PermissionAccessibility])
		}
		if got[driver.PermissionMicrophone] != driver.PermissionNotDetermined {
			t.Errorf("microphone = %q, want not-determined", got[driver.PermissionMicrophone])
		}
	})
}

func TestRequestPermissionReProbes(t *testing.T) {
	f := &fake{fn: func(name, script string, args []string) ([]byte, error) {
		return nil, cmdErr("powershell", "Access is denied")
	}}
	d := f.driver()
	st, err := d.RequestPermission(context.Background(), driver.PermissionAccessibility)
	if err != nil {
		t.Fatal(err)
	}
	if st != driver.PermissionDenied {
		t.Fatalf("accessibility = %q, want denied", st)
	}
	st, err = d.RequestPermission(context.Background(), driver.PermissionMicrophone)
	if err != nil {
		t.Fatal(err)
	}
	if st != driver.PermissionNotDetermined {
		t.Fatalf("microphone = %q, want not-determined", st)
	}
	if _, err := d.RequestPermission(context.Background(), driver.Permission("camera")); !errors.Is(err, driver.ErrUnsupported) {
		t.Fatalf("unknown permission err = %v, want ErrUnsupported", err)
	}
}

func TestParseFrontmost(t *testing.T) {
	f, err := parseFrontmost([]byte(`{"app":"notepad","title":"Untitled - Notepad"}`))
	if err != nil {
		t.Fatal(err)
	}
	if f.App != "notepad" || f.Title != "Untitled - Notepad" {
		t.Fatalf("parseFrontmost = %+v", f)
	}
	if got := f.summary(); got != "notepad, Untitled - Notepad" {
		t.Fatalf("summary = %q", got)
	}
	if got := (winFrontmost{App: "notepad"}).summary(); got != "notepad" {
		t.Fatalf("app-only summary = %q", got)
	}
	if _, err := parseFrontmost([]byte("not json")); err == nil {
		t.Fatal("bad json must error")
	}
}

func TestObserveSuccess(t *testing.T) {
	payload := []byte("PNGDATA-EXACT-BYTES")
	f := &fake{fn: winFrontmostFn("notepad", "Untitled - Notepad", func(name, script string, args []string) ([]byte, error) {
		if isCaptureScript(script) {
			return writeCapture(script, payload)
		}
		return nil, fmt.Errorf("unexpected script:\n%s", script)
	})}
	obs, err := f.driver().Observe(context.Background(), driver.ObserveRequest{HighRes: true})
	if err != nil {
		t.Fatal(err)
	}
	if obs.Digest.ScreenDigest != sha256Hex(payload) {
		t.Errorf("ScreenDigest = %s, want %s", obs.Digest.ScreenDigest, sha256Hex(payload))
	}
	wantSummary := "notepad, Untitled - Notepad"
	if obs.Digest.AXDigest != sha256Hex([]byte(wantSummary)) {
		t.Errorf("AXDigest = %s, want %s", obs.Digest.AXDigest, sha256Hex([]byte(wantSummary)))
	}
	if obs.DisplayID != "display-1" || !obs.HighRes {
		t.Errorf("DisplayID/HighRes = %q/%v", obs.DisplayID, obs.HighRes)
	}
	wantFields := []driver.Field{{Path: "/frontmost", Role: "ax-summary", Value: wantSummary}}
	if !reflect.DeepEqual(obs.Fields, wantFields) {
		t.Errorf("Fields = %+v, want %+v", obs.Fields, wantFields)
	}
	if obs.Digest.CapturedAt == 0 {
		t.Error("CapturedAt is zero")
	}
	if len(f.calls) == 0 || f.calls[0].name != "powershell" {
		t.Fatalf("calls = %+v, want powershell", f.calls)
	}
	args := f.calls[0].args
	if len(args) != 4 || args[0] != "-NoProfile" || args[1] != "-NonInteractive" || args[2] != "-EncodedCommand" {
		t.Fatalf("capture argv = %v", args)
	}
	script := decodePS(args[3])
	if !strings.Contains(script, "CopyFromScreen") || !strings.Contains(script, "$index = 0") {
		t.Errorf("capture script = %s", script)
	}
}

func TestObserveKnownDisplay(t *testing.T) {
	payload := []byte("PNG2")
	f := &fake{fn: func(name, script string, args []string) ([]byte, error) {
		switch {
		case script == displaysScript:
			return []byte(`[{"primary":true,"x":0,"y":0,"w":1920,"h":1080},{"primary":false,"x":1920,"y":0,"w":2560,"h":1440}]`), nil
		case script == frontmostScript():
			return []byte(`{"app":"notepad","title":"Untitled"}`), nil
		case isCaptureScript(script):
			if !strings.Contains(script, "$index = 1") {
				return nil, fmt.Errorf("capture used wrong screen index: %s", script)
			}
			return writeCapture(script, payload)
		}
		return nil, fmt.Errorf("unexpected script:\n%s", script)
	}}
	id := "display-2"
	obs, err := f.driver().Observe(context.Background(), driver.ObserveRequest{DisplayID: &id})
	if err != nil {
		t.Fatal(err)
	}
	if obs.DisplayID != "display-2" {
		t.Fatalf("DisplayID = %q, want display-2", obs.DisplayID)
	}
}

func TestObserveUnknownDisplay(t *testing.T) {
	f := &fake{fn: func(name, script string, args []string) ([]byte, error) {
		if script == displaysScript {
			return []byte(`[{"primary":true,"x":0,"y":0,"w":1920,"h":1080}]`), nil
		}
		return nil, fmt.Errorf("unexpected script:\n%s", script)
	}}
	malformed := "main"
	if _, err := f.driver().Observe(context.Background(), driver.ObserveRequest{DisplayID: &malformed}); !errors.Is(err, driver.ErrDisplayUnavailable) {
		t.Fatalf("malformed display err = %v, want ErrDisplayUnavailable", err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("no commands should run for a malformed display id, got %+v", f.calls)
	}
	unknown := "display-9"
	if _, err := f.driver().Observe(context.Background(), driver.ObserveRequest{DisplayID: &unknown}); !errors.Is(err, driver.ErrDisplayUnavailable) {
		t.Fatalf("unknown display err = %v, want ErrDisplayUnavailable", err)
	}
}

func TestObserveCaptureFailure(t *testing.T) {
	t.Run("capture unavailable", func(t *testing.T) {
		f := &fake{fn: func(name, script string, args []string) ([]byte, error) {
			return nil, cmdErr("powershell", "Exception: capture failed")
		}}
		_, err := f.driver().Observe(context.Background(), driver.ObserveRequest{})
		if !errors.Is(err, driver.ErrCaptureUnavailable) {
			t.Fatalf("err = %v, want ErrCaptureUnavailable", err)
		}
		if len(f.calls) != 1 {
			t.Fatalf("calls = %d, want 1 capture attempt", len(f.calls))
		}
	})
	t.Run("permission missing", func(t *testing.T) {
		f := &fake{fn: func(name, script string, args []string) ([]byte, error) {
			return nil, cmdErr("powershell", "Access is denied")
		}}
		_, err := f.driver().Observe(context.Background(), driver.ObserveRequest{})
		if !errors.Is(err, driver.ErrPermissionMissing) {
			t.Fatalf("err = %v, want ErrPermissionMissing", err)
		}
	})
}

func TestObservationExcludesInjectedText(t *testing.T) {
	secret := "s3cr3t-typed-text"
	f := &fake{fn: winFrontmostFn("notepad", "Untitled", func(name, script string, args []string) ([]byte, error) {
		switch {
		case script == sendKeysScript(secret):
			return nil, nil
		case isCaptureScript(script):
			return writeCapture(script, []byte("PNG"))
		}
		return nil, fmt.Errorf("unexpected script:\n%s", script)
	})}
	d := f.driver()
	action := domain.Action{
		Kind:      domain.KindType,
		Target:    domain.ActionTarget{App: "notepad"},
		Arguments: map[string]string{"text": secret},
	}
	if err := d.Inject(context.Background(), action); err != nil {
		t.Fatal(err)
	}
	obs, err := d.Observe(context.Background(), driver.ObserveRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rendered := fmt.Sprintf("%+v", obs)
	if strings.Contains(rendered, secret) {
		t.Fatalf("observation leaked typed text: %s", rendered)
	}
}

func TestMatchApp(t *testing.T) {
	cases := []struct {
		front, target string
		want          bool
	}{
		{"notepad", "notepad", true},
		{"Notepad", "NOTEPAD", true},
		{"notepad", "notepad.exe", true},
		{"notepad.exe", "notepad", true},
		{"notepad", "firefox", false},
		{"", "notepad", false},
		{"notepad", "", false},
	}
	for _, tc := range cases {
		if got := matchApp(tc.front, tc.target); got != tc.want {
			t.Errorf("matchApp(%q, %q) = %v, want %v", tc.front, tc.target, got, tc.want)
		}
	}
}

func TestTargetExists(t *testing.T) {
	cases := []struct {
		name string
		app  string
		want bool
	}{
		{"exact", "notepad", true},
		{"case-insensitive", "NOTEPAD", true},
		{"exe suffix", "notepad.exe", true},
		{"mismatch", "firefox", false},
		{"empty app", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{fn: winFrontmostFn("notepad", "Untitled", nil)}
			got, err := f.driver().TargetExists(context.Background(), domain.ActionTarget{App: tc.app})
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("TargetExists(%q) = %v, want %v", tc.app, got, tc.want)
			}
		})
	}
}

func TestTargetExistsPropagatesError(t *testing.T) {
	f := &fake{fn: func(name, script string, args []string) ([]byte, error) {
		return nil, cmdErr("powershell", "Access is denied")
	}}
	_, err := f.driver().TargetExists(context.Background(), domain.ActionTarget{App: "notepad"})
	if !errors.Is(err, driver.ErrPermissionMissing) {
		t.Fatalf("err = %v, want ErrPermissionMissing", err)
	}
}

func TestKeycodeToSendKeys(t *testing.T) {
	cases := []struct {
		code   int
		want   string
		wantOK bool
	}{
		{13, "{ENTER}", true},
		{9, "{TAB}", true},
		{27, "{ESC}", true},
		{32, " ", true},
		{8, "{BACKSPACE}", true},
		{46, "{DEL}", true},
		{37, "{LEFT}", true},
		{38, "{UP}", true},
		{39, "{RIGHT}", true},
		{40, "{DOWN}", true},
		{36, "{HOME}", true},
		{35, "{END}", true},
		{33, "{PGUP}", true},
		{34, "{PGDN}", true},
		{112, "{F1}", true},
		{123, "{F12}", true},
		{65, "a", true},
		{90, "z", true},
		{48, "0", true},
		{57, "9", true},
		{0, "", false},
		{1, "", false},
		{45, "", false},
		{91, "", false},
		{111, "", false},
		{124, "", false},
		{999, "", false},
	}
	for _, tc := range cases {
		got, ok := keycodeToSendKeys(tc.code)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("keycodeToSendKeys(%d) = %q, %v; want %q, %v", tc.code, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestInjectKinds(t *testing.T) {
	cases := []struct {
		name       string
		action     domain.Action
		wantScript string
	}{
		{
			name: "click",
			action: domain.Action{
				Kind:      domain.KindClick,
				Target:    domain.ActionTarget{App: "notepad"},
				Arguments: map[string]string{"x": "100", "y": "200"},
			},
			wantScript: clickScript(100, 200),
		},
		{
			name: "type escapes sendkeys",
			action: domain.Action{
				Kind:      domain.KindType,
				Target:    domain.ActionTarget{App: "notepad"},
				Arguments: map[string]string{"text": "a+b{"},
			},
			wantScript: sendKeysScript("a{+}b{{}"),
		},
		{
			name: "key as sendkeys sequence",
			action: domain.Action{
				Kind:      domain.KindKeyPress,
				Target:    domain.ActionTarget{App: "notepad"},
				Arguments: map[string]string{"key": "{ENTER}"},
			},
			wantScript: sendKeysScript("{ENTER}"),
		},
		{
			name: "key keycode enter",
			action: domain.Action{
				Kind:      domain.KindKeyPress,
				Target:    domain.ActionTarget{App: "notepad"},
				Arguments: map[string]string{"keycode": "13"},
			},
			wantScript: sendKeysScript("{ENTER}"),
		},
		{
			name: "key keycode letter",
			action: domain.Action{
				Kind:      domain.KindKeyPress,
				Target:    domain.ActionTarget{App: "notepad"},
				Arguments: map[string]string{"keycode": "65"},
			},
			wantScript: sendKeysScript("a"),
		},
		{
			name: "key preferred over keycode",
			action: domain.Action{
				Kind:      domain.KindKeyPress,
				Target:    domain.ActionTarget{App: "notepad"},
				Arguments: map[string]string{"key": "{TAB}", "keycode": "13"},
			},
			wantScript: sendKeysScript("{TAB}"),
		},
		{
			name: "open app",
			action: domain.Action{
				Kind:   domain.KindOpenApp,
				Target: domain.ActionTarget{App: "notepad"},
			},
			wantScript: openAppScript("notepad"),
		},
		{
			name: "focus window",
			action: domain.Action{
				Kind:   domain.KindFocusWindow,
				Target: domain.ActionTarget{App: "notepad"},
			},
			wantScript: focusScript("notepad"),
		},
		{
			name: "read screen",
			action: domain.Action{
				Kind:   domain.KindReadScreen,
				Target: domain.ActionTarget{App: "notepad"},
			},
			wantScript: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{fn: winFrontmostFn("notepad", "Untitled", func(name, script string, args []string) ([]byte, error) {
				return nil, nil
			})}
			if err := f.driver().Inject(context.Background(), tc.action); err != nil {
				t.Fatal(err)
			}
			got := extraCalls(f)
			if tc.wantScript == "" {
				if len(got) != 0 {
					t.Fatalf("extra calls = %+v, want none", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("extra calls = %+v, want exactly one", got)
			}
			wantArgs := psArgs(tc.wantScript)
			if got[0].name != "powershell" || !reflect.DeepEqual(got[0].args, wantArgs) {
				t.Fatalf("call = %s %v, want powershell %v", got[0].name, got[0].args, wantArgs)
			}
		})
	}
}

func TestClickScriptContents(t *testing.T) {
	script := clickScript(100, 200)
	if !strings.Contains(script, "SetCursorPos(100, 200)") {
		t.Errorf("click script missing SetCursorPos: %s", script)
	}
	if !strings.Contains(script, "mouse_event(0x0002") || !strings.Contains(script, "mouse_event(0x0004") {
		t.Errorf("click script missing left down/up: %s", script)
	}
}

func TestTypeScriptPayload(t *testing.T) {
	script := sendKeysScript(escapeSendKeys("a+b{"))
	if !strings.Contains(script, "SendWait('a{+}b{{}')") {
		t.Errorf("type script = %s", script)
	}
}

func TestInjectKeyPressErrors(t *testing.T) {
	cases := []struct {
		name string
		args map[string]string
	}{
		{"missing", map[string]string{}},
		{"non numeric keycode", map[string]string{"keycode": "abc"}},
		{"negative keycode", map[string]string{"keycode": "-1"}},
		{"unmapped keycode", map[string]string{"keycode": "999"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{fn: winFrontmostFn("notepad", "Untitled", nil)}
			action := domain.Action{Kind: domain.KindKeyPress, Target: domain.ActionTarget{App: "notepad"}, Arguments: tc.args}
			if err := f.driver().Inject(context.Background(), action); !errors.Is(err, driver.ErrDriver) {
				t.Fatalf("err = %v, want ErrDriver", err)
			}
			if len(extraCalls(f)) != 0 {
				t.Fatalf("no injection command should run on bad args: %+v", extraCalls(f))
			}
		})
	}
}

func TestInjectMissingArgs(t *testing.T) {
	cases := []struct {
		name   string
		action domain.Action
	}{
		{"click missing y", domain.Action{Kind: domain.KindClick, Target: domain.ActionTarget{App: "notepad"}, Arguments: map[string]string{"x": "10"}}},
		{"click non-numeric x", domain.Action{Kind: domain.KindClick, Target: domain.ActionTarget{App: "notepad"}, Arguments: map[string]string{"x": "a", "y": "2"}}},
		{"type empty text", domain.Action{Kind: domain.KindType, Target: domain.ActionTarget{App: "notepad"}, Arguments: map[string]string{"text": ""}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{fn: winFrontmostFn("notepad", "Untitled", nil)}
			if err := f.driver().Inject(context.Background(), tc.action); !errors.Is(err, driver.ErrDriver) {
				t.Fatalf("err = %v, want ErrDriver", err)
			}
			if len(extraCalls(f)) != 0 {
				t.Fatalf("no injection command should run on bad args: %+v", extraCalls(f))
			}
		})
	}
}

func TestInjectTargetGone(t *testing.T) {
	f := &fake{fn: winFrontmostFn("notepad", "Untitled", nil)}
	action := domain.Action{
		Kind:      domain.KindClick,
		Target:    domain.ActionTarget{App: "firefox"},
		Arguments: map[string]string{"x": "1", "y": "2"},
	}
	if err := f.driver().Inject(context.Background(), action); !errors.Is(err, driver.ErrTargetGone) {
		t.Fatalf("err = %v, want ErrTargetGone", err)
	}
	if len(f.calls) != 1 {
		t.Fatalf("only the frontmost query should run when target is gone: %+v", f.calls)
	}
}

func TestInjectFocusFailureIsTargetGone(t *testing.T) {
	f := &fake{fn: winFrontmostFn("notepad", "Untitled", func(name, script string, args []string) ([]byte, error) {
		if script == focusScript("notepad") {
			return nil, cmdErr("powershell", "target-gone: AppActivate failed")
		}
		return nil, fmt.Errorf("unexpected script:\n%s", script)
	})}
	action := domain.Action{Kind: domain.KindFocusWindow, Target: domain.ActionTarget{App: "notepad"}}
	if err := f.driver().Inject(context.Background(), action); !errors.Is(err, driver.ErrTargetGone) {
		t.Fatalf("err = %v, want ErrTargetGone", err)
	}
}

func TestInjectUnsupportedKinds(t *testing.T) {
	d := NewWithRunner(func(context.Context, string, []string) ([]byte, error) {
		t.Fatal("runner must not be called for unsupported kinds")
		return nil, nil
	})
	for _, kind := range []domain.ActionKind{domain.KindScroll, domain.KindRunShortcut} {
		err := d.Inject(context.Background(), domain.Action{Kind: kind, Target: domain.ActionTarget{App: "notepad"}})
		if !errors.Is(err, driver.ErrUnsupported) {
			t.Errorf("Inject(%s) err = %v, want ErrUnsupported", kind, err)
		}
	}
}

func TestSupportedKinds(t *testing.T) {
	d := New()
	for _, k := range []domain.ActionKind{domain.KindClick, domain.KindType, domain.KindKeyPress, domain.KindOpenApp, domain.KindFocusWindow, domain.KindReadScreen} {
		if !d.Supports(k) {
			t.Errorf("Supports(%s) = false, want true", k)
		}
	}
	for _, k := range []domain.ActionKind{domain.KindScroll, domain.KindRunShortcut} {
		if d.Supports(k) {
			t.Errorf("Supports(%s) = true, want false", k)
		}
	}
}

func TestClassifyStderr(t *testing.T) {
	cases := []struct {
		stderr   string
		timedOut bool
		want     error
	}{
		{"Access is denied", false, driver.ErrPermissionMissing},
		{"System.UnauthorizedAccessException: ...", false, driver.ErrPermissionMissing},
		{"permission denied", false, driver.ErrPermissionMissing},
		{"target-gone: AppActivate failed", false, driver.ErrTargetGone},
		{"No process is associated with this object", false, driver.ErrTargetGone},
		{"Cannot find a process with the name", false, driver.ErrTargetGone},
		{"display unavailable", false, driver.ErrDisplayUnavailable},
		{"some other failure", false, driver.ErrDriver},
		{"", true, driver.ErrDriver},
	}
	for _, tc := range cases {
		err := classifyStderr("powershell", tc.stderr, tc.timedOut)
		if !errors.Is(err, tc.want) {
			t.Errorf("classifyStderr(%q, %v) = %v, want %v", tc.stderr, tc.timedOut, err, tc.want)
		}
	}
}

func TestUnsupportedOnOtherGOOS(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("GOOS gate only applies on non-windows hosts")
	}
	d := New()
	if _, err := d.Displays(context.Background()); !errors.Is(err, driver.ErrUnsupported) {
		t.Errorf("Displays err = %v, want ErrUnsupported", err)
	}
	if _, err := d.Permissions(context.Background()); !errors.Is(err, driver.ErrUnsupported) {
		t.Errorf("Permissions err = %v, want ErrUnsupported", err)
	}
	if _, err := d.Observe(context.Background(), driver.ObserveRequest{}); !errors.Is(err, driver.ErrUnsupported) {
		t.Errorf("Observe err = %v, want ErrUnsupported", err)
	}
	if _, err := d.TargetExists(context.Background(), domain.ActionTarget{App: "notepad"}); !errors.Is(err, driver.ErrUnsupported) {
		t.Errorf("TargetExists err = %v, want ErrUnsupported", err)
	}
	if _, err := d.RequestPermission(context.Background(), driver.PermissionAccessibility); !errors.Is(err, driver.ErrUnsupported) {
		t.Errorf("RequestPermission err = %v, want ErrUnsupported", err)
	}
}
