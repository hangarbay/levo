//go:build !darwin && !linux && !windows

package autodriver

import (
	"context"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/driver"
)

// unsupportedDriver fails every call closed on platforms without a driver.
type unsupportedDriver struct{}

func newDriver() driver.Driver { return unsupportedDriver{} }

func (unsupportedDriver) Permissions(context.Context) (map[driver.Permission]driver.PermissionState, error) {
	return nil, driver.ErrUnsupported
}

func (unsupportedDriver) RequestPermission(context.Context, driver.Permission) (driver.PermissionState, error) {
	return driver.PermissionUnsupported, driver.ErrUnsupported
}

func (unsupportedDriver) Observe(context.Context, driver.ObserveRequest) (driver.Observation, error) {
	return driver.Observation{}, driver.ErrUnsupported
}

func (unsupportedDriver) Supports(domain.ActionKind) bool { return false }

func (unsupportedDriver) TargetExists(context.Context, domain.ActionTarget) (bool, error) {
	return false, driver.ErrUnsupported
}

func (unsupportedDriver) Inject(context.Context, domain.Action) error { return driver.ErrUnsupported }

func (unsupportedDriver) Displays(context.Context) ([]domain.DisplayInfo, error) {
	return nil, driver.ErrUnsupported
}
