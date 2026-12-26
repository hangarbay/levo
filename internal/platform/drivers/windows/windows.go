package windows

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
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
	"unicode/utf16"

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

// Driver is the Windows driver. Use New or NewWithRunner.
type Driver struct {
	timeout time.Duration
	runner  cmdRunner
}

// New returns a Windows driver that shells out to powershell.exe with a 15
// second command timeout. The real runner is inert on other GOOS values: it
// returns driver.ErrUnsupported instead of executing anything.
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

// NewWithRunner returns a Windows driver using the injected command runner.
// It is the testability seam: the GOOS gate lives only in the default runner,
// so logic exercised through an injected runner is testable on any platform.
func NewWithRunner(r cmdRunner) *Driver {
	if r == nil {
		return New()
	}
	return &Driver{timeout: 15 * time.Second, runner: r}
}

func (d *Driver) supported() bool { return runtime.GOOS == "windows" }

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

// classifyStderr maps PowerShell stderr patterns onto driver sentinel errors.
func classifyStderr(name, stderr string, timedOut bool) error {
	msg := strings.ToLower(stderr)
	base := filepath.Base(name)
	detail := strings.TrimSpace(stderr)
	switch {
	case timedOut:
		return fmt.Errorf("%w: %s timed out", driver.ErrDriver, base)
	case strings.Contains(msg, "access is denied"),
		strings.Contains(msg, "access denied"),
		strings.Contains(msg, "unauthorizedaccessexception"),
		strings.Contains(msg, "permission denied"),
		strings.Contains(msg, "requested registry access is not allowed"):
		return fmt.Errorf("%w: %s: %s", driver.ErrPermissionMissing, base, detail)
	case strings.Contains(msg, "target-gone"),
		strings.Contains(msg, "no process is associated"),
		strings.Contains(msg, "cannot find a process"):
		return fmt.Errorf("%w: %s: %s", driver.ErrTargetGone, base, detail)
	case strings.Contains(msg, "display unavailable"):
		return fmt.Errorf("%w: %s: %s", driver.ErrDisplayUnavailable, base, detail)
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

// encodePS encodes a PowerShell script as base64 of its UTF-16LE code units,
// the form powershell.exe -EncodedCommand expects. Passing every script this
// way removes all command-line quoting problems for user-supplied text.
func encodePS(script string) string {
	units := utf16.Encode([]rune(script))
	buf := make([]byte, 2*len(units))
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[2*i:], u)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

// psArgs builds the powershell.exe argv for one script.
func psArgs(script string) []string {
	return []string{"-NoProfile", "-NonInteractive", "-EncodedCommand", encodePS(script)}
}

func (d *Driver) ps(ctx context.Context, script string) ([]byte, error) {
	return d.run(ctx, "powershell", psArgs(script)...)
}

// psQuote renders s as a PowerShell single-quoted string literal. Single
// quotes inside s are doubled; backslashes are literal in PowerShell.
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// escapeSendKeys escapes the SendKeys metacharacters {}[]()+^%~ by wrapping
// each in braces so user text is typed literally.
func escapeSendKeys(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '{', '}', '[', ']', '(', ')', '+', '^', '%', '~':
			b.WriteByte('{')
			b.WriteRune(r)
			b.WriteByte('}')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// keycodeToSendKeys maps Windows virtual-key codes onto SendKeys tokens.
// Letters map to lowercase literals and digits to literal digits.
func keycodeToSendKeys(code int) (string, bool) {
	switch {
	case code >= 48 && code <= 57:
		return string(rune('0' + code - 48)), true
	case code >= 65 && code <= 90:
		return string(rune('a' + code - 65)), true
	case code >= 112 && code <= 123: // VK_F1..VK_F12
		return "{F" + strconv.Itoa(code-111) + "}", true
	}
	named := map[int]string{
		8: "{BACKSPACE}", 9: "{TAB}", 13: "{ENTER}", 27: "{ESC}", 32: " ",
		33: "{PGUP}", 34: "{PGDN}", 35: "{END}", 36: "{HOME}",
		37: "{LEFT}", 38: "{UP}", 39: "{RIGHT}", 40: "{DOWN}", 46: "{DEL}",
	}
	s, ok := named[code]
	return s, ok
}

// psNativeTypes declares the user32 P/Invoke surface used by input and
// foreground-window scripts.
const psNativeTypes = `Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Text;
public static class LevoNative {
  [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
  [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint pid);
  [DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern int GetWindowText(IntPtr hWnd, StringBuilder text, int max);
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr hWnd);
  [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
  [DllImport("user32.dll")] public static extern void mouse_event(uint flags, uint dx, uint dy, uint data, UIntPtr extra);
}
'@
`

// frontmostScript prints the foreground process name and window title as JSON.
func frontmostScript() string {
	return psNativeTypes + `
$h = [LevoNative]::GetForegroundWindow()
[uint32]$procId = 0
[void][LevoNative]::GetWindowThreadProcessId($h, [ref]$procId)
$title = New-Object System.Text.StringBuilder 1024
[void][LevoNative]::GetWindowText($h, $title, 1024)
$name = ''
try { $name = (Get-Process -Id $procId -ErrorAction Stop).ProcessName } catch { }
@{ app = $name; title = $title.ToString() } | ConvertTo-Json -Compress
`
}

// displaysScript prints Screen.AllScreens as JSON (primary + bounds).
const displaysScript = `Add-Type -AssemblyName System.Windows.Forms
$items = @()
foreach ($s in [System.Windows.Forms.Screen]::AllScreens) {
  $b = $s.Bounds
  $items += [pscustomobject]@{ primary = [bool]$s.Primary; x = [int]$b.X; y = [int]$b.Y; w = [int]$b.Width; h = [int]$b.Height }
}
ConvertTo-Json -InputObject @($items) -Compress
`

// captureScript captures one screen (0-based index) to path as PNG.
func captureScript(path string, screenIndex int) string {
	return fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
$screens = [System.Windows.Forms.Screen]::AllScreens
$index = %d
if ($index -lt 0 -or $index -ge $screens.Length) { Write-Error 'display unavailable'; exit 1 }
$b = $screens[$index].Bounds
$bmp = New-Object System.Drawing.Bitmap $b.Width, $b.Height
$g = [System.Drawing.Graphics]::FromImage($bmp)
$g.CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size)
$bmp.Save(%s, [System.Drawing.Imaging.ImageFormat]::Png)
$g.Dispose()
$bmp.Dispose()
`, screenIndex, psQuote(path))
}

// clickScript moves the cursor to x,y and sends a left button down/up.
func clickScript(x, y int) string {
	return psNativeTypes + fmt.Sprintf(`
[void][LevoNative]::SetCursorPos(%d, %d)
[LevoNative]::mouse_event(0x0002, 0, 0, 0, [UIntPtr]::Zero)
[LevoNative]::mouse_event(0x0004, 0, 0, 0, [UIntPtr]::Zero)
`, x, y)
}

// sendKeysScript sends one SendKeys sequence.
func sendKeysScript(seq string) string {
	return fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms
[System.Windows.Forms.SendKeys]::SendWait(%s)
`, psQuote(seq))
}

// openAppScript launches an application via Start-Process.
func openAppScript(app string) string {
	return fmt.Sprintf(`Start-Process -FilePath %s -ErrorAction Stop
`, psQuote(app))
}

// focusScript activates a window by process name via WScript.Shell.
func focusScript(app string) string {
	return fmt.Sprintf(`$shell = New-Object -ComObject WScript.Shell
if (-not $shell.AppActivate(%s)) { Write-Error 'target-gone: AppActivate failed'; exit 1 }
`, psQuote(app))
}

type winFrontmost struct {
	App   string `json:"app"`
	Title string `json:"title"`
}

func parseFrontmost(raw []byte) (winFrontmost, error) {
	var f winFrontmost
	if err := json.Unmarshal(bytes.TrimSpace(raw), &f); err != nil {
		return winFrontmost{}, err
	}
	return f, nil
}

func (f winFrontmost) summary() string {
	var parts []string
	if s := strings.TrimSpace(f.App); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(f.Title); s != "" {
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}

func (d *Driver) frontmost(ctx context.Context) (winFrontmost, error) {
	out, err := d.ps(ctx, frontmostScript())
	if err != nil {
		return winFrontmost{}, err
	}
	return parseFrontmost(out)
}

type screenJSON struct {
	Primary bool `json:"primary"`
	X       int  `json:"x"`
	Y       int  `json:"y"`
	W       int  `json:"w"`
	H       int  `json:"h"`
}

// parseWindowsDisplays parses the JSON emitted by displaysScript. It accepts
// either a JSON array or a single object (Windows PowerShell unwraps a
// one-element array) and marks the primary screen active, or the first screen
// when none reports primary.
func parseWindowsDisplays(raw []byte) ([]domain.DisplayInfo, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("empty display list")
	}
	var items []screenJSON
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, err
		}
	} else {
		var one screenJSON
		if err := json.Unmarshal(trimmed, &one); err != nil {
			return nil, err
		}
		items = []screenJSON{one}
	}
	if len(items) == 0 {
		return nil, errors.New("no displays")
	}
	anyPrimary := false
	for _, it := range items {
		if it.Primary {
			anyPrimary = true
		}
	}
	out := make([]domain.DisplayInfo, 0, len(items))
	for i, it := range items {
		active := it.Primary
		if !anyPrimary && i == 0 {
			active = true
		}
		out = append(out, domain.DisplayInfo{
			DisplayID: fmt.Sprintf("display-%d", i+1),
			IsActive:  active,
			Bounds:    fmt.Sprintf("%d,%d,%d,%d", it.X, it.Y, it.W, it.H),
		})
	}
	return out, nil
}

