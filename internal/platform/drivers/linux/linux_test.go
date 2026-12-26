package linux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/driver"
)

type call struct {
	name string
	args []string
}

type fake struct {
	calls []call
	fn    func(name, key string, args []string) ([]byte, error)
}

func (f *fake) run(_ context.Context, name string, args []string) ([]byte, error) {
	f.calls = append(f.calls, call{name: name, args: append([]string(nil), args...)})
	key := name + " " + strings.Join(args, " ")
	if f.fn != nil {
		return f.fn(name, key, args)
	}
	return nil, fmt.Errorf("unexpected command %q", key)
}

func (f *fake) driver() *Driver { return NewWithRunner(f.run) }

func cmdErr(name, stderr string) error {
	return &commandError{name: name, stderr: stderr, err: errors.New("exit status 1")}
}

// frontmostFn scripted responses for the frontmost query sequence.
func frontmostFn(app, class, title string, extra func(name, key string, args []string) ([]byte, error)) func(name, key string, args []string) ([]byte, error) {
	return func(name, key string, args []string) ([]byte, error) {
		switch key {
		case "xdotool getactivewindow getwindowname":
			return []byte(title), nil
		case "xdotool getactivewindow getwindowpid":
			return []byte("123"), nil
		case "ps -o comm= -p 123":
			return []byte(app + "\n"), nil
		case "xdotool getactivewindow getwindowclassname":
			return []byte(class), nil
		}
		if extra != nil {
			return extra(name, key, args)
		}
		return nil, fmt.Errorf("unexpected command %q", key)
	}
}

func capturePath(name string, args []string) string {
	if name == "scrot" {
		return args[0]
	}
	return args[len(args)-1]
}

func writeCapture(name, key string, args []string, data []byte) ([]byte, error) {
	if name != "import" && name != "scrot" && name != "gnome-screenshot" {
		return nil, fmt.Errorf("unexpected command %q", key)
	}
	if err := os.WriteFile(capturePath(name, args), data, 0o600); err != nil {
		return nil, err
	}
	return nil, nil
}

func extraCalls(f *fake) []call {
	const frontmostCalls = 4 // title, pid, ps, class
	if len(f.calls) <= frontmostCalls {
		return nil
	}
	return f.calls[frontmostCalls:]
}

func TestDisplayIndex(t *testing.T) {
	if n, ok := displayIndex("display-1"); !ok || n != 1 {
		t.Fatalf("display-1 = %d, %v", n, ok)
	}
	if n, ok := displayIndex("display-3"); !ok || n != 3 {
		t.Fatalf("display-3 = %d, %v", n, ok)
	}
	for _, bad := range []string{"", "display-0", "display-x", "display-", "main"} {
		if _, ok := displayIndex(bad); ok {
			t.Fatalf("displayIndex(%q) should fail", bad)
		}
	}
}

