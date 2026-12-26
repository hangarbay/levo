package linux

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/driver"
)

// cmdRunner runs one system command and returns its stdout. The real runner
// wraps failures in *commandError so classifyStderr can map stderr patterns
// onto driver sentinel errors; tests inject a scripted runner.
type cmdRunner func(ctx context.Context, name string, args []string) ([]byte, error)

type commandError struct {
	name   string
	stderr string
	err    error
}

func (e *commandError) Error() string {
	return fmt.Sprintf("%s: %s", filepath.Base(e.name), strings.TrimSpace(e.stderr))
}

func (e *commandError) Unwrap() error { return e.err }

// Driver is the Linux driver. Use New or NewWithRunner.
type Driver struct {
	timeout time.Duration
	runner  cmdRunner
}

// New returns a Linux driver that shells out to system tools with a 15 second
// command timeout. The real runner is inert on other GOOS values: it returns
// driver.ErrUnsupported instead of executing anything.
func New() *Driver {
	d := &Driver{timeout: 15 * time.Second}
	d.runner = func(ctx context.Context, name string, args []string) ([]byte, error) {
		if !d.supported() {
			return nil, driver.ErrUnsupported
		}
		cmd := exec.CommandContext(ctx, name, args...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return nil, &commandError{name: name, stderr: stderr.String(), err: err}
		}
		return stdout.Bytes(), nil
	}
	return d
}

// NewWithRunner returns a Linux driver using the injected command runner. It
// is the testability seam: the GOOS gate lives only in the default runner, so
// logic exercised through an injected runner is testable on any platform.
func NewWithRunner(r cmdRunner) *Driver {
	if r == nil {
		return New()
	}
	return &Driver{timeout: 15 * time.Second, runner: r}
}

func (d *Driver) supported() bool { return runtime.GOOS == "linux" }

func (d *Driver) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	out, err := d.runner(cctx, name, args)
	if err != nil {
		return nil, classifyCommandError(name, err, cctx.Err())
	}
	return out, nil
}

// classifyCommandError turns a runner error into a driver sentinel error. It
// is pure with respect to the command context's error, so tests can drive it
// through the fake runner.
func classifyCommandError(name string, err error, ctxErr error) error {
	var ce *commandError
	if errors.As(err, &ce) {
		return classifyStderr(ce.name, ce.stderr, errors.Is(ctxErr, context.DeadlineExceeded))
	}
	switch {
	case errors.Is(err, driver.ErrUnsupported),
		errors.Is(err, driver.ErrPermissionMissing),
		errors.Is(err, driver.ErrCaptureUnavailable),
		errors.Is(err, driver.ErrDisplayUnavailable),
		errors.Is(err, driver.ErrTargetGone),
		errors.Is(err, driver.ErrDriver):
		return err
	case errors.Is(ctxErr, context.DeadlineExceeded):
		return fmt.Errorf("%w: %s timed out", driver.ErrDriver, filepath.Base(name))
	default:
		return fmt.Errorf("%w: %s: %v", driver.ErrDriver, filepath.Base(name), err)
	}
}

