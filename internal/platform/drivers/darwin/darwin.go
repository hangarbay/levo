// Package darwin implements the driver.Driver boundary on macOS using system
// tools only (no cgo): screencapture(1) for screen capture, osascript(1) with
// System Events for accessibility reads and input, and `open` for launching
// apps. It is an experimental first driver: it is not a ScreenCaptureKit /
// AXUIElement / CGEvent implementation. Everything runs locally.
package darwin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

// Driver is the macOS driver. Use New.
type Driver struct {
	timeout time.Duration
}

// New returns a macOS driver with a 15 second command timeout.
func New() *Driver { return &Driver{timeout: 15 * time.Second} }

func (d *Driver) supported() bool { return runtime.GOOS == "darwin" }

func (d *Driver) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if !d.supported() {
		return nil, driver.ErrUnsupported
	}
	cctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.ToLower(stderr.String())
		switch {
		case strings.Contains(msg, "not allowed assistive access"), strings.Contains(msg, "-1719"), strings.Contains(msg, "1002"):
			return nil, driver.ErrPermissionMissing
		case errors.Is(cctx.Err(), context.DeadlineExceeded):
			return nil, fmt.Errorf("%w: timed out", driver.ErrDriver)
		default:
			return nil, fmt.Errorf("%w: %s: %s", driver.ErrDriver, filepath.Base(name), strings.TrimSpace(stderr.String()))
		}
	}
	return stdout.Bytes(), nil
}

func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %s", filepath.Base(name), strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// osa runs an AppleScript snippet.
func (d *Driver) osa(ctx context.Context, script string) (string, error) {
	out, err := d.run(ctx, "/usr/bin/osascript", "-e", script)
	return strings.TrimSpace(string(out)), err
}

// escapeAppleScriptString quotes s as an AppleScript string literal.
func escapeAppleScriptString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

// displayIndex maps "display-N" (N>=1) to the 1-based index screencapture -D
// expects. ok is false for unknown ids.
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

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func fallbackDisplays() []domain.DisplayInfo {
	return []domain.DisplayInfo{{DisplayID: "display-1", IsActive: true, Bounds: "0,0,0,0"}}
}

