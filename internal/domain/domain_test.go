package domain_test

import (
	"bufio"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
)

// specPath resolves ascii/domain/core-types.ascii relative to this test file,
// so the test works from any working directory.
func specPath(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "ascii", "domain", "core-types.ascii")
}

type specEnum struct {
	name  string
	cases []string
}

type spec struct {
	enums []specEnum
	types []string
}

// parseSpec reads the enum and type declarations from the contract. The
// contract is the source of truth; this test fails when Go drifts from it.
func parseSpec(t *testing.T) spec {
	t.Helper()
	f, err := os.Open(specPath(t))
	if err != nil {
		t.Fatalf("open contract: %v", err)
	}
	defer f.Close()

	var out spec
	var cur *specEnum
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		switch {
		case strings.HasPrefix(line, "enum "):
			out.enums = append(out.enums, specEnum{name: strings.TrimPrefix(line, "enum ")})
			cur = &out.enums[len(out.enums)-1]
		case strings.HasPrefix(line, "type "):
			cur = nil
			name := strings.TrimPrefix(line, "type ")
			if i := strings.IndexAny(name, " ="); i > 0 {
				name = name[:i]
			}
			out.types = append(out.types, name)
		case cur != nil && strings.HasPrefix(line, "  ") && trimmed != "":
			cur.cases = append(cur.cases, trimmed)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan contract: %v", err)
	}
	if len(out.enums) == 0 || len(out.types) == 0 {
		t.Fatalf("parsed empty contract (enums=%d types=%d)", len(out.enums), len(out.types))
	}
	return out
}

// TestEnumParity fails if the Go enums differ from the contract in name,
// count, order, or case values.
func TestEnumParity(t *testing.T) {
	sp := parseSpec(t)
	got := domain.AllEnums()
	if len(got) != len(sp.enums) {
		t.Fatalf("enum count: Go has %d, contract has %d", len(got), len(sp.enums))
	}
	for i, want := range sp.enums {
		g := got[i]
		if g.SpecName() != want.name {
			t.Errorf("enum %d: Go %q, contract %q", i, g.SpecName(), want.name)
			continue
		}
		if !reflect.DeepEqual(g.Values(), want.cases) {
			t.Errorf("enum %s: Go %v, contract %v", want.name, g.Values(), want.cases)
		}
	}
}

// TestTypeParity fails if the non-enum type list differs from the contract.
func TestTypeParity(t *testing.T) {
	sp := parseSpec(t)
	if !reflect.DeepEqual(domain.DeclaredTypes, sp.types) {
		t.Fatalf("declared types differ from contract:\n Go:     %v\n spec:   %v", domain.DeclaredTypes, sp.types)
	}
}

// TestEnumValuesUnique guards against copy-paste duplicates in Values().
func TestEnumValuesUnique(t *testing.T) {
	for _, e := range domain.AllEnums() {
		seen := map[string]bool{}
		for _, v := range e.Values() {
			if v == "" {
				t.Errorf("enum %s has an empty case", e.SpecName())
			}
			if seen[v] {
				t.Errorf("enum %s repeats case %q", e.SpecName(), v)
			}
			seen[v] = true
		}
	}
}

// TestEnumConstantsMatchValues guards against a constant whose literal is not
// listed in Values(): each literal must appear in the enum's case list.
func TestEnumConstantsMatchValues(t *testing.T) {
	checks := []struct {
		enum domain.Enum
		vals []string
	}{
		{domain.RunState(""), []string{string(domain.RunStateRunning), string(domain.RunStateAwaitingReview), string(domain.RunStateBudgetPaused), string(domain.RunStateNeedsReview), string(domain.RunStateEnded), string(domain.RunStateCancelled)}},
		{domain.PauseReason(""), []string{string(domain.PauseAwaitingReview), string(domain.PauseBudgetHit), string(domain.PauseNeedsReview), string(domain.PauseBackPressure)}},
		{domain.ReviewDecisionKind(""), []string{string(domain.ReviewApprove), string(domain.ReviewDeny), string(domain.ReviewRenew)}},
		{domain.AuthorizationBasis(""), []string{string(domain.BasisPreauthorized), string(domain.BasisExactRequested), string(domain.BasisActionTimeReview), string(domain.BasisDefaultAllowed), string(domain.BasisBlocked)}},
	}
	for _, c := range checks {
		if !reflect.DeepEqual(c.enum.Values(), c.vals) {
			t.Errorf("enum %s constants drift from Values()", c.enum.SpecName())
		}
	}
}

// TestIDsAreStrings documents that ID types are string-based per the contract
// (type TaskId = Text, and so on).
func TestIDsAreStrings(t *testing.T) {
	var id domain.TaskId = "task-1"
	var token domain.TokenHandle = "opaque"
	if string(id) != "task-1" || string(token) != "opaque" {
		t.Fatal("ID types must behave as strings")
	}
}
