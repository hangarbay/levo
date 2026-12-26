package cli

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
)

func TestPrintReviewShowsCompleteContentAndArgs(t *testing.T) {
	body := "Hi Finance,\n\nQ3 is reconciled: $4,820.00 across 12 invoices.\n" + strings.Repeat("line of body text that must never be truncated. ", 6)
	el := "compose-body"
	var buf bytes.Buffer
	printReview(&buf, domain.Action{
		ActionID: "s-send", Kind: domain.KindClick, Class: domain.ClassSend,
		Target:          domain.ActionTarget{App: "Mail", ElementID: &el},
		Arguments:       map[string]string{"recipients": "finance@company.com, ap@company.com", "subject": "Q3 reconciled", "attachments": "expenses_q3.numbers"},
		ProposedContent: &body,
	})
	out := buf.String()
	for _, want := range []string{
		"Mail", "recipients=finance@company.com, ap@company.com", "subject=Q3 reconciled", "attachments=expenses_q3.numbers", body,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("review output missing %q:\n%s", want, out)
		}
	}
	// No ellipsis truncation marker anywhere.
	if strings.Contains(out, "...") {
		t.Fatalf("review output must not truncate content:\n%s", out)
	}
}

func TestPromptEOFIsStopNeverApproval(t *testing.T) {
	app := &App{}
	sc := bufio.NewScanner(strings.NewReader("")) // immediate EOF
	if got := app.prompt(sc, &bytes.Buffer{}, "decision: "); got != "stop" {
		t.Fatalf("prompt on EOF = %q, want stop", got)
	}
	sc = bufio.NewScanner(strings.NewReader("  Approve \n"))
	if got := app.prompt(sc, &bytes.Buffer{}, "decision: "); got != "approve" {
		t.Fatalf("prompt = %q, want approve", got)
	}
}

func TestAdjustmentFor(t *testing.T) {
	adj, err := adjustmentFor("max_steps", "9")
	if err != nil || adj.Steps == nil || *adj.Steps != 9 {
		t.Fatalf("steps adjustment = %+v, %v", adj, err)
	}
	adj, err = adjustmentFor("wall_clock_seconds", "120")
	if err != nil || adj.WallClockSeconds == nil || *adj.WallClockSeconds != 120 {
		t.Fatalf("wall adjustment = %+v, %v", adj, err)
	}
	for _, bad := range []string{"abc", "", "-3", "0"} {
		if _, err := adjustmentFor("max_steps", bad); err == nil {
			t.Fatalf("adjustmentFor(%q) should fail", bad)
		}
	}
	if _, err := adjustmentFor("manual", "5"); err == nil {
		t.Fatal("manual limit must not be adjustable")
	}
}