func TestParseXrandr(t *testing.T) {
	raw := []byte(`Screen 0: minimum 8 x 8, current 4480 x 1440, maximum 32767 x 32767
eDP-1 connected primary 1920x1080+0+0 (normal left inverted right x axis y axis) 344mm x 194mm
   1920x1080     60.00*+
HDMI-1 connected 2560x1440+1920+0 (normal left inverted right x axis y axis) 597mm x 336mm
DP-1 disconnected (normal left inverted right x axis y axis)
`)
	got := parseXrandr(raw)
	want := []domain.DisplayInfo{
		{DisplayID: "display-1", IsActive: true, Bounds: "0,0,1920,1080"},
		{DisplayID: "display-2", IsActive: false, Bounds: "1920,0,2560,1440"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseXrandr = %+v, want %+v", got, want)
	}

	noPrimary := []byte("DP-1 connected 800x600+0+0\nDP-2 connected 1024x768+800+0\n")
	got = parseXrandr(noPrimary)
	want = []domain.DisplayInfo{
		{DisplayID: "display-1", IsActive: true, Bounds: "0,0,800,600"},
		{DisplayID: "display-2", IsActive: false, Bounds: "800,0,1024,768"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseXrandr no-primary = %+v, want %+v", got, want)
	}

	for _, garbage := range []string{"", "garbage\nnot connected\n", "DP-1 connected\n", "DP-1 connected weird geometry"} {
		if got := parseXrandr([]byte(garbage)); len(got) != 0 {
			t.Fatalf("parseXrandr(%q) = %+v, want empty", garbage, got)
		}
	}
}

func TestDisplays(t *testing.T) {
	f := &fake{fn: func(name, key string, args []string) ([]byte, error) {
		if key != "xrandr --query" {
			return nil, fmt.Errorf("unexpected command %q", key)
		}
		return []byte("eDP-1 connected primary 1920x1080+0+0\nHDMI-1 connected 2560x1440+1920+0\n"), nil
	}}
	got, err := f.driver().Displays(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.DisplayInfo{
		{DisplayID: "display-1", IsActive: true, Bounds: "0,0,1920,1080"},
		{DisplayID: "display-2", IsActive: false, Bounds: "1920,0,2560,1440"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Displays = %+v, want %+v", got, want)
	}
}

func TestDisplaysFallback(t *testing.T) {
	for name, fn := range map[string]func(name, key string, args []string) ([]byte, error){
		"probe error": func(name, key string, args []string) ([]byte, error) {
			return nil, cmdErr("xrandr", "cannot open display")
		},
		"garbage": func(name, key string, args []string) ([]byte, error) {
			return []byte("not xrandr output\n"), nil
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
		f := &fake{fn: frontmostFn("code", "Code", "Editor", func(name, key string, args []string) ([]byte, error) {
			if name == "import" || name == "scrot" || name == "gnome-screenshot" {
				return writeCapture(name, key, args, []byte("PNG"))
			}
			return nil, fmt.Errorf("unexpected command %q", key)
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
		f := &fake{fn: func(name, key string, args []string) ([]byte, error) {
			return nil, cmdErr(name, "permission denied")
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
	f := &fake{fn: func(name, key string, args []string) ([]byte, error) {
		return nil, cmdErr(name, "permission denied")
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

func TestObserveSuccess(t *testing.T) {
	payload := []byte("PNGDATA-EXACT-BYTES")
	f := &fake{fn: frontmostFn("code", "Code", "Editor", func(name, key string, args []string) ([]byte, error) {
		if name == "import" || name == "scrot" || name == "gnome-screenshot" {
			return writeCapture(name, key, args, payload)
		}
		return nil, fmt.Errorf("unexpected command %q", key)
	})}
	obs, err := f.driver().Observe(context.Background(), driver.ObserveRequest{HighRes: true})
	if err != nil {
		t.Fatal(err)
	}
	if obs.Digest.ScreenDigest != sha256Hex(payload) {
		t.Errorf("ScreenDigest = %s, want %s", obs.Digest.ScreenDigest, sha256Hex(payload))
	}
	wantSummary := "code, Code, Editor"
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
	if len(f.calls) == 0 || f.calls[0].name != "import" {
		t.Fatalf("first command = %+v, want import", f.calls)
	}
	wantArgs := []string{"-window", "root", ""}
	if len(f.calls[0].args) != 3 || f.calls[0].args[0] != wantArgs[0] || f.calls[0].args[1] != wantArgs[1] || f.calls[0].args[2] == "" {
		t.Errorf("import args = %v, want %v with a file path", f.calls[0].args, wantArgs)
	}
}

func TestObserveCaptureChainFallback(t *testing.T) {
	payload := []byte("SCROT-BYTES")
	f := &fake{fn: frontmostFn("code", "Code", "Editor", func(name, key string, args []string) ([]byte, error) {
		switch name {
		case "import":
			return nil, cmdErr("import", "unable to capture")
		case "scrot":
			return writeCapture(name, key, args, payload)
		default:
			return nil, fmt.Errorf("unexpected command %q", key)
		}
	})}
	obs, err := f.driver().Observe(context.Background(), driver.ObserveRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if obs.Digest.ScreenDigest != sha256Hex(payload) {
		t.Errorf("ScreenDigest = %s, want %s", obs.Digest.ScreenDigest, sha256Hex(payload))
	}
	if f.calls[0].name != "import" || f.calls[1].name != "scrot" {
		t.Fatalf("capture order = %v, want import then scrot", f.calls)
	}
}

func TestObserveCaptureFailure(t *testing.T) {
	t.Run("capture unavailable", func(t *testing.T) {
		f := &fake{fn: func(name, key string, args []string) ([]byte, error) {
			return nil, cmdErr(name, "boom")
		}}
		_, err := f.driver().Observe(context.Background(), driver.ObserveRequest{})
		if !errors.Is(err, driver.ErrCaptureUnavailable) {
			t.Fatalf("err = %v, want ErrCaptureUnavailable", err)
		}
		if len(f.calls) != 3 {
			t.Fatalf("calls = %d, want 3 capture tools tried", len(f.calls))
		}
	})
	t.Run("permission missing", func(t *testing.T) {
		f := &fake{fn: func(name, key string, args []string) ([]byte, error) {
			return nil, cmdErr(name, "Error: Cannot open display: :0")
		}}
		_, err := f.driver().Observe(context.Background(), driver.ObserveRequest{})
		if !errors.Is(err, driver.ErrPermissionMissing) {
			t.Fatalf("err = %v, want ErrPermissionMissing", err)
		}
	})
}

func TestObserveUnknownDisplay(t *testing.T) {
	f := &fake{fn: func(name, key string, args []string) ([]byte, error) {
		if key == "xrandr --query" {
			return []byte("eDP-1 connected primary 1920x1080+0+0\n"), nil
		}
		return nil, fmt.Errorf("unexpected command %q", key)
	}}
	malformed := "main"
	if _, err := f.driver().Observe(context.Background(), driver.ObserveRequest{DisplayID: &malformed}); !errors.Is(err, driver.ErrDisplayUnavailable) {
		t.Fatalf("malformed display err = %v, want ErrDisplayUnavailable", err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("no commands should run for a malformed display id, got %v", f.calls)
	}
	unknown := "display-9"
	if _, err := f.driver().Observe(context.Background(), driver.ObserveRequest{DisplayID: &unknown}); !errors.Is(err, driver.ErrDisplayUnavailable) {
		t.Fatalf("unknown display err = %v, want ErrDisplayUnavailable", err)
	}
}

func TestObserveKnownDisplay(t *testing.T) {
	payload := []byte("PNG2")
	f := &fake{fn: frontmostFn("code", "Code", "Editor", func(name, key string, args []string) ([]byte, error) {
		switch {
		case key == "xrandr --query":
			return []byte("eDP-1 connected primary 1920x1080+0+0\nHDMI-1 connected 2560x1440+1920+0\n"), nil
		case name == "import" || name == "scrot" || name == "gnome-screenshot":
			return writeCapture(name, key, args, payload)
		}
		return nil, fmt.Errorf("unexpected command %q", key)
	})}
	id := "display-2"
	obs, err := f.driver().Observe(context.Background(), driver.ObserveRequest{DisplayID: &id})
	if err != nil {
		t.Fatal(err)
	}
	if obs.DisplayID != "display-2" {
		t.Fatalf("DisplayID = %q, want display-2", obs.DisplayID)
	}
}

func TestObservationExcludesInjectedText(t *testing.T) {
	secret := "s3cr3t-typed-text"
	f := &fake{fn: frontmostFn("code", "Code", "Editor", func(name, key string, args []string) ([]byte, error) {
		switch {
		case key == "xdotool type --clearmodifiers -- "+secret:
			return nil, nil
		case name == "import" || name == "scrot" || name == "gnome-screenshot":
			return writeCapture(name, key, args, []byte("PNG"))
		}
		return nil, fmt.Errorf("unexpected command %q", key)
	})}
	d := f.driver()
	action := domain.Action{
		Kind:      domain.KindType,
		Target:    domain.ActionTarget{App: "code"},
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

func TestTargetExists(t *testing.T) {
	cases := []struct {
		name string
		app  string
		want bool
	}{
		{"process name exact", "code", true},
		{"process name case-insensitive", "CODE", true},
		{"class match", "Code", true},
		{"class case-insensitive", "cOdE2", false},
		{"mismatch", "firefox", false},
		{"empty app", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			class := "Code"
			if tc.name == "class match" {
				class = "CodeClass"
			}
			f := &fake{fn: frontmostFn("code", class, "Editor", nil)}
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

func TestTargetExistsClassMatch(t *testing.T) {
	f := &fake{fn: frontmostFn("some-binary", "Code", "Editor", nil)}
	got, err := f.driver().TargetExists(context.Background(), domain.ActionTarget{App: "code"})
	if err != nil {
		t.Fatal(err)
	}
	if !got {
		t.Fatal("expected WM_CLASS match to succeed")
	}
}

func TestTargetExistsPropagatesFrontmostError(t *testing.T) {
	f := &fake{fn: func(name, key string, args []string) ([]byte, error) {
		return nil, cmdErr("xdotool", "Error: Cannot open display")
	}}
	_, err := f.driver().TargetExists(context.Background(), domain.ActionTarget{App: "code"})
	if !errors.Is(err, driver.ErrPermissionMissing) {
		t.Fatalf("err = %v, want ErrPermissionMissing", err)
	}
}

func TestInjectKinds(t *testing.T) {
	cases := []struct {
		name     string
		app      string
		class    string
		action   domain.Action
		wantCall call
		extra    func(name, key string, args []string) ([]byte, error)
	}{
		{
			name:  "click",
			app:   "code",
			class: "Code",
			action: domain.Action{
				Kind:      domain.KindClick,
				Target:    domain.ActionTarget{App: "code"},
				Arguments: map[string]string{"x": "100", "y": "200"},
			},
			wantCall: call{name: "xdotool", args: []string{"mousemove", "100", "200", "click", "1"}},
			extra:    func(string, string, []string) ([]byte, error) { return nil, nil },
		},
		{
			name:  "type",
			app:   "code",
			class: "Code",
			action: domain.Action{
				Kind:      domain.KindType,
				Target:    domain.ActionTarget{App: "code"},
				Arguments: map[string]string{"text": `hi "there" $(rm -rf /)`},
			},
			wantCall: call{name: "xdotool", args: []string{"type", "--clearmodifiers", "--", `hi "there" $(rm -rf /)`}},
			extra:    func(string, string, []string) ([]byte, error) { return nil, nil },
		},
		{
			name:  "key keysym",
			app:   "code",
			class: "Code",
			action: domain.Action{
				Kind:      domain.KindKeyPress,
				Target:    domain.ActionTarget{App: "code"},
				Arguments: map[string]string{"key": "Return"},
			},
			wantCall: call{name: "xdotool", args: []string{"key", "Return"}},
			extra:    func(string, string, []string) ([]byte, error) { return nil, nil },
		},
		{
			name:  "key chord",
			app:   "code",
			class: "Code",
			action: domain.Action{
				Kind:      domain.KindKeyPress,
				Target:    domain.ActionTarget{App: "code"},
				Arguments: map[string]string{"key": "ctrl+c"},
			},
			wantCall: call{name: "xdotool", args: []string{"key", "ctrl+c"}},
			extra:    func(string, string, []string) ([]byte, error) { return nil, nil },
		},
		{
			name:  "key keycode",
			app:   "code",
			class: "Code",
			action: domain.Action{
				Kind:      domain.KindKeyPress,
				Target:    domain.ActionTarget{App: "code"},
				Arguments: map[string]string{"keycode": "36"},
			},
			wantCall: call{name: "xdotool", args: []string{"key", "Return"}},
			extra:    func(string, string, []string) ([]byte, error) { return nil, nil },
		},
		{
			name:  "key key preferred over keycode",
			app:   "code",
			class: "Code",
			action: domain.Action{
				Kind:      domain.KindKeyPress,
				Target:    domain.ActionTarget{App: "code"},
				Arguments: map[string]string{"key": "Tab", "keycode": "36"},
			},
			wantCall: call{name: "xdotool", args: []string{"key", "Tab"}},
			extra:    func(string, string, []string) ([]byte, error) { return nil, nil },
		},
		{
			name:  "open app hyphenates id",
			app:   "Google Chrome",
			class: "google-chrome",
			action: domain.Action{
				Kind:   domain.KindOpenApp,
				Target: domain.ActionTarget{App: "Google Chrome"},
			},
			wantCall: call{name: "gtk-launch", args: []string{"google-chrome"}},
			extra:    func(string, string, []string) ([]byte, error) { return nil, nil },
		},
		{
			name:  "focus window",
			app:   "code",
			class: "Code",
			action: domain.Action{
				Kind:   domain.KindFocusWindow,
				Target: domain.ActionTarget{App: "code"},
			},
			wantCall: call{name: "wmctrl", args: []string{"-a", "code"}},
			extra:    func(string, string, []string) ([]byte, error) { return nil, nil },
		},
		{
			name:  "read screen",
			app:   "code",
			class: "Code",
			action: domain.Action{
				Kind:   domain.KindReadScreen,
				Target: domain.ActionTarget{App: "code"},
			},
			wantCall: call{}, // no command after target resolution
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{fn: frontmostFn(tc.app, tc.class, "Editor", tc.extra)}
			if err := f.driver().Inject(context.Background(), tc.action); err != nil {
				t.Fatal(err)
			}
			got := extraCalls(f)
			if tc.wantCall.name == "" {
				if len(got) != 0 {
					t.Fatalf("extra calls = %+v, want none", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("extra calls = %+v, want exactly one", got)
			}
			if got[0].name != tc.wantCall.name || !reflect.DeepEqual(got[0].args, tc.wantCall.args) {
				t.Fatalf("call = %s %v, want %s %v", got[0].name, got[0].args, tc.wantCall.name, tc.wantCall.args)
			}
		})
	}
}

func TestInjectOpenAppFallback(t *testing.T) {
	fn := frontmostFn("Google Chrome", "google-chrome", "Chrome", func(name, key string, args []string) ([]byte, error) {
		switch name {
		case "gtk-launch":
			return nil, cmdErr("gtk-launch", "No such application")
		case "xdg-open":
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected command %q", key)
	})
	f := &fake{fn: fn}
	action := domain.Action{Kind: domain.KindOpenApp, Target: domain.ActionTarget{App: "Google Chrome"}}
	if err := f.driver().Inject(context.Background(), action); err != nil {
		t.Fatal(err)
	}
	got := extraCalls(f)
	if len(got) != 2 {
		t.Fatalf("extra calls = %+v, want gtk-launch then xdg-open", got)
	}
	if got[0].name != "gtk-launch" || !reflect.DeepEqual(got[0].args, []string{"google-chrome"}) {
		t.Errorf("first call = %+v", got[0])
	}
	if got[1].name != "xdg-open" || !reflect.DeepEqual(got[1].args, []string{"google-chrome"}) {
		t.Errorf("fallback call = %+v", got[1])
	}
}

func TestInjectOpenAppBothFail(t *testing.T) {
	fn := frontmostFn("Google Chrome", "google-chrome", "Chrome", func(name, key string, args []string) ([]byte, error) {
		return nil, cmdErr(name, "boom")
	})
	f := &fake{fn: fn}
	action := domain.Action{Kind: domain.KindOpenApp, Target: domain.ActionTarget{App: "Google Chrome"}}
	if err := f.driver().Inject(context.Background(), action); !errors.Is(err, driver.ErrDriver) {
		t.Fatalf("err = %v, want ErrDriver", err)
	}
}

func TestInjectKeyCodeMapping(t *testing.T) {
	cases := []struct {
		arg    string
		want   string
		wantOK bool
	}{
		{"10", "1", true},
		{"19", "0", true},
		{"38", "a", true},
		{"46", "l", true},
		{"52", "z", true},
		{"58", "m", true},
		{"24", "q", true},
		{"36", "Return", true},
		{"23", "Tab", true},
		{"9", "Escape", true},
		{"65", "Space", true},
		{"22", "BackSpace", true},
		{"119", "Delete", true},
		{"111", "Up", true},
		{"116", "Down", true},
		{"113", "Left", true},
		{"114", "Right", true},
		{"110", "Home", true},
		{"115", "End", true},
		{"112", "Page_Up", true},
		{"117", "Page_Down", true},
		{"67", "F1", true},
		{"76", "F10", true},
		{"95", "F11", true},
		{"96", "F12", true},
		{"0", "", false},
		{"999", "", false},
	}
	for _, tc := range cases {
		code := 0
		fmt.Sscanf(tc.arg, "%d", &code)
		got, ok := keycodeToKeysym(code)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("keycodeToKeysym(%s) = %q, %v; want %q, %v", tc.arg, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestInjectKeyPressErrors(t *testing.T) {
	cases := []struct {
		name string
		args map[string]string
	}{
		{"missing", map[string]string{}},
		{"bad key with space", map[string]string{"key": "bad key"}},
		{"option injection key", map[string]string{"key": "-x"}},
		{"non numeric keycode", map[string]string{"keycode": "abc"}},
		{"negative keycode", map[string]string{"keycode": "-1"}},
		{"unmapped keycode", map[string]string{"keycode": "999"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{fn: frontmostFn("code", "Code", "Editor", nil)}
			action := domain.Action{Kind: domain.KindKeyPress, Target: domain.ActionTarget{App: "code"}, Arguments: tc.args}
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
		{"click missing y", domain.Action{Kind: domain.KindClick, Target: domain.ActionTarget{App: "code"}, Arguments: map[string]string{"x": "10"}}},
		{"click non-numeric x", domain.Action{Kind: domain.KindClick, Target: domain.ActionTarget{App: "code"}, Arguments: map[string]string{"x": "a", "y": "2"}}},
		{"type empty text", domain.Action{Kind: domain.KindType, Target: domain.ActionTarget{App: "code"}, Arguments: map[string]string{"text": ""}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{fn: frontmostFn("code", "Code", "Editor", nil)}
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
	f := &fake{fn: frontmostFn("code", "Code", "Editor", nil)}
	action := domain.Action{
		Kind:      domain.KindClick,
		Target:    domain.ActionTarget{App: "firefox"},
		Arguments: map[string]string{"x": "1", "y": "2"},
	}
	if err := f.driver().Inject(context.Background(), action); !errors.Is(err, driver.ErrTargetGone) {
		t.Fatalf("err = %v, want ErrTargetGone", err)
	}
	if got := extraCalls(f); len(got) != 0 {
		t.Fatalf("nothing may be injected when target is gone: %+v", got)
	}
	for _, c := range f.calls {
		if c.name != "xdotool" && c.name != "ps" {
			t.Fatalf("unexpected command before target refusal: %+v", c)
		}
	}
}

func TestInjectUnsupportedKinds(t *testing.T) {
	d := NewWithRunner(func(context.Context, string, []string) ([]byte, error) {
		t.Fatal("runner must not be called for unsupported kinds")
		return nil, nil
	})
	for _, kind := range []domain.ActionKind{domain.KindScroll, domain.KindRunShortcut} {
		err := d.Inject(context.Background(), domain.Action{Kind: kind, Target: domain.ActionTarget{App: "code"}})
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
		{"xdotool: Error: Cannot open display: :0", false, driver.ErrPermissionMissing},
		{"Permission denied", false, driver.ErrPermissionMissing},
		{"access denied for display", false, driver.ErrPermissionMissing},
		{"Unable to open display", false, driver.ErrPermissionMissing},
		{"Cannot connect to X server", false, driver.ErrPermissionMissing},
		{"X GetImage on root failed: BadWindow", false, driver.ErrTargetGone},
		{"no such window", false, driver.ErrTargetGone},
		{"something else entirely", false, driver.ErrDriver},
		{"", true, driver.ErrDriver},
	}
	for _, tc := range cases {
		err := classifyStderr("import", tc.stderr, tc.timedOut)
		if !errors.Is(err, tc.want) {
			t.Errorf("classifyStderr(%q, %v) = %v, want %v", tc.stderr, tc.timedOut, err, tc.want)
		}
	}
}

func TestRunErrorClassificationThroughRunner(t *testing.T) {
	f := &fake{fn: func(name, key string, args []string) ([]byte, error) {
		return nil, cmdErr("xdotool", "Error: Cannot open display: :0")
	}}
	_, err := f.driver().TargetExists(context.Background(), domain.ActionTarget{App: "code"})
	if !errors.Is(err, driver.ErrPermissionMissing) {
		t.Fatalf("err = %v, want ErrPermissionMissing", err)
	}
}

func TestAppID(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"Google Chrome", "google-chrome", false},
		{"Code", "code", false},
		{"my_app", "my-app", false},
		{"org.gnome.Terminal", "org.gnome.terminal", false},
		{"  Firefox  ", "firefox", false},
		{"", "", true},
		{"   ", "", true},
		{"-evil", "", true},
		{".hidden", "", true},
		{"../escape", "", true},
		{"a;b", "", true},
		{"a b;rm", "", true},
	}
	for _, tc := range cases {
		got, err := appID(tc.in)
		if tc.wantErr {
			if !errors.Is(err, driver.ErrDriver) {
				t.Errorf("appID(%q) err = %v, want ErrDriver", tc.in, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("appID(%q) err = %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("appID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidKeysym(t *testing.T) {
	for _, ok := range []string{"Return", "a", "ctrl+c", "F12", "XF86AudioPlay", "_x"} {
		if !validKeysym(ok) {
			t.Errorf("validKeysym(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "-x", "+", "a b", "a;b", "key\n"} {
		if validKeysym(bad) {
			t.Errorf("validKeysym(%q) = true, want false", bad)
		}
	}
}

func TestUnsupportedOnOtherGOOS(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("GOOS gate only applies on non-linux hosts")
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
	if _, err := d.TargetExists(context.Background(), domain.ActionTarget{App: "code"}); !errors.Is(err, driver.ErrUnsupported) {
		t.Errorf("TargetExists err = %v, want ErrUnsupported", err)
	}
	if _, err := d.RequestPermission(context.Background(), driver.PermissionAccessibility); !errors.Is(err, driver.ErrUnsupported) {
		t.Errorf("RequestPermission err = %v, want ErrUnsupported", err)
	}
}
