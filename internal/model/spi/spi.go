// Package spi defines the provider adapter SPI from
// ascii/model/provider-adapter-spi.ascii: the Request handed to adapters,
// the Adapter interface, and the shared error taxonomy.
package spi

import (
	"context"
	"errors"
	"fmt"

	"github.com/hangarbay/levo/internal/domain"
)

// Shared error taxonomy (preserved across adapters; never replaced with
// provider-specific top-level errors).
var (
	ErrProviderUnavailable   = errors.New("spi: provider unavailable")
	ErrRateLimited           = errors.New("spi: rate limited")
	ErrAuthRejected          = errors.New("spi: auth rejected")
	ErrCapabilityUnsupported = errors.New("spi: capability unsupported")
	ErrUnsupportedPlan       = errors.New("spi: unsupported plan")
	ErrRedactionRequired     = errors.New("spi: redacted egress extract required")
	ErrNonLoopback           = errors.New("spi: local adapter must use a loopback endpoint")
	ErrBadResponse           = errors.New("spi: malformed provider response")
)

// Request is the normalized call handed to an adapter.
//
// Input is the text sent to the model. For cloud-bound auth modes (ApiKey,
// SubscriptionSession) adapters MUST use Extract.Text instead and MUST reject
// a nil Extract with ErrRedactionRequired, so unredacted context can never
// reach a cloud provider through an adapter.
type Request struct {
	Model   domain.ModelRequest
	Input   string
	Extract *domain.EgressExtract
	// Image is an optional authorized screen frame for providers that declare
	// Vision. Cloud adapters take it from Extract.Image; local adapters may
	// use it only when the caller explicitly authorized it.
	Image *ChatImage
}

// Adapter is implemented by every provider adapter.
type Adapter interface {
	// Record declares the provider: capabilities, context limit, auth mode.
	Record() domain.ProviderRecord
	// Probe checks reachability and auth with synthetic data only.
	Probe(ctx context.Context) (domain.ProbeResult, error)
	// Complete performs one normalized model call.
	Complete(ctx context.Context, req Request) (domain.ModelResponse, error)
}

// Error wraps a taxonomy sentinel with provider context. The message never
// includes credential material.
type Error struct {
	Kind     error
	Provider domain.ProviderId
	Detail   string
}

func (e *Error) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("%s: %v", e.Provider, e.Kind)
	}
	return fmt.Sprintf("%s: %v: %s", e.Provider, e.Kind, e.Detail)
}

func (e *Error) Unwrap() error { return e.Kind }

// Wrap returns an *Error for kind; detail must not contain secrets.
func Wrap(provider domain.ProviderId, kind error, detail string) error {
	return &Error{Kind: kind, Provider: provider, Detail: detail}
}

// Classify maps a raw error to its taxonomy sentinel (or returns err as is).
func Classify(err error) error {
	for _, k := range []error{
		ErrProviderUnavailable, ErrRateLimited, ErrAuthRejected, ErrCapabilityUnsupported,
		ErrUnsupportedPlan, ErrRedactionRequired, ErrNonLoopback, ErrBadResponse,
	} {
		if errors.Is(err, k) {
			return k
		}
	}
	return err
}
