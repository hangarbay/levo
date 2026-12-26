package agentloop_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/hangarbay/levo/internal/core/agentloop"
	"github.com/hangarbay/levo/internal/domain"
)

func TestParseActions(t *testing.T) {
	// Plain text means no actions (goal reached).
	if acts, err := agentloop.ParseActions("All done, the sheet is reconciled."); err != nil || len(acts) != 0 {
		t.Fatalf("plain text = %v, %v; want none", acts, err)
	}
	// Empty actions array.
	if acts, err := agentloop.ParseActions(`{"actions":[]}`); err != nil || len(acts) != 0 {
		t.Fatalf("empty actions = %v, %v", acts, err)
	}
	plan := "Here is what I will do:\n" + `{"actions":[{"kind":"Type","class":"Edit","app":"Numbers","element_id":"cell-C4","arguments":{"text":"4820"},"content":"4820"},{"kind":"Click","class":"Send","app":"Mail","arguments":{"recipients":"finance@company.com"}}]}` + "\nthanks"
	acts, err := agentloop.ParseActions(plan)
	if err != nil {
		t.Fatalf("ParseActions: %v", err)
	}
	if len(acts) != 2 {
		t.Fatalf("actions = %d, want 2", len(acts))
	}
	a := acts[0]
	if a.ActionID != "a1" || a.Kind != domain.KindType || a.Class != domain.ClassEdit || a.Target.App != "Numbers" || a.Target.ElementID == nil || *a.Target.ElementID != "cell-C4" {
		t.Fatalf("first action = %+v", a)
	}
	if a.Arguments["text"] != "4820" || a.ProposedContent == nil || *a.ProposedContent != "4820" || a.Risk != domain.RiskLow {
		t.Fatalf("first action details = %+v", a)
	}
	if acts[1].Risk != domain.RiskSensitive || acts[1].ActionID != "a2" {
		t.Fatalf("second action = %+v (send must be sensitive)", acts[1])
	}
	// Invalid schema and malformed JSON are rejected.
	for _, bad := range []string{
		`{"actions":[{"kind":"Fly","class":"Read","app":"Finder"}]}`,
		`{"actions":[{"kind":"Click","class":"Read"}]}`,
		`{"actions": [`,
	} {
		if _, err := agentloop.ParseActions(bad); !errors.Is(err, agentloop.ErrBadActionPlan) {
			t.Fatalf("ParseActions(%q) err = %v, want ErrBadActionPlan", bad, err)
		}
	}
}

func TestSortedArgs(t *testing.T) {
	a := domain.Action{Arguments: map[string]string{"subject": "s", "recipients": "r", "attachments": "a"}}
	want := []string{"attachments=a", "recipients=r", "subject=s"}
	if got := agentloop.SortedArgs(a); !reflect.DeepEqual(got, want) {
		t.Fatalf("SortedArgs = %v, want %v", got, want)
	}
}
