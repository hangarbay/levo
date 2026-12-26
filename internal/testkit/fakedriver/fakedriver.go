// Package fakedriver is a scripted driver.Driver for tests. It records
// injected actions and serves queued observations, permissions, displays, and
// target-existence answers.
package fakedriver

import (
	"context"
	"sync"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/driver"
)

type obsStep struct {
	obs driver.Observation
	err error
}

// Driver is a scripted OS driver. Zero value is not usable; call New.
type Driver struct {
	mu           sync.Mutex
	perms        map[driver.Permission]driver.PermissionState
	displays     []domain.DisplayInfo
	observations []obsStep
	supported    map[domain.ActionKind]bool
	missing      map[string]bool // key: app + "|" + elementID
	injectErr    error
	injectErrFor map[domain.ActionKind]error
	injected     []domain.Action
	injectCalls  int
}

// New returns a driver with screen recording and accessibility granted, one
// active display "display-1", all action kinds supported, and every target
// existing.
func New() *Driver {
	supported := map[domain.ActionKind]bool{}
	for _, k := range []domain.ActionKind{
		domain.KindClick, domain.KindType, domain.KindScroll, domain.KindKeyPress,
		domain.KindOpenApp, domain.KindFocusWindow, domain.KindReadScreen, domain.KindRunShortcut,
	} {
		supported[k] = true
	}
	return &Driver{
		perms: map[driver.Permission]driver.PermissionState{
			driver.PermissionScreenRecording: driver.PermissionGranted,
			driver.PermissionAccessibility:   driver.PermissionGranted,
			driver.PermissionMicrophone:      driver.PermissionNotDetermined,
		},
		displays:     []domain.DisplayInfo{{DisplayID: "display-1", IsActive: true, Bounds: "0,0,1440,900"}},
		supported:    supported,
		missing:      map[string]bool{},
		injectErrFor: map[domain.ActionKind]error{},
	}
}

// SetPermission sets one permission state.
func (d *Driver) SetPermission(p driver.Permission, st driver.PermissionState) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.perms[p] = st
}

// SetDisplays replaces the display list.
func (d *Driver) SetDisplays(displays ...domain.DisplayInfo) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.displays = append([]domain.DisplayInfo(nil), displays...)
}

// SetSupported sets exactly which action kinds the driver supports.
func (d *Driver) SetSupported(kinds ...domain.ActionKind) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.supported = map[domain.ActionKind]bool{}
	for _, k := range kinds {
		d.supported[k] = true
	}
}

// MarkMissing makes TargetExists return false for app (and elementID, if any).
func (d *Driver) MarkMissing(app, elementID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.missing[app+"|"+elementID] = true
}

// SetInjectError makes Inject fail with err for one action kind (nil clears).
func (d *Driver) SetInjectError(kind domain.ActionKind, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.injectErrFor[kind] = err
}

// PushObservation queues an observation for the next Observe call.
func (d *Driver) PushObservation(obs driver.Observation) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.observations = append(d.observations, obsStep{obs: obs})
}

// PushObservationError queues an observation failure.
func (d *Driver) PushObservationError(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.observations = append(d.observations, obsStep{err: err})
}

// Injected returns a copy of the injected actions.
func (d *Driver) Injected() []domain.Action {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]domain.Action(nil), d.injected...)
}

// InjectCalls reports how many times Inject was called.
func (d *Driver) InjectCalls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.injectCalls
}

func (d *Driver) Permissions(context.Context) (map[driver.Permission]driver.PermissionState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[driver.Permission]driver.PermissionState{}
	for k, v := range d.perms {
		out[k] = v
	}
	return out, nil
}

func (d *Driver) RequestPermission(_ context.Context, p driver.Permission) (driver.PermissionState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.perms[p], nil
}

func (d *Driver) Observe(_ context.Context, req driver.ObserveRequest) (driver.Observation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if st := d.perms[driver.PermissionAccessibility]; st != driver.PermissionGranted {
		return driver.Observation{}, driver.ErrPermissionMissing
	}
	if len(d.observations) == 0 {
		return driver.Observation{}, driver.ErrCaptureUnavailable
	}
	next := d.observations[0]
	d.observations = d.observations[1:]
	if next.err != nil {
		return driver.Observation{}, next.err
	}
	obs := next.obs
	if req.HighRes {
		obs.HighRes = true
	}
	if req.DisplayID != nil {
		obs.DisplayID = *req.DisplayID
	}
	return obs, nil
}

func (d *Driver) Supports(kind domain.ActionKind) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.supported[kind]
}

func (d *Driver) TargetExists(_ context.Context, target domain.ActionTarget) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	elem := ""
	if target.ElementID != nil {
		elem = *target.ElementID
	}
	if d.missing[target.App+"|"+elem] || d.missing[target.App+"|"] {
		return false, nil
	}
	return true, nil
}

func (d *Driver) Inject(_ context.Context, action domain.Action) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.injectCalls++
	d.injected = append(d.injected, action)
	if err := d.injectErrFor[action.Kind]; err != nil {
		return err
	}
	return d.injectErr
}

func (d *Driver) Displays(context.Context) ([]domain.DisplayInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]domain.DisplayInfo(nil), d.displays...), nil
}
