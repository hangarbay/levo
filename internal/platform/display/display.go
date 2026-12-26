// Package display implements ascii/platform/multi-display.ascii on top of a
// driver.Driver: enumerate displays, observe a chosen display, and resolve
// action targets to displays.
package display

import (
	"context"
	"errors"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/driver"
)

// ErrDisplayUnavailable is returned for an absent or non-observable display.
var ErrDisplayUnavailable = driver.ErrDisplayUnavailable

// ErrInvalidDriverState is returned when the driver reports no active display
// or more than one.
var ErrInvalidDriverState = errors.New("display: driver must report exactly one active display")

// Service resolves and observes displays through the driver boundary.
type Service struct {
	d driver.Driver
}

// New returns a multi-display service.
func New(d driver.Driver) *Service { return &Service{d: d} }

// List enumerates displays with stable ids, bounds, and exactly one active one.
func (s *Service) List(ctx context.Context) ([]domain.DisplayInfo, error) {
	displays, err := s.d.Displays(ctx)
	if err != nil {
		return nil, err
	}
	if len(displays) == 0 {
		return nil, ErrDisplayUnavailable
	}
	active := 0
	for _, d := range displays {
		if d.IsActive {
			active++
		}
	}
	if active != 1 {
		return nil, ErrInvalidDriverState
	}
	return displays, nil
}

// active returns the single active display.
func (s *Service) active(ctx context.Context) (domain.DisplayInfo, error) {
	displays, err := s.List(ctx)
	if err != nil {
		return domain.DisplayInfo{}, err
	}
	for _, d := range displays {
		if d.IsActive {
			return d, nil
		}
	}
	return domain.DisplayInfo{}, ErrDisplayUnavailable
}

// Observe captures the named display, or the active display when id is nil.
// An unknown display id fails with ErrDisplayUnavailable.
func (s *Service) Observe(ctx context.Context, id *string) (driver.Observation, error) {
	displays, err := s.List(ctx)
	if err != nil {
		return driver.Observation{}, err
	}
	target := ""
	if id == nil {
		for _, d := range displays {
			if d.IsActive {
				target = d.DisplayID
			}
		}
	} else {
		for _, d := range displays {
			if d.DisplayID == *id {
				target = d.DisplayID
			}
		}
	}
	if target == "" {
		return driver.Observation{}, ErrDisplayUnavailable
	}
	obs, err := s.d.Observe(ctx, driver.ObserveRequest{DisplayID: &target})
	if err != nil {
		return driver.Observation{}, err
	}
	if obs.DisplayID == "" {
		obs.DisplayID = target
	}
	return obs, nil
}

// Resolve resolves an action target to the display it names; a target without
// a display id resolves on the active display.
func (s *Service) Resolve(ctx context.Context, target domain.ActionTarget) (domain.DisplayInfo, error) {
	if target.DisplayID == nil || *target.DisplayID == "" {
		return s.active(ctx)
	}
	displays, err := s.List(ctx)
	if err != nil {
		return domain.DisplayInfo{}, err
	}
	for _, d := range displays {
		if d.DisplayID == *target.DisplayID {
			return d, nil
		}
	}
	return domain.DisplayInfo{}, ErrDisplayUnavailable
}
