package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/hangarbay/levo/internal/app"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/autodriver"
	"github.com/hangarbay/levo/internal/surfaces/desktopui"
	"github.com/hangarbay/levo/internal/surfaces/httpapi"
)

func desktop(args []string) error {
	fs := flag.NewFlagSet("desktop", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:0", "loopback address (port 0 picks a free port)")
	db := fs.String("db", "", "path to the SQLite store (default: user config dir)")
	modelURL := fs.String("model-url", "http://127.0.0.1:11434", "loopback OpenAI-compatible model endpoint")
	model := fs.String("model", "llama3", "model id")
	provider := fs.String("provider", "ollama", "provider id")
	token := fs.String("token", "", "API token (random when empty)")
	noBrowser := fs.Bool("no-browser", false, "print the URL without opening a window")
	if err := fs.Parse(args); err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		return err
	}
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return errors.New("desktop: --addr must be a loopback address")
	}
	if *token == "" {
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return err
		}
		*token = hex.EncodeToString(b[:])
	}
	dbPath := *db
	if dbPath == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		dir := filepath.Join(base, "levo")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		dbPath = filepath.Join(dir, "desktop.db")
	}
	assets, err := desktopui.FS()
	if err != nil {
		return err
	}
	ctx := context.Background()
	a, err := app.New(ctx, app.Config{
		StorePath: dbPath, Driver: autodriver.New(),
		ProviderID: domain.ProviderId(*provider), ModelID: domain.ModelId(*model),
		ModelURL: *modelURL, Now: time.Now,
	})
	if err != nil {
		return err
	}
	defer a.Store.Close()
	if a.ModelUnavailable != nil {
		fmt.Fprintf(os.Stderr, "warning: no model reachable at %s (%v); runs cannot step until it is started\n", *modelURL, a.ModelUnavailable)
	}
	srv, err := httpapi.NewWithFrontend(a, *token, desktopui.Handler(assets))
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	baseURL := "http://" + ln.Addr().String()
	uiURL := baseURL + "/#token=" + url.QueryEscape(*token)
	go func() { _ = http.Serve(ln, srv.Handler()) }()
	fmt.Printf("levo desktop: %s\n", uiURL)
	if !*noBrowser {
		if err := openDesktopWindow(uiURL); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not open a window (%v); open %s\n", err, uiURL)
		}
	}
	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-sigCtx.Done()
	return nil
}

// openDesktopWindow opens the local UI in an app-mode window when a Chromium
// browser is installed, and otherwise in the default browser.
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
