//go:build desktop

package main

import (
	"fmt"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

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

// runDesktopUI opens the compact floating overlay. The local API and shell are
// already running on uiURL (same origin); the window loads that URL directly so
// all API/SSE traffic stays same-origin. Details are a separate normal window,
// created only when requested, so the overlay never becomes a dashboard.
func runDesktopUI(uiURL, detailsURL string, ctl *windowControl) error {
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
		// The web page paints the rounded card; the window is sized to the card
		// so it does not leave a large invisible blocking surface.
		Width:            overlayWidth,
		Height:           overlayIdleHeight,
		AlwaysOnTop:      true,
		DisableResize:    true,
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
	var detailsWindow *application.WebviewWindow
	showDetails := func() {
		if detailsWindow == nil {
			detailsWindow = app.Window.NewWithOptions(application.WebviewWindowOptions{
				Name:             "details",
				Title:            "Levo details",
				Width:            detailsWidth,
				Height:           detailsHeight,
				MinWidth:         900,
				MinHeight:        620,
				URL:              detailsURL,
				BackgroundColour: application.NewRGB(17, 17, 27),
			})
			detailsWindow.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
				detailsWindow = nil
			})
		}
		detailsWindow.Center()
		detailsWindow.Show()
		detailsWindow.Focus()
	}
	placeOverlay := func(width, height int) {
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
	placeOverlay(overlayWidth, overlayIdleHeight)
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go placeOverlay(overlayWidth, overlayIdleHeight)
	})
	ctl.SetImpl(func(mode string) error {
		switch mode {
		case "details":
			showDetails()
			return nil
		case "overlay", "composer", "expanded":
			if detailsWindow != nil {
				detailsWindow.Hide()
			}
			return applyOverlayMode(win, mode, placeOverlay)
		default:
			return fmt.Errorf("unknown window mode %q", mode)
		}
	}, "overlay")
	return app.Run()
}

// applyOverlayMode changes only the compact overlay's own bounds. It is called
// from the authenticated HTTP surface when the shell needs more or less room.
func applyOverlayMode(win *application.WebviewWindow, mode string, place func(width, height int)) error {
	if !validWindowMode(mode) {
		return fmt.Errorf("unknown window mode %q", mode)
	}
	height := overlayIdleHeight
	switch mode {
	case "composer":
		height = composerHeight
	case "expanded":
		height = overlayExpandedHeigh
	}
	win.SetSize(overlayWidth, height)
	place(overlayWidth, height)
	win.Show()
	return nil
}
