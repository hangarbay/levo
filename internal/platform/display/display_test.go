package display_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/display"
	"github.com/hangarbay/levo/internal/platform/driver"
	"github.com/hangarbay/levo/internal/testkit/fakedriver"
)

func twoDisplays() *fakedriver.Driver {
	d := fakedriver.New()
	d.SetDisplays(
		domain.DisplayInfo{DisplayID: "display-1", IsActive: true, Bounds: "0,0,1440,900"},
		domain.DisplayInfo{DisplayID: "display-2", IsActive: false, Bounds: "1440,0,2560,1440"},
	)
	return d
}

func TestDisplay_ListObserveResolve(t *testing.T) {
	ctx := context.Background()
	d := twoDisplays()
	svc := display.New(d)

	list, err := svc.List(ctx)
	if err != nil || len(list) != 2 || !list[0].IsActive || list[1].DisplayID != "display-2" {
		t.Fatalf("List = %+v, %v", list, err)
	}
	// Observe without id targets the active display.
	d.PushObservation(driver.Observation{Digest: domain.Observation{ScreenDigest: "active"}})
	obs, err := svc.Observe(ctx, nil)
	if err != nil || obs.DisplayID != "display-1" || obs.Digest.ScreenDigest != "active" {
		t.Fatalf("Observe(nil) = %+v, %v", obs, err)
	}
	// Observe a named display.
	d.PushObservation(driver.Observation{Digest: domain.Observation{ScreenDigest: "second"}})
	id := "display-2"
	obs, err = svc.Observe(ctx, &id)
	if err != nil || obs.DisplayID != "display-2" || obs.Digest.ScreenDigest != "second" {
		t.Fatalf("Observe(display-2) = %+v, %v", obs, err)
	}
	// Unknown display fails with ErrDisplayUnavailable and does not observe.
	unknown := "display-9"
	if _, err := svc.Observe(ctx, &unknown); !errors.Is(err, display.ErrDisplayUnavailable) {
		t.Fatalf("Observe(unknown) err = %v, want ErrDisplayUnavailable", err)
	}
	// Target without display id resolves on the active display.
	info, err := svc.Resolve(ctx, domain.ActionTarget{App: "Numbers"})
	if err != nil || info.DisplayID != "display-1" {
		t.Fatalf("Resolve(default) = %+v, %v", info, err)
	}
	// Target naming display-2 resolves there.
	info, err = svc.Resolve(ctx, domain.ActionTarget{App: "Numbers", DisplayID: &id})
	if err != nil || info.DisplayID != "display-2" {
		t.Fatalf("Resolve(display-2) = %+v, %v", info, err)
	}
	if _, err := svc.Resolve(ctx, domain.ActionTarget{App: "Numbers", DisplayID: &unknown}); !errors.Is(err, display.ErrDisplayUnavailable) {
		t.Fatalf("Resolve(unknown) err = %v, want ErrDisplayUnavailable", err)
	}
}

func TestDisplay_RequiresExactlyOneActiveDisplay(t *testing.T) {
	ctx := context.Background()
	d := fakedriver.New()
	d.SetDisplays(domain.DisplayInfo{DisplayID: "display-1", IsActive: false, Bounds: "0,0,1,1"})
	if _, err := display.New(d).List(ctx); !errors.Is(err, display.ErrInvalidDriverState) {
		t.Fatalf("no active display err = %v, want ErrInvalidDriverState", err)
	}
	d.SetDisplays(
		domain.DisplayInfo{DisplayID: "display-1", IsActive: true},
		domain.DisplayInfo{DisplayID: "display-2", IsActive: true},
	)
	if _, err := display.New(d).List(ctx); !errors.Is(err, display.ErrInvalidDriverState) {
		t.Fatalf("two active displays err = %v, want ErrInvalidDriverState", err)
	}
	d.SetDisplays()
	if _, err := display.New(d).List(ctx); !errors.Is(err, display.ErrDisplayUnavailable) {
		t.Fatalf("empty displays err = %v, want ErrDisplayUnavailable", err)
	}
}