// classifyStderr maps tool stderr patterns onto driver sentinel errors.
func classifyStderr(name, stderr string, timedOut bool) error {
	msg := strings.ToLower(stderr)
	base := filepath.Base(name)
	detail := strings.TrimSpace(stderr)
	switch {
	case timedOut:
		return fmt.Errorf("%w: %s timed out", driver.ErrDriver, base)
	case strings.Contains(msg, "permission denied"),
		strings.Contains(msg, "access denied"),
		strings.Contains(msg, "not authorized"),
		strings.Contains(msg, "authorization required"),
		strings.Contains(msg, "cannot open display"),
		strings.Contains(msg, "unable to open display"),
		strings.Contains(msg, "cannot connect to x server"):
		return fmt.Errorf("%w: %s: %s", driver.ErrPermissionMissing, base, detail)
	case strings.Contains(msg, "no such window"),
		strings.Contains(msg, "invalid window"),
		strings.Contains(msg, "badwindow"):
		return fmt.Errorf("%w: %s: %s", driver.ErrTargetGone, base, detail)
	default:
		return fmt.Errorf("%w: %s: %s", driver.ErrDriver, base, detail)
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func fallbackDisplays() []domain.DisplayInfo {
	return []domain.DisplayInfo{{DisplayID: "display-1", IsActive: true, Bounds: "0,0,0,0"}}
}

// displayIndex maps "display-N" (N>=1) to a 1-based index. ok is false for
// unknown or malformed ids.
func displayIndex(id string) (int, bool) {
	if !strings.HasPrefix(id, "display-") {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(id, "display-"))
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

// parseGeometry parses a WxH+X+Y xrandr geometry token.
func parseGeometry(tok string) (w, h, x, y int, ok bool) {
	xIdx := strings.IndexByte(tok, '+')
	if xIdx < 0 {
		return 0, 0, 0, 0, false
	}
	rest := tok[xIdx+1:]
	yIdx := strings.IndexByte(rest, '+')
	if yIdx < 0 {
		return 0, 0, 0, 0, false
	}
	wPart, hPart, found := strings.Cut(tok[:xIdx], "x")
	if !found {
		return 0, 0, 0, 0, false
	}
	var errs [4]error
	w, errs[0] = strconv.Atoi(wPart)
	h, errs[1] = strconv.Atoi(hPart)
	x, errs[2] = strconv.Atoi(rest[:yIdx])
	y, errs[3] = strconv.Atoi(rest[yIdx+1:])
	for _, err := range errs {
		if err != nil {
			return 0, 0, 0, 0, false
		}
	}
	return w, h, x, y, true
}

// parseXrandr parses `xrandr --query` output. Lines look like
// "DP-1 connected primary 1920x1080+0+0 ...". Disconnected outputs are
// skipped; the primary output is active, or the first connected output when
// none is marked primary. Returns nil when nothing parses (caller falls back).
func parseXrandr(raw []byte) []domain.DisplayInfo {
	type candidate struct {
		bounds  string
		primary bool
	}
	var cands []candidate
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[1] != "connected" {
			continue
		}
		primary := false
		bounds := ""
		for _, f := range fields[2:] {
			if f == "primary" {
				primary = true
				continue
			}
			if w, h, x, y, ok := parseGeometry(f); ok {
				bounds = fmt.Sprintf("%d,%d,%d,%d", x, y, w, h)
				break
			}
		}
		if bounds == "" {
			continue
		}
		cands = append(cands, candidate{bounds: bounds, primary: primary})
	}
	if len(cands) == 0 {
		return nil
	}
	anyPrimary := false
	for _, c := range cands {
		if c.primary {
			anyPrimary = true
		}
	}
	out := make([]domain.DisplayInfo, 0, len(cands))
	for i, c := range cands {
		active := c.primary
		if !anyPrimary && i == 0 {
			active = true
		}
		out = append(out, domain.DisplayInfo{
			DisplayID: fmt.Sprintf("display-%d", i+1),
			IsActive:  active,
			Bounds:    c.bounds,
		})
	}
	return out
}

// Displays enumerates connected outputs via xrandr, falling back to a single
// assumed display-1 when the probe fails or yields nothing usable.
func (d *Driver) Displays(ctx context.Context) ([]domain.DisplayInfo, error) {
	out, err := d.run(ctx, "xrandr", "--query")
	if err != nil {
		if errors.Is(err, driver.ErrUnsupported) {
			return nil, err
		}
		return fallbackDisplays(), nil
	}
	displays := parseXrandr(out)
	if len(displays) == 0 {
		return fallbackDisplays(), nil
	}
	return displays, nil
}

// resolveDisplay validates that id is a known display and returns its 0-based
// index. Unknown ids fail closed with ErrDisplayUnavailable.
func (d *Driver) resolveDisplay(ctx context.Context, id string) (int, error) {
	if _, ok := displayIndex(id); !ok {
		return 0, driver.ErrDisplayUnavailable
	}
	displays, err := d.Displays(ctx)
	if err != nil {
		return 0, err
	}
	for i, disp := range displays {
		if disp.DisplayID == id {
			return i, nil
		}
	}
	return 0, driver.ErrDisplayUnavailable
}

// capture tries the screenshot tool chain in order: ImageMagick import, then
// scrot, then gnome-screenshot. path is written by whichever tool succeeds and
// its exact bytes are returned.
func (d *Driver) capture(ctx context.Context, path string) ([]byte, error) {
	tools := []struct {
		name string
		args []string
	}{
		{"import", []string{"-window", "root", path}},
		{"scrot", []string{path}},
		{"gnome-screenshot", []string{"-f", path}},
	}
	var lastErr, permErr error
	for _, t := range tools {
		_ = os.Remove(path)
		if _, err := d.run(ctx, t.name, t.args...); err != nil {
			if errors.Is(err, driver.ErrUnsupported) {
				return nil, err
			}
			if errors.Is(err, driver.ErrPermissionMissing) && permErr == nil {
				permErr = err
			}
			lastErr = err
			continue
		}
		data, readErr := os.ReadFile(path)
		_ = os.Remove(path)
		if readErr == nil && len(data) > 0 {
			return data, nil
		}
		lastErr = fmt.Errorf("%w: %s produced no image", driver.ErrCaptureUnavailable, t.name)
	}
	if permErr != nil {
		return nil, permErr
	}
	if lastErr == nil {
		lastErr = driver.ErrCaptureUnavailable
	}
	return nil, fmt.Errorf("%w: %v", driver.ErrCaptureUnavailable, lastErr)
}

// frontmostInfo is a summary of the active window: process name, WM_CLASS
// class, and window title. It never contains keystrokes or clipboard content.
type frontmostInfo struct {
	App   string
	Class string
	Title string
}

func (d *Driver) frontmost(ctx context.Context) (frontmostInfo, error) {
	var info frontmostInfo
	titleOut, err := d.run(ctx, "xdotool", "getactivewindow", "getwindowname")
	if err != nil {
		return info, err
	}
	info.Title = strings.TrimSpace(string(titleOut))
	if pidOut, pidErr := d.run(ctx, "xdotool", "getactivewindow", "getwindowpid"); pidErr == nil {
		pid := strings.TrimSpace(string(pidOut))
		if pid != "" {
			if psOut, psErr := d.run(ctx, "ps", "-o", "comm=", "-p", pid); psErr == nil {
				info.App = filepath.Base(strings.TrimSpace(string(psOut)))
			}
		}
	}
	if classOut, classErr := d.run(ctx, "xdotool", "getactivewindow", "getwindowclassname"); classErr == nil {
		info.Class = strings.TrimSpace(string(classOut))
	}
	return info, nil
}

func (f frontmostInfo) summary() string {
	var parts []string
	for _, p := range []string{f.App, f.Class, f.Title} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}

// matches reports whether the frontmost window's process name or window class
// matches app case-insensitively. Empty app never matches (fail closed).
func (f frontmostInfo) matches(app string) bool {
	app = strings.TrimSpace(app)
	if app == "" {
		return false
	}
	return strings.EqualFold(f.App, app) ||
		strings.EqualFold(f.Class, app) ||
		strings.EqualFold(strings.TrimSuffix(f.App, ".exe"), app)
}

// Permissions probes screen recording (a tiny capture succeeds) and
// accessibility (an xdotool window-name query succeeds). Microphone is not
// probed in this driver phase and reports not-determined.
func (d *Driver) Permissions(ctx context.Context) (map[driver.Permission]driver.PermissionState, error) {
	state := map[driver.Permission]driver.PermissionState{
		driver.PermissionScreenRecording: driver.PermissionDenied,
		driver.PermissionAccessibility:   driver.PermissionDenied,
		driver.PermissionMicrophone:      driver.PermissionNotDetermined,
	}
	if _, err := d.run(ctx, "xdotool", "getactivewindow", "getwindowname"); err == nil {
		state[driver.PermissionAccessibility] = driver.PermissionGranted
	} else if errors.Is(err, driver.ErrUnsupported) {
		return nil, err
	}
	tmp, err := os.CreateTemp("", "levo-perm-*.png")
	if err != nil {
		return nil, fmt.Errorf("%w: temp file: %v", driver.ErrDriver, err)
	}
	path := tmp.Name()
	tmp.Close()
	defer os.Remove(path)
	if _, cerr := d.capture(ctx, path); cerr == nil {
		state[driver.PermissionScreenRecording] = driver.PermissionGranted
	} else if errors.Is(cerr, driver.ErrUnsupported) {
		return nil, cerr
	}
	return state, nil
}

// RequestPermission re-probes and returns the current state. Linux has no
// TCC-style consent prompt, so there is nothing to open; see doc.go.
func (d *Driver) RequestPermission(ctx context.Context, p driver.Permission) (driver.PermissionState, error) {
	switch p {
	case driver.PermissionScreenRecording, driver.PermissionAccessibility, driver.PermissionMicrophone:
	default:
		return driver.PermissionUnsupported, fmt.Errorf("%w: permission %q", driver.ErrUnsupported, p)
	}
	states, err := d.Permissions(ctx)
	if err != nil {
		return driver.PermissionNotDetermined, err
	}
	return states[p], nil
}

// Observe captures the chosen display to a PNG, digests its exact bytes, and
// reads a frontmost window summary via xdotool. Region is accepted but not
// applied by this system-tool capture phase.
func (d *Driver) Observe(ctx context.Context, req driver.ObserveRequest) (driver.Observation, error) {
	display := "display-1"
	if req.DisplayID != nil && *req.DisplayID != "" {
		if _, err := d.resolveDisplay(ctx, *req.DisplayID); err != nil {
			return driver.Observation{}, err
		}
		display = *req.DisplayID
	}
	tmp, err := os.CreateTemp("", "levo-shot-*.png")
	if err != nil {
		return driver.Observation{}, fmt.Errorf("%w: temp file: %v", driver.ErrDriver, err)
	}
	path := tmp.Name()
	tmp.Close()
	defer os.Remove(path)

	png, err := d.capture(ctx, path)
	if err != nil {
		return driver.Observation{}, err
	}
	summary := ""
	if info, ferr := d.frontmost(ctx); ferr == nil {
		summary = info.summary()
	}
	now := time.Now().UTC()
	obs := driver.Observation{
		Digest: domain.Observation{
			CapturedAt:   now.Unix(),
			ScreenDigest: sha256Hex(png),
			AXDigest:     sha256Hex([]byte(summary)),
		},
		DisplayID: display,
		HighRes:   req.HighRes,
	}
	if req.IncludeImage && len(png) > 0 {
		obs.Image = png
		obs.ImageMIME = "image/png"
	}
	if summary != "" {
		obs.Fields = []driver.Field{{Path: "/frontmost", Role: "ax-summary", Value: summary}}
	}
	return obs, nil
}

var supportedKinds = map[domain.ActionKind]bool{
	domain.KindClick: true, domain.KindType: true, domain.KindKeyPress: true,
	domain.KindOpenApp: true, domain.KindFocusWindow: true, domain.KindReadScreen: true,
}

// Supports reports which action kinds this driver can perform. Scroll and
// RunShortcut are not supported in this driver phase.
func (d *Driver) Supports(kind domain.ActionKind) bool { return supportedKinds[kind] }

// TargetExists checks that the frontmost window's process or class matches
// the target app. An empty target app fails closed.
func (d *Driver) TargetExists(ctx context.Context, target domain.ActionTarget) (bool, error) {
	if strings.TrimSpace(target.App) == "" {
		return false, nil
	}
	info, err := d.frontmost(ctx)
	if err != nil {
		return false, err
	}
	return info.matches(target.App), nil
}

// validKeysym accepts an X11 keysym (or xdotool chord like "ctrl+c") as long
// as it cannot be read as a command-line option. It allows letters, digits,
// '_' and '+', and requires the first rune to be a letter, digit, or '_'.
func validKeysym(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
		case r == '+' && i > 0:
		default:
			return false
		}
	}
	return true
}

