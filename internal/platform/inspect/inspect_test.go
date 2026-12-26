package inspect_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/driver"
	"github.com/hangarbay/levo/internal/platform/inspect"
	"github.com/hangarbay/levo/internal/testkit/fakedriver"
)

func TestInspect_HighResObservationKeepsFieldsAndDisplay(t *testing.T) {
	ctx := context.Background()
	d := fakedriver.New()
	d.SetDisplays(
		domain.DisplayInfo{DisplayID: "display-1", IsActive: true},
		domain.DisplayInfo{DisplayID: "display-2", IsActive: false},
	)
	svc := inspect.New(d)
	displayID := "display-2"
	region := "10,10,200,80"
	d.PushObservation(driver.Observation{
		Digest: domain.Observation{CapturedAt: 5, ScreenDigest: "hi", AXDigest: "ax"},
		Fields: []driver.Field{{Path: "/cell", Role: "text field", Value: "full untruncated value"}},
	})
	obs, err := svc.Inspect(ctx, domain.ActionTarget{App: "Numbers", DisplayID: &displayID}, &region)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if !obs.HighRes || obs.DisplayID != "display-2" {
		t.Fatalf("inspection flags: highRes=%v display=%q", obs.HighRes, obs.DisplayID)
	}
	if len(obs.Fields) != 1 || obs.Fields[0].Value != "full untruncated value" {
		t.Fatalf("AX fields lost: %+v", obs.Fields)
	}
}

func TestInspect_ValidationAndFailures(t *testing.T) {
	ctx := context.Background()
	d := fakedriver.New()
	svc := inspect.New(d)
	if _, err := svc.Inspect(ctx, domain.ActionTarget{}, nil); !errors.Is(err, inspect.ErrInvalidTarget) {
		t.Fatalf("missing app err = %v, want ErrInvalidTarget", err)
	}
	unknown := "display-9"
	if _, err := svc.Inspect(ctx, domain.ActionTarget{App: "Numbers", DisplayID: &unknown}, nil); !errors.Is(err, driver.ErrDisplayUnavailable) {
		t.Fatalf("unknown display err = %v, want ErrDisplayUnavailable", err)
	}
	// No queued observation: driver failure propagates.
	if _, err := svc.Inspect(ctx, domain.ActionTarget{App: "Numbers"}, nil); !errors.Is(err, driver.ErrCaptureUnavailable) {
		t.Fatalf("capture failure err = %v, want ErrCaptureUnavailable", err)
	}
}
