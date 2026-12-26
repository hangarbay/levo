package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hangarbay/levo/internal/app"
	"github.com/hangarbay/levo/internal/surfaces/httpapi"
)

func TestNewRequiresAppAndToken(t *testing.T) {
	if _, err := httpapi.New(nil, "t"); err == nil {
		t.Fatal("nil app must fail")
	}
	a := &app.App{}
	if _, err := httpapi.New(a, ""); err == nil {
		t.Fatal("empty token must fail")
	}
	srv, err := httpapi.New(a, "secret")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	// Unknown paths and unauthenticated API calls fail closed.
	resp, _ := http.Get(ts.URL + "/nope")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown path status = %d, want 404", resp.StatusCode)
	}
	resp.Body.Close()
	req, _ := http.NewRequest("POST", ts.URL+"/api/runs", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no-token status = %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()
}
