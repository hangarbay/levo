//go:build !desktop

package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// runDesktopUI opens the local shell in a Chromium app-mode window when
// available, otherwise in the default browser. The server keeps running until
// the user interrupts it. This is the pure-Go fallback; the desktop-tagged
// build uses the native Wails window instead.
func runDesktopUI(uiURL, detailsURL string, ctl *windowControl) error {
	ctl.SetUnavailable()
	if err := openDesktopWindow(uiURL); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not open a window (%v); open %s\n", err, uiURL)
	}
	waitForShutdown()
	return nil
}

var _ = strings.TrimSpace

func openDesktopWindow(uiURL string) error {
	switch runtime.GOOS {
	case "darwin":
		for _, name := range []string{"Google Chrome", "Microsoft Edge", "Brave Browser", "Chromium"} {
			appPath := "/Applications/" + name + ".app"
			if _, err := os.Stat(appPath); err == nil {
				return exec.Command("open", "-na", appPath, "--args", "--app="+uiURL, "--window-size=1220,860").Start()
			}
		}
		return exec.Command("open", uiURL).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", uiURL).Start()
	default:
		for _, bin := range []string{"google-chrome", "chromium", "chromium-browser", "microsoft-edge"} {
			if path, err := exec.LookPath(bin); err == nil {
				return exec.Command(path, "--app="+uiURL, "--window-size=1220,860").Start()
			}
		}
		return exec.Command("xdg-open", uiURL).Start()
	}
}
