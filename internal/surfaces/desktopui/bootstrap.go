package desktopui

import (
	"io/fs"
	"net/http"
	"strings"
)

// BootstrapHandler serves the shell like Handler but injects a bootstrap
// script into index.html. Desktop builds use it to hand the per-launch
// loopback API URL and token to the shell without relying on URL fragments.
func BootstrapHandler(fsys fs.FS, script string) http.Handler {
	base := Handler(fsys)
	if strings.TrimSpace(script) == "" {
		return base
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if r.URL.Path == "/" || r.URL.Path == "/index.html" {
				if html, err := fs.ReadFile(fsys, "index.html"); err == nil {
					out := strings.Replace(string(html), "</head>", "<script>"+script+"</script></head>", 1)
					if out == string(html) {
						out = "<script>" + script + "</script>" + string(html)
					}
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.WriteHeader(http.StatusOK)
					if r.Method != http.MethodHead {
						_, _ = w.Write([]byte(out))
					}
					return
				}
			}
		}
		base.ServeHTTP(w, r)
	})
}
