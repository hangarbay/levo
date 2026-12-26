package testkit

import (
	"context"
	"errors"
	"sync"

	"github.com/hangarbay/levo/internal/domain"
)

// ErrNoScriptedObservation is returned when the scripted queue is empty.
var ErrNoScriptedObservation = errors.New("testkit: no scripted observation left")

// ObservationSource mirrors the Observe operation of platform.os-drivers.
type ObservationSource interface {
	Observe(ctx context.Context, region *string) (domain.Observation, error)
}

type observationStep struct {
	obs domain.Observation
	err error
}

// FakeObservationSource replays a scripted queue of observations or errors and
// records how many times it was called.
type FakeObservationSource struct {
	mu    sync.Mutex
	steps []observationStep
	calls int
}

// NewFakeObservationSource returns an empty scripted source.
func NewFakeObservationSource() *FakeObservationSource {
	return &FakeObservationSource{}
}

// Push appends an observation to the script.
func (f *FakeObservationSource) Push(obs domain.Observation) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, observationStep{obs: obs})
}

// PushError appends an error to the script.
func (f *FakeObservationSource) PushError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, observationStep{err: err})
}

// Observe returns the next scripted step, or ErrNoScriptedObservation.
func (f *FakeObservationSource) Observe(_ context.Context, _ *string) (domain.Observation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if len(f.steps) == 0 {
		return domain.Observation{}, ErrNoScriptedObservation
	}
	next := f.steps[0]
	f.steps = f.steps[1:]
	return next.obs, next.err
}

// Calls reports how many times Observe was called.
func (f *FakeObservationSource) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}
