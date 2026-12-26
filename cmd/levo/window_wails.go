//go:build desktop

package main

import (
	"fmt"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/hangarbay/levo/internal/surfaces/desktopui"
)

const (
	overlayWidth         = 420
	overlayIdleHeight    = 96
	composerHeight       = 220
	overlayExpandedHeigh = 580
	detailsWidth         = 1180
	detailsHeight        = 860
)

// runDesktopUI opens the native compact overlay. The local API and shell are
// already running on uiURL (same origin); the window loads that URL directly
// so all API/SSE traffic stays same-origin.
func runDesktopUI(uiURL string, ctl *windowControl) error {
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
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:  "overlay",
		Title: "Levo",
		// A small, frameless floating composer. The web page paints the rounded
		// card; the window is sized to the card so it does not leave a large
		// invisible blocking surface.
		Width:            overlayWidth,
		Height:           overlayIdleHeight,
		AlwaysOnTop:      true,
		Frameless:        true,
		BackgroundType:   application.BackgroundTypeTransparent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		URL:              uiURL,
		Mac: application.MacWindow{
			Backdrop:    application.MacBackdropTransparent,
			TitleBar:    application.MacTitleBar{AppearsTransparent: true},
			WindowClass: application.MacWindowClassPanel,
			PanelPreferences: application.MacPanelPreferences{
				FloatingPanel:          true,
				NonActivating:          true,
				BecomesKeyOnlyIfNeeded: true,
			},
		},
	})
	ctl.SetImpl(func(mode string) error { return applyWindowMode(app, win, mode) }, "overlay")
	return app.Run()
}

// applyWindowMode is called from the authenticated HTTP surface when the shell
// asks to collapse the composer or open the optional details view.
func applyWindowMode(app *application.App, win *application.WebviewWindow, mode string) error {
	if !validWindowMode(mode) {
		return fmt.Errorf("unknown window mode %q", mode)
	}
	switch mode {
	case "overlay", "composer", "expanded":
		width, height := overlayWidth, overlayIdleHeight
		switch mode {
		case "composer":
			height = composerHeight
		case "expanded":
			height = overlayExpandedHeigh
		}
		// Clear the details constraints before shrinking back to the card.
		win.SetMaxSize(0, 0)
		win.SetMinSize(0, 0)
		win.SetResizable(false)
		win.SetAlwaysOnTop(true)
		win.SetSize(width, height)
		positionOverlayTop(app, win, width, height)
		win.Show()
	case "details":
		win.SetMaxSize(0, 0)
		win.SetMinSize(0, 0)
		win.SetResizable(true)
		// Details are supervision, not the always-visible composer.
		win.SetAlwaysOnTop(false)
		win.SetSize(detailsWidth, detailsHeight)
		win.Center()
		win.Show()
	}
	return nil
}

// positionOverlayTop centers the compact card horizontally near the top of the
// current display's work area.
func positionOverlayTop(app *application.App, win *application.WebviewWindow, width, height int) {
	screen := app.Screen.GetPrimary()
	if screen == nil {
		if got, err := win.GetScreen(); err == nil {
			screen = got
		}
	}
	if screen == nil {
		return
	}
	x := screen.WorkArea.X + (screen.WorkArea.Width-width)/2
	y := screen.WorkArea.Y + 14
	win.SetPosition(x, y)
}
