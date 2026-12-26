package voice_test

import (
	"context"
	"testing"

	"github.com/hangarbay/levo/internal/core/voice"
	"github.com/hangarbay/levo/internal/domain"
)

type fakeDisp struct {
	starts []domain.RunCommand
	steers []domain.RunCommand
}

func (f *fakeDisp) Start(_ context.Context, cmd domain.RunCommand) (domain.RunId, error) {
	f.starts = append(f.starts, cmd)
	return "run-new", nil
}
func (f *fakeDisp) Steer(_ context.Context, cmd domain.RunCommand) error {
	f.steers = append(f.steers, cmd)
	return nil
}

func TestVoice_DraftsHeldUntilFinalAndCorrectionsSteer(t *testing.T) {
	ctx := context.Background()
	d := &fakeDisp{}
	ch := voice.New(d, func(goal string) domain.RunCommand {
		zone := domain.PrivacyZone{Mode: domain.PrivacyLocalOnly}
		budget := domain.RunBudget{MaxSteps: 3, WallClockSeconds: 60}
		return domain.RunCommand{Goal: &goal, PrivacyZone: &zone, Budget: &budget}
	})
	ch.SetListening(true)
	runID := domain.RunId("run-1")
	// Live drafts: nothing is dispatched until finalization, and a revision
	// replaces the draft.
	if cmd, err := ch.Ingest(ctx, domain.UtteranceLiveVoice, &runID, "use the other fol", false); err != nil || cmd != nil {
		t.Fatalf("interim = %v, %v; want nil command", cmd, err)
	}
	if v, ok := ch.Draft(&runID); !ok || v != "use the other fol" {
		t.Fatalf("draft = %q, %v", v, ok)
	}
	if cmd, err := ch.Ingest(ctx, domain.UtteranceLiveVoice, &runID, "use the other folder", false); err != nil || cmd != nil {
		t.Fatalf("revision = %v, %v", cmd, err)
	}
	if len(d.steers) != 0 {
		t.Fatal("interim drafts must not be dispatched")
	}
	// Finalized mid-run correction: Steer with the note; no approvals exist in
	// the voice API at all.
	cmd, err := ch.Ingest(ctx, domain.UtteranceLiveVoice, &runID, "use the other folder", true)
	if err != nil || cmd == nil || cmd.Kind != domain.CommandSteer || *cmd.Note != "use the other folder" {
		t.Fatalf("final correction = %+v, %v", cmd, err)
	}
	if len(d.steers) != 1 || len(d.starts) != 0 {
		t.Fatalf("dispatched steers=%d starts=%d", len(d.steers), len(d.starts))
	}
	if _, ok := ch.Draft(&runID); ok {
		t.Fatal("draft must be cleared after finalization")
	}
	// Finalized without a run: Start from the template.
	startCmd, err := ch.Ingest(ctx, domain.UtteranceTyped, nil, "reconcile the expense sheet", true)
	if err != nil || startCmd == nil || startCmd.Kind != domain.CommandStart || *startCmd.Goal != "reconcile the expense sheet" || startCmd.PrivacyZone == nil || startCmd.Budget == nil {
		t.Fatalf("start = %+v, %v", startCmd, err)
	}
	if len(d.starts) != 1 || d.starts[0].Kind != domain.CommandStart {
		t.Fatalf("starts = %+v", d.starts)
	}
	// Empty final utterance rejected; StopListening clears drafts.
	if _, err := ch.Ingest(ctx, domain.UtteranceTyped, nil, "   ", true); err != voice.ErrEmptyUtterance {
		t.Fatalf("empty final err = %v, want ErrEmptyUtterance", err)
	}
	_, _ = ch.Ingest(ctx, domain.UtteranceLiveVoice, nil, "partial", false)
	ch.SetListening(false)
	if ch.Listening() {
		t.Fatal("stop listening must stop listening")
	}
	if _, ok := ch.Draft(&runID); ok {
		t.Fatal("stop listening must clear drafts")
	}
	if _, err := ch.Ingest(ctx, domain.UtteranceTyped, nil, "no template", true); err != nil {
		t.Fatal(err)
	}
	noTemplate := voice.New(nil, nil)
	if _, err := noTemplate.Ingest(ctx, domain.UtteranceTyped, nil, "goal", true); err != voice.ErrNoStartTemplate {
		t.Fatalf("no template err = %v, want ErrNoStartTemplate", err)
	}
}
