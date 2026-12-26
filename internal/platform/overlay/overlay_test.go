package overlay_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/overlay"
)

type fakeRenderer struct {
	rendered []domain.Annotation
	cleared  []domain.TaskId
}

func (f *fakeRenderer) Render(_ context.Context, _ domain.TaskId, a domain.Annotation) error {
	f.rendered = append(f.rendered, a)
	return nil
}

func (f *fakeRenderer) Clear(_ context.Context, task domain.TaskId) error {
	f.cleared = append(f.cleared, task)
	return nil
}

func TestOverlay_AnnotationsAreEphemeral(t *testing.T) {
	ctx := context.Background()
	r := &fakeRenderer{}
	svc := overlay.New(r)
	el := "cell-C4"
	a := domain.Annotation{AnnotationID: "ann-1", Kind: domain.AnnotationHighlight, Target: &domain.ActionTarget{App: "Numbers", ElementID: &el}}
	if err := svc.Annotate(ctx, "task-1", a); err != nil {
		t.Fatalf("Annotate: %v", err)
	}
	if len(r.rendered) != 1 || r.rendered[0].CreatedBy != domain.AuthorAgent {
		t.Fatalf("rendered = %+v", r.rendered)
	}
	if got := svc.Active("task-1"); len(got) != 1 || got[0].AnnotationID != "ann-1" {
		t.Fatalf("active = %+v", got)
	}
	if err := svc.Clear(ctx, "task-1"); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if len(svc.Active("task-1")) != 0 || len(r.cleared) != 1 {
		t.Fatalf("after Clear active=%v cleared=%v", svc.Active("task-1"), r.cleared)
	}
	if err := svc.Annotate(ctx, "task-1", domain.Annotation{}); !errors.Is(err, overlay.ErrInvalidAnnotation) {
		t.Fatalf("invalid annotation err = %v", err)
	}
}

func TestOverlay_UserInkBecomesPendingSteerOnlyAfterConfirmation(t *testing.T) {
	ctx := context.Background()
	r := &fakeRenderer{}
	svc := overlay.New(r)
	region := "100,200,40,40"
	ink := domain.Annotation{AnnotationID: "ink-1", Kind: domain.AnnotationInk, CreatedBy: domain.AuthorUser, Region: &region, Stroke: []byte{1, 2, 3}}
	p, err := svc.IngestInk(ctx, "task-1", ink)
	if err != nil || p.NoteID != "ink-1" {
		t.Fatalf("IngestInk = %+v, %v", p, err)
	}
	// Pending, not executed: no command exists until the user confirms.
	if got := svc.Pending("task-1"); len(got) != 1 {
		t.Fatalf("pending = %+v, want 1", got)
	}
	if len(r.rendered) != 1 || r.rendered[0].Kind != domain.AnnotationInk {
		t.Fatalf("ink not rendered: %+v", r.rendered)
	}
	cmd, err := svc.ConfirmInk("task-1", "ink-1")
	if err != nil {
		t.Fatalf("ConfirmInk: %v", err)
	}
	if cmd.Kind != domain.CommandSteer || cmd.Note == nil || *cmd.Note != "User ink annotation at 100,200,40,40" {
		t.Fatalf("confirmed command = %+v", cmd)
	}
	// Confirming twice is rejected, and pending is empty.
	if _, err := svc.ConfirmInk("task-1", "ink-1"); !errors.Is(err, overlay.ErrUnknownPending) {
		t.Fatalf("second ConfirmInk err = %v, want ErrUnknownPending", err)
	}
	if len(svc.Pending("task-1")) != 0 {
		t.Fatal("pending note must be consumed by confirmation")
	}
	// Agent "ink" or non-ink kinds cannot enter the pending steer lane.
	for _, bad := range []domain.Annotation{
		{AnnotationID: "x1", Kind: domain.AnnotationInk, CreatedBy: domain.AuthorAgent},
		{AnnotationID: "x2", Kind: domain.AnnotationText, CreatedBy: domain.AuthorUser},
	} {
		if _, err := svc.IngestInk(ctx, "task-1", bad); !errors.Is(err, overlay.ErrNotUserInk) {
			t.Fatalf("IngestInk(%+v) err = %v, want ErrNotUserInk", bad, err)
		}
	}
}
