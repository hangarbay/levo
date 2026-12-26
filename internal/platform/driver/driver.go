// Package driver defines the OS driver boundary used by the platform
// services (max-display, inspection, overlay) and by the action executor.
// Concrete implementations live in internal/platform/drivers/<os>; tests use
// the scripted fake in internal/testkit/fakedriver.
package driver

import (
	"context"
	"errors"

	"github.com/hangarbay/levo/internal/domain"
)

var (
	// ErrTargetGone is returned when an action's target no longer exists.
	ErrTargetGone = errors.New("driver: target no longer exists")
	// ErrUnsupported is returned for an action kind the driver cannot perform.
	ErrUnsupported = errors.New("driver: unsupported action kind")
	// ErrPermissionMissing is returned when an OS permission is not granted.
	ErrPermissionMissing = errors.New("driver: permission missing")
	// ErrCaptureUnavailable is returned when an observation cannot be captured.
	ErrCaptureUnavailable = errors.New("driver: capture unavailable")
	// ErrDisplayUnavailable is returned when a named display is absent.
	ErrDisplayUnavailable = errors.New("driver: display unavailable")
	// ErrDriver is returned for other driver failures.
	ErrDriver = errors.New("driver: failure")
)

// Permission names an OS permission.
type Permission string

const (
	PermissionScreenRecording Permission = "screen-recording"
	PermissionAccessibility   Permission = "accessibility"
	PermissionMicrophone      Permission = "microphone"
)

// PermissionState is the state of one OS permission.
type PermissionState string

const (
	PermissionGranted       PermissionState = "granted"
	PermissionDenied        PermissionState = "denied"
	PermissionNotDetermined PermissionState = "not-determined"
	PermissionUnsupported   PermissionState = "unsupported"
)

// Field is one accessibility-tree field in an observation.
type Field struct {
	Path  string
	Role  string
	Value string
}

// Observation is the driver-level capture result. Raw content stays local;
// Digest feeds approval binding.
type Observation struct {
	Digest    domain.Observation
	Fields    []Field
	OCRText   string
	DisplayID string
	HighRes   bool
	// Image is retained only when ObserveRequest.IncludeImage was set. It is
	// never logged or emitted; it is handed only to the context/egress layer.
	Image     []byte
	ImageMIME string
}

// ObserveRequest selects what to capture. IncludeImage asks the driver to
// retain the captured frame bytes for an authorized model request; callers
// must not request it without explicit user authorization.
type ObserveRequest struct {
	DisplayID    *string
	Region       *string
	HighRes      bool
	IncludeImage bool
}

// Driver is the OS boundary. Implementations must fail closed: unclear target
// state returns ErrTargetGone, missing permissions return ErrPermissionMissing.
type Driver interface {
	// Permissions reports the OS permission states.
	Permissions(ctx context.Context) (map[Permission]PermissionState, error)
	// RequestPermission opens the OS prompt or settings pane and re-reports.
	RequestPermission(ctx context.Context, p Permission) (PermissionState, error)
	// Observe captures the chosen display (or the active one) and reads the
	// accessibility tree. Captures never leave the device.
	Observe(ctx context.Context, req ObserveRequest) (Observation, error)
	// Supports reports whether the driver can perform this action kind.
	Supports(kind domain.ActionKind) bool
	// TargetExists resolves the action target in the current OS state.
	TargetExists(ctx context.Context, target domain.ActionTarget) (bool, error)
	// Inject performs the action. It must be called only by the executor after
	// an approval token has been consumed.
	Inject(ctx context.Context, action domain.Action) error
	// Displays enumerates displays with stable ids and marks the active one.
	Displays(ctx context.Context) ([]domain.DisplayInfo, error)
}