// parseDisplays parses the JSON emitted by the JXA display probe.
func parseDisplays(raw []byte) ([]domain.DisplayInfo, error) {
	var parsed []struct {
		ID     string `json:"id"`
		Active bool   `json:"active"`
		Bounds string `json:"bounds"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	out := make([]domain.DisplayInfo, 0, len(parsed))
	for _, p := range parsed {
		if p.ID == "" {
			continue
		}
		out = append(out, domain.DisplayInfo{DisplayID: p.ID, IsActive: p.Active, Bounds: p.Bounds})
	}
	if len(out) == 0 {
		return nil, errors.New("no displays")
	}
	return out, nil
}

const displaysJXA = `ObjC.import("AppKit"); var s=$.NSScreen.screens; var out=[]; for (var i=0;i<s.count;i++){var f=s.objectAtIndex(i).frame; out.push({id:"display-"+(i+1), active:i===0, bounds:[f.origin.x,f.origin.y,f.size.width,f.size.height].join(",")});} JSON.stringify(out);`

// Displays enumerates displays via NSScreen (JXA). It falls back to a single
// assumed main display if the probe is unavailable.
func (d *Driver) Displays(ctx context.Context) ([]domain.DisplayInfo, error) {
	if !d.supported() {
		return nil, driver.ErrUnsupported
	}
	out, err := runCommand(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", displaysJXA)
	if err != nil {
		return fallbackDisplays(), nil
	}
	displays, err := parseDisplays(out)
	if err != nil {
		return fallbackDisplays(), nil
	}
	return displays, nil
}

// Permissions probes screen recording and accessibility. Microphone is not
// probed in this driver phase and reports not-determined.
func (d *Driver) Permissions(ctx context.Context) (map[driver.Permission]driver.PermissionState, error) {
	if !d.supported() {
		return nil, driver.ErrUnsupported
	}
	state := map[driver.Permission]driver.PermissionState{
		driver.PermissionScreenRecording: driver.PermissionDenied,
		driver.PermissionAccessibility:   driver.PermissionDenied,
		driver.PermissionMicrophone:      driver.PermissionNotDetermined,
	}
	// Accessibility: a System Events query succeeds only when allowed.
	if _, err := d.osa(ctx, `tell application "System Events" to get name of first application process whose frontmost is true`); err == nil {
		state[driver.PermissionAccessibility] = driver.PermissionGranted
	}
	// Screen recording: a tiny capture to a temp file succeeds only when allowed.
	if tmp, err := os.CreateTemp("", "levo-perm-*.png"); err == nil {
		path := tmp.Name()
		tmp.Close()
		defer os.Remove(path)
		if _, err := d.run(ctx, "/usr/sbin/screencapture", "-x", "-t", "png", path); err == nil {
			if info, statErr := os.Stat(path); statErr == nil && info.Size() > 0 {
				state[driver.PermissionScreenRecording] = driver.PermissionGranted
			}
		}
	}
	return state, nil
}

const (
	paneScreenRecording = "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
	paneAccessibility   = "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
	paneMicrophone      = "x-apple.systempreferences:com.apple.preference.security?Privacy_Microphone"
)

// RequestPermission opens the matching Privacy & Security settings pane and
// re-reports the current state.
func (d *Driver) RequestPermission(ctx context.Context, p driver.Permission) (driver.PermissionState, error) {
	if !d.supported() {
		return driver.PermissionUnsupported, driver.ErrUnsupported
	}
	var pane string
	switch p {
	case driver.PermissionScreenRecording:
		pane = paneScreenRecording
	case driver.PermissionAccessibility:
		pane = paneAccessibility
	case driver.PermissionMicrophone:
		pane = paneMicrophone
	default:
		return driver.PermissionUnsupported, driver.ErrUnsupported
	}
	_ = exec.CommandContext(ctx, "/usr/bin/open", pane).Run()
	states, err := d.Permissions(ctx)
	if err != nil {
		return driver.PermissionNotDetermined, err
	}
	return states[p], nil
}

// Observe captures the display to a PNG, digests its bytes, and reads a
// frontmost-process accessibility summary from System Events.
func (d *Driver) Observe(ctx context.Context, req driver.ObserveRequest) (driver.Observation, error) {
	if !d.supported() {
		return driver.Observation{}, driver.ErrUnsupported
	}
	tmp, err := os.CreateTemp("", "levo-shot-*.png")
	if err != nil {
		return driver.Observation{}, fmt.Errorf("%w: temp file", driver.ErrDriver)
	}
	path := tmp.Name()
	tmp.Close()
	defer os.Remove(path)

	args := []string{"-x", "-t", "png"}
	display := "display-1"
	if req.DisplayID != nil && *req.DisplayID != "" {
		idx, ok := displayIndex(*req.DisplayID)
		if !ok {
			return driver.Observation{}, driver.ErrDisplayUnavailable
		}
		display = *req.DisplayID
		args = append(args, "-D", strconv.Itoa(idx))
	}
	if req.Region != nil && *req.Region != "" {
		args = append(args, "-R", *req.Region)
	}
	args = append(args, path)
	if _, err := d.run(ctx, "/usr/sbin/screencapture", args...); err != nil {
		return driver.Observation{}, fmt.Errorf("%w: screencapture: %v", driver.ErrCaptureUnavailable, err)
	}
	png, err := os.ReadFile(path)
	if err != nil || len(png) == 0 {
		return driver.Observation{}, driver.ErrCaptureUnavailable
	}
	axDump, axErr := d.osa(ctx, `tell application "System Events" to tell (first application process whose frontmost is true) to get {name, name of every window}`)
	if axErr != nil {
		// Accessibility is optional for a screen-only observation; the digest
		// reflects the empty AX text so drift binding stays deterministic.
		axDump = ""
	}
	now := time.Now().UTC()
	obs := driver.Observation{
		Digest: domain.Observation{
			CapturedAt:   now.Unix(),
			ScreenDigest: sha256Hex(png),
			AXDigest:     sha256Hex([]byte(axDump)),
		},
		DisplayID: display,
		HighRes:   req.HighRes,
	}
	if req.IncludeImage && len(png) > 0 {
		obs.Image = png
		obs.ImageMIME = "image/png"
	}
	if axDump != "" {
		obs.Fields = []driver.Field{{Path: "/frontmost", Role: "ax-summary", Value: axDump}}
	}
	return obs, nil
}

var supportedKinds = map[domain.ActionKind]bool{
	domain.KindClick: true, domain.KindType: true, domain.KindKeyPress: true,
	domain.KindOpenApp: true, domain.KindFocusWindow: true, domain.KindReadScreen: true,
}

// Supports reports which action kinds this driver can perform.
func (d *Driver) Supports(kind domain.ActionKind) bool { return supportedKinds[kind] }

// TargetExists checks that the frontmost application matches the target app
// (for input actions) or that the app process exists (FocusWindow).
func (d *Driver) TargetExists(ctx context.Context, target domain.ActionTarget) (bool, error) {
	if !d.supported() {
		return false, driver.ErrUnsupported
	}
	if target.App == "" {
		return false, nil
	}
	switch {
	case strings.EqualFold(target.App, "Finder"):
		// Finder may be frontmost or not; resolving its UI is out of scope.
		return true, nil
	}
	out, err := d.osa(ctx, `tell application "System Events" to get name of first application process whose frontmost is true`)
	if err != nil {
		return false, err
	}
	if strings.EqualFold(strings.TrimSpace(out), target.App) {
		return true, nil
	}
	// Not frontmost: the target is not the app the user was looking at, which
	// the token bound to. Fail closed.
	return false, nil
}

// Inject performs the action via System Events. Coordinates for Click come in
// Arguments["x"], Arguments["y"]; text for Type in Arguments["text"]; key code
// for KeyPress in Arguments["keycode"].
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
		_, err := d.osa(ctx, fmt.Sprintf(`tell application "System Events" to click at {%d, %d}`, x, y))
		return err
	case domain.KindType:
		text := action.Arguments["text"]
		if text == "" {
			return fmt.Errorf("%w: type requires text", driver.ErrDriver)
		}
		_, err := d.osa(ctx, "tell application \"System Events\" to keystroke "+escapeAppleScriptString(text))
		return err
	case domain.KindKeyPress:
		code, err := strconv.Atoi(action.Arguments["keycode"])
		if err != nil || code < 0 {
			return fmt.Errorf("%w: keypress requires a numeric keycode", driver.ErrDriver)
		}
		_, err = d.osa(ctx, fmt.Sprintf(`tell application "System Events" to key code %d`, code))
		return err
	case domain.KindOpenApp:
		if _, err := d.run(ctx, "/usr/bin/open", "-a", action.Target.App); err != nil {
			return err
		}
		return nil
	case domain.KindFocusWindow:
		_, err := d.osa(ctx, "tell application \"System Events\" to set frontmost of application process "+escapeAppleScriptString(action.Target.App)+" to true")
		return err
	case domain.KindReadScreen:
		return nil // read-only: the following observation is the effect
	default:
		return fmt.Errorf("%w: %s", driver.ErrUnsupported, action.Kind)
	}
}