// keycodeKeysyms maps common X11 keycodes (evdev code + 8) onto keysyms.
// The X11 default layout is not alphabetical (a=38, b=56, c=54, ...), so the
// table is explicit.
var keycodeKeysyms = map[int]string{
	10: "1", 11: "2", 12: "3", 13: "4", 14: "5", 15: "6", 16: "7", 17: "8", 18: "9", 19: "0",
	24: "q", 25: "w", 26: "e", 27: "r", 28: "t", 29: "y", 30: "u", 31: "i", 32: "o", 33: "p",
	38: "a", 39: "s", 40: "d", 41: "f", 42: "g", 43: "h", 44: "j", 45: "k", 46: "l",
	52: "z", 53: "x", 54: "c", 55: "v", 56: "b", 57: "n", 58: "m",
	9: "Escape", 22: "BackSpace", 23: "Tab", 36: "Return", 65: "Space",
	110: "Home", 111: "Up", 112: "Page_Up", 113: "Left", 114: "Right",
	115: "End", 116: "Down", 117: "Page_Down", 119: "Delete",
	67: "F1", 68: "F2", 69: "F3", 70: "F4", 71: "F5", 72: "F6", 73: "F7", 74: "F8", 75: "F9", 76: "F10",
	95: "F11", 96: "F12",
}

