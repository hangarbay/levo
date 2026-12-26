package main

import (
	"os/exec"
	"runtime"
)

// openExternalURL opens a page in the system browser (OAuth sign-in).
func openExternalURL(url string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", url).Start()
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	default:
		_ = exec.Command("xdg-open", url).Start()
	}
}
