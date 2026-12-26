package httpapi

import "net/http"

// desktopOrigins are the only browser origins allowed to call the API: the
// desktop shell's Vite server and its Tauri webview (macOS/Linux, Windows).
// Matching is exact; every request still needs the API token.
var desktopOrigins = map[string]bool{
	"http://127.0.0.1:5173":  true,
	"http://localhost:5173":  true,
	"tauri://localhost":      true,
	"http://tauri.localhost": true,
}

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		origin := r.Header.Get("Origin")
		if !desktopOrigins[origin] {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Levo-Token")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