// keycodeToKeysym maps a common X11 keycode to its keysym name.
func keycodeToKeysym(code int) (string, bool) {
	s, ok := keycodeKeysyms[code]
	return s, ok
}

// appID normalizes a target app name into a desktop application id for
// gtk-launch: lowercased with whitespace and underscores turned into hyphens.
// It rejects names that would be options, paths, or contain shell-significant
// characters.
func appID(app string) (string, error) {
	lower := strings.ToLower(strings.TrimSpace(app))
	if lower == "" {
		return "", fmt.Errorf("%w: open requires target app", driver.ErrDriver)
	}
	if strings.HasPrefix(lower, "-") || strings.HasPrefix(lower, ".") {
		return "", fmt.Errorf("%w: invalid app id %q", driver.ErrDriver, app)
	}
	var b strings.Builder
	for _, r := range lower {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '+', r == '-':
			b.WriteRune(r)
		case r == ' ', r == '_', r == '\t':
			b.WriteByte('-')
		default:
			return "", fmt.Errorf("%w: invalid app id %q", driver.ErrDriver, app)
		}
	}
	id := strings.Trim(b.String(), "-")
	if id == "" {
		return "", fmt.Errorf("%w: invalid app id %q", driver.ErrDriver, app)
	}
	return id, nil
}

