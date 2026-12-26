package consent_test

import (
	"testing"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/storage/consent"
)

// TestStore_List returns active consents across tasks in stable order and
// drops ended or revoked entries for the ledger surface.
func TestStore_List(t *testing.T) {
	s := consent.New(nil, func() int64 { return 100 })
	for _, c := range []struct {
		task domain.TaskId
		prov domain.ProviderId
	}{{"task-b", "openai"}, {"task-a", "openai"}, {"task-c", "anthropic"}} {
		if err := s.Grant(domain.Consent{TaskID: c.task, ProviderID: c.prov, Scopes: []domain.ConsentScope{domain.ScopeRedactedContext}}); err != nil {
			t.Fatal(err)
		}
	}
	s.ExpireTask("task-c")
	list := s.List()
	if len(list) != 2 {
		t.Fatalf("List = %+v, want 2 entries", list)
	}
	if list[0].TaskID != "task-a" || list[1].TaskID != "task-b" {
		t.Fatalf("List order = %s, %s", list[0].TaskID, list[1].TaskID)
	}
	if err := s.Revoke("task-a", "openai"); err != nil {
		t.Fatal(err)
	}
	if got := s.List(); len(got) != 1 || got[0].TaskID != "task-b" {
		t.Fatalf("List after revoke = %+v", got)
	}
}
