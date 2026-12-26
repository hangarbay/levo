// Package linux implements the driver.Driver boundary on Linux using system
// tools only (no cgo): xdotool for accessibility reads and input injection,
// wmctrl for window focus, xrandr for display enumeration, and an
// ImageMagick / scrot / gnome-screenshot capture chain. It mirrors the darwin
// driver's safety posture (fail closed when the target is not frontmost,
// observations carry only digests and a frontmost summary) and is equally
// experimental: it targets X11-era command line tools rather than a
// portal/Wayland-native backend. Everything runs locally.
//
// Linux has no TCC-style permission prompt, so RequestPermission cannot open
// a consent dialog; it re-probes the current state and returns it, letting
// the caller (and the desktop session's own policy) decide what to do. A
// missing screen-capture or X access permission shows up as
// driver.ErrPermissionMissing from the underlying tool's stderr.
package linux