func (d *Driver) keyPress(ctx context.Context, args map[string]string) error {
	if key := strings.TrimSpace(args["key"]); key != "" {
		if !validKeysym(key) {
			return fmt.Errorf("%w: invalid keysym %q", driver.ErrDriver, key)
		}
		_, err := d.run(ctx, "xdotool", "key", key)
		return err
	}
	raw, ok := args["keycode"]
	if !ok || strings.TrimSpace(raw) == "" {
		return fmt.Errorf("%w: keypress requires key or keycode", driver.ErrDriver)
	}
	code, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || code < 0 {
		return fmt.Errorf("%w: keypress requires a numeric keycode", driver.ErrDriver)
	}
	keysym, ok := keycodeToKeysym(code)
	if !ok {
		return fmt.Errorf("%w: unmapped keycode %d", driver.ErrDriver, code)
	}
	_, err = d.run(ctx, "xdotool", "key", keysym)
	return err
}

// Inject performs the action via xdotool / wmctrl / gtk-launch, never through
// a shell. It fails closed if the target is no longer frontmost and validates
// every argument before running anything.
func (d *Driver) Inject(ctx context.Context, action domain.Action) error {
	if !d.Supports(action.Kind) {
		return fmt.Errorf("%w: %s", driver.ErrUnsupported, action.Kind)
	}
	exists, err := d.TargetExists(ctx, action.Target)
	if err != nil {
		return err
	}
	if !exists {
		return driver.ErrTargetGone
	}
	switch action.Kind {
	case domain.KindClick:
		x, errX := strconv.Atoi(action.Arguments["x"])
		y, errY := strconv.Atoi(action.Arguments["y"])
		if errX != nil || errY != nil {
			return fmt.Errorf("%w: click requires numeric x and y", driver.ErrDriver)
		}
		_, err := d.run(ctx, "xdotool", "mousemove", strconv.Itoa(x), strconv.Itoa(y), "click", "1")
		return err
	case domain.KindType:
		text := action.Arguments["text"]
		if text == "" {
			return fmt.Errorf("%w: type requires text", driver.ErrDriver)
		}
		// Text is a single argv element after "--"; never routed through a shell.
		_, err := d.run(ctx, "xdotool", "type", "--clearmodifiers", "--", text)
		return err
	case domain.KindKeyPress:
		return d.keyPress(ctx, action.Arguments)
	case domain.KindOpenApp:
		id, err := appID(action.Target.App)
		if err != nil {
			return err
		}
		if _, err := d.run(ctx, "gtk-launch", id); err == nil {
			return nil
		} else if errors.Is(err, driver.ErrUnsupported) {
			return err
		}
		// Fallback is a direct exec of xdg-open; no shell is ever invoked.
		_, err = d.run(ctx, "xdg-open", id)
		return err
	case domain.KindFocusWindow:
		app := strings.TrimSpace(action.Target.App)
		if app == "" {
			return fmt.Errorf("%w: focus requires target app", driver.ErrDriver)
		}
		_, err := d.run(ctx, "wmctrl", "-a", app)
		return err
	case domain.KindReadScreen:
		return nil // read-only: the following observation is the effect
	default:
		return fmt.Errorf("%w: %s", driver.ErrUnsupported, action.Kind)
	}
}
