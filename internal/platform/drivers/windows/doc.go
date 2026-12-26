// Package windows implements the driver.Driver boundary on Windows using
// system tools only (no cgo): powershell.exe scripts (System.Windows.Forms /
// System.Drawing for capture, user32 P/Invoke for foreground-window
// identification and input, WScript.Shell AppActivate and Start-Process for
// focus and launch). Scripts are passed via -EncodedCommand (base64 UTF-16LE)
// so user-supplied text never touches command-line quoting, and text is
// injected as a SendKeys sequence with SendKeys metacharacters escaped. It
// mirrors the darwin driver's safety posture (fail closed when the target is
// not frontmost, observations carry only digests and a frontmost summary) and
// is experimental. Everything runs locally.
//
// Windows has no TCC-style permission prompt, so RequestPermission cannot
// open a consent dialog; it re-probes the current state and returns it. A
// denied capture or input permission surfaces from PowerShell as
// driver.ErrPermissionMissing through stderr classification.
package windows
