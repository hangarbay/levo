package darwin

import (
	"reflect"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
)

func TestEscapeAppleScriptString(t *testing.T) {
	got := escapeAppleScriptString(`say "hi" \ there`)
	want := `"say \"hi\" \\ there"`
	if got != want {
		t.Fatalf("escape = %s, want %s", got, want)
	}
}

func TestDisplayIndex(t *testing.T) {
	if n, ok := displayIndex("display-1"); !ok || n != 1 {
		t.Fatalf("display-1 = %d, %v", n, ok)
	}
	if n, ok := displayIndex("display-3"); !ok || n != 3 {
		t.Fatalf("display-3 = %d, %v", n, ok)
	}
	for _, bad := range []string{"", "display-0", "display-x", "display-", "main"} {
		if _, ok := displayIndex(bad); ok {
			t.Fatalf("displayIndex(%q) should fail", bad)
		}
	}
}

func TestParseDisplays(t *testing.T) {
	raw := []byte(`[{"id":"display-1","active":true,"bounds":"0,0,1440,900"},{"id":"display-2","active":false,"bounds":"1440,0,2560,1440"}]`)
	got, err := parseDisplays(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.DisplayInfo{
		{DisplayID: "display-1", IsActive: true, Bounds: "0,0,1440,900"},
		{DisplayID: "display-2", IsActive: false, Bounds: "1440,0,2560,1440"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseDisplays = %+v, want %+v", got, want)
	}
	if _, err := parseDisplays([]byte(`[]`)); err == nil {
		t.Fatal("empty display list must error")
	}
	if _, err := parseDisplays([]byte(`not json`)); err == nil {
		t.Fatal("bad json must error")
	}
}

func TestSupportedKinds(t *testing.T) {
	d := New()
	for _, k := range []domain.ActionKind{domain.KindClick, domain.KindType, domain.KindKeyPress, domain.KindOpenApp, domain.KindFocusWindow, domain.KindReadScreen} {
		if !d.Supports(k) {
			t.Errorf("Supports(%s) = false, want true", k)
		}
	}
	for _, k := range []domain.ActionKind{domain.KindScroll, domain.KindRunShortcut} {
		if d.Supports(k) {
			t.Errorf("Supports(%s) = true, want false (unsupported in this driver phase)", k)
		}
	}
}
