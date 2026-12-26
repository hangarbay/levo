// Package inspect implements ascii/platform/inspection.ascii: high-resolution
// observation of a chosen element or region on demand, through the driver
// boundary. Captures stay local; callers apply the task's retention and egress
// rules.
package inspect

import (
	"context"
	"errors"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/driver"
)

// ErrInvalidTarget is returned when the action target lacks an app.
var ErrInvalidTarget = errors.New("inspect: target app is required")

// Service performs on-demand high-resolution observations.
type Service struct {
	d driver.Driver
}

// New returns an inspection service.
func New(d driver.Driver) *Service { return &Service{d: d} }

// Inspect captures the target element or region at high resolution. It
// includes accessibility fields from the driver and never bypasses policy:
// the inspection only widens what the agent may look at, not what it may do.
func (s *Service) Inspect(ctx context.Context, target domain.ActionTarget, region *string) (driver.Observation, error) {
	if target.App == "" {
		return driver.Observation{}, ErrInvalidTarget
	}
	if target.DisplayID != nil && *target.DisplayID != "" {
		displays, err := s.d.Displays(ctx)
		if err != nil {
			return driver.Observation{}, err
		}
		found := false
		for _, d := range displays {
			if d.DisplayID == *target.DisplayID {
				found = true
				break
			}
		}
		if !found {
			return driver.Observation{}, driver.ErrDisplayUnavailable
		}
	}
	obs, err := s.d.Observe(ctx, driver.ObserveRequest{
		DisplayID: target.DisplayID,
		Region:    region,
		HighRes:   true,
	})
	if err != nil {
		return driver.Observation{}, err
	}
	return obs, nil
}
