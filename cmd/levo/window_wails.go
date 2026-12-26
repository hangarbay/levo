//go:build desktop

package main

import (
	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/hangarbay/levo/internal/surfaces/desktopui"
)

// runDesktopUI opens the native Wails window. The local API and shell are
// already running on uiURL (same origin), so the window loads that URL
// directly and all API/SSE traffic stays same-origin.
func runDesktopUI(uiURL string) error {
	assets, err := desktopui.FS()
	if err != nil {
		return err
	}
	app := application.New(application.Options{
		Name:        "Levo",
		Description: "Local-first desktop control you can supervise",
		Assets: application.AssetOptions{
			Handler: desktopui.Handler(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})
	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "Levo — desktop control you can supervise",
		Width:            1220,
		Height:           860,
		MinWidth:         900,
		MinHeight:        620,
		URL:              uiURL,
		BackgroundColour: application.NewRGB(17, 17, 27),
	})
	return app.Run()
}