// Displays enumerates screens via PowerShell Screen.AllScreens, falling back
// to a single assumed display-1 when the probe fails.
func (d *Driver) Displays(ctx context.Context) ([]domain.DisplayInfo, error) {
	out, err := d.ps(ctx, displaysScript)
	if err != nil {
		if errors.Is(err, driver.ErrUnsupported) {
			return nil, err
		}
		return fallbackDisplays(), nil
	}
	displays, perr := parseWindowsDisplays(out)
	if perr != nil {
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

// capture grabs one screen to path as PNG and returns its exact bytes.
func (d *Driver) capture(ctx context.Context, path string, screenIndex int) ([]byte, error) {
	_ = os.Remove(path)
	if _, err := d.ps(ctx, captureScript(path, screenIndex)); err != nil {
		if errors.Is(err, driver.ErrUnsupported) || errors.Is(err, driver.ErrPermissionMissing) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", driver.ErrCaptureUnavailable, err)
	}
	data, readErr := os.ReadFile(path)
	_ = os.Remove(path)
	if readErr != nil || len(data) == 0 {
		return nil, fmt.Errorf("%w: capture produced no image", driver.ErrCaptureUnavailable)
	}
	return data, nil
}

// Permissions probes screen recording (a tiny capture succeeds) and
// accessibility (the foreground-window query succeeds). Microphone is not
// probed in this driver phase and reports not-determined.
func (d *Driver) Permissions(ctx context.Context) (map[driver.Permission]driver.PermissionState, error) {
	state := map[driver.Permission]driver.PermissionState{
		driver.PermissionScreenRecording: driver.PermissionDenied,
		driver.PermissionAccessibility:   driver.PermissionDenied,
		driver.PermissionMicrophone:      driver.PermissionNotDetermined,
	}
	if _, err := d.frontmost(ctx); err == nil {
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
	if _, cerr := d.capture(ctx, path, 0); cerr == nil {
		state[driver.PermissionScreenRecording] = driver.PermissionGranted
	} else if errors.Is(cerr, driver.ErrUnsupported) {
		return nil, cerr
	}
	return state, nil
}

// RequestPermission re-probes and returns the current state. Windows has no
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

// Observe captures the chosen screen to a PNG, digests its exact bytes, and
// reads a frontmost window summary via user32. Region is accepted but not
// applied by this system-tool capture phase.
func (d *Driver) Observe(ctx context.Context, req driver.ObserveRequest) (driver.Observation, error) {
	display := "display-1"
	screenIndex := 0
	if req.DisplayID != nil && *req.DisplayID != "" {
		idx, err := d.resolveDisplay(ctx, *req.DisplayID)
		if err != nil {
			return driver.Observation{}, err
		}
		display = *req.DisplayID
		screenIndex = idx
	}
	tmp, err := os.CreateTemp("", "levo-shot-*.png")
	if err != nil {
		return driver.Observation{}, fmt.Errorf("%w: temp file: %v", driver.ErrDriver, err)
	}
	path := tmp.Name()
	tmp.Close()
	defer os.Remove(path)

	png, err := d.capture(ctx, path, screenIndex)
	if err != nil {
		return driver.Observation{}, err
	}
	summary := ""
	if f, ferr := d.frontmost(ctx); ferr == nil {
		summary = f.summary()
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

// matchApp compares the foreground process name to the target app
// case-insensitively, tolerating a trailing ".exe" on either side. Empty
// inputs never match (fail closed).
func matchApp(front, target string) bool {
	front = strings.TrimSpace(front)
	target = strings.TrimSpace(target)
	if front == "" || target == "" {
		return false
	}
	trim := func(s string) string {
		return strings.TrimSuffix(strings.ToLower(s), ".exe")
	}
	return strings.EqualFold(front, target) || trim(front) == trim(target)
}

// TargetExists checks that the foreground process matches the target app. An
// empty target app fails closed.
func (d *Driver) TargetExists(ctx context.Context, target domain.ActionTarget) (bool, error) {
	app := strings.TrimSpace(target.App)
	if app == "" {
		return false, nil
	}
	f, err := d.frontmost(ctx)
	if err != nil {
		return false, err
	}
	return matchApp(f.App, app), nil
}

func (d *Driver) keyPress(ctx context.Context, args map[string]string) error {
	if seq := args["key"]; strings.TrimSpace(seq) != "" {
		// Arguments["key"] is already a SendKeys sequence; pass it verbatim.
		_, err := d.ps(ctx, sendKeysScript(seq))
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
	seq, ok := keycodeToSendKeys(code)
	if !ok {
		return fmt.Errorf("%w: unmapped keycode %d", driver.ErrDriver, code)
	}
	_, err = d.ps(ctx, sendKeysScript(seq))
	return err
}

// Inject performs the action via PowerShell, never through a shell. It fails
// closed if the target is no longer foreground and validates every argument
// before running anything.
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
		_, err := d.ps(ctx, clickScript(x, y))
		return err
	case domain.KindType:
		text := action.Arguments["text"]
		if text == "" {
			return fmt.Errorf("%w: type requires text", driver.ErrDriver)
		}
		_, err := d.ps(ctx, sendKeysScript(escapeSendKeys(text)))
		return err
	case domain.KindKeyPress:
		return d.keyPress(ctx, action.Arguments)
	case domain.KindOpenApp:
		app := strings.TrimSpace(action.Target.App)
		if app == "" {
			return fmt.Errorf("%w: open requires target app", driver.ErrDriver)
		}
		_, err := d.ps(ctx, openAppScript(app))
		return err
	case domain.KindFocusWindow:
		app := strings.TrimSpace(action.Target.App)
		if app == "" {
			return fmt.Errorf("%w: focus requires target app", driver.ErrDriver)
		}
		_, err := d.ps(ctx, focusScript(app))
		return err
	case domain.KindReadScreen:
		return nil // read-only: the following observation is the effect
	default:
		return fmt.Errorf("%w: %s", driver.ErrUnsupported, action.Kind)
	}
}
