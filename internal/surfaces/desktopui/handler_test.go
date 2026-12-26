package desktopui_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hangarbay/levo/internal/surfaces/desktopui"
)

func TestHandler_ServesAssetsAndFallsBackToIndex(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":    {Data: []byte("<html>levo shell</html>")},
		"assets/app.js": {Data: []byte("console.log('ok')")},
	}
	h := desktopui.Handler(fsys)
	get := func(p string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		return rec
	}
	if rec := get("/"); rec.Code != 200 || rec.Body.String() != "<html>levo shell</html>" {
		t.Fatalf("GET / = %d %q", rec.Code, rec.Body.String())
	}
	if rec := get("/assets/app.js"); rec.Code != 200 || rec.Body.String() != "console.log('ok')" {
		t.Fatalf("GET asset = %d %q", rec.Code, rec.Body.String())
	}
	if rec := get("/runs/42"); rec.Code != 200 || rec.Body.String() != "<html>levo shell</html>" {
		t.Fatalf("SPA fallback = %d %q", rec.Code, rec.Body.String())
	}
	if rec := get("/assets/missing.js"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing asset status = %d, want 404", rec.Code)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", http.NoBody))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST / status = %d, want 405", rec.Code)
	}
}

func TestBootstrapHandler_InjectsScript(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html": {Data: []byte("<html><head><title>x</title></head><body>app</body></html>")},
	}
	h := desktopui.BootstrapHandler(fsys, `window.__LEVO_BOOTSTRAP__={"token":"t"};`)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 200 {
		t.Fatalf("GET / = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `<script>window.__LEVO_BOOTSTRAP__={"token":"t"};</script></head>`) {
		t.Fatalf("bootstrap not injected: %s", body)
	}
}
