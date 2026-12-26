package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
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
		ModelURL: *modelURL, Now: time.Now, OpenBrowser: openExternalURL,
	})
	if err != nil {
		return err
	}
	defer a.Store.Close()
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	baseURL := "http://" + ln.Addr().String()
	uiURL := baseURL + "/#token=" + url.QueryEscape(*token)
	detailsURL := baseURL + "/?view=details#token=" + url.QueryEscape(*token)
	boot, err := json.Marshal(map[string]string{"baseUrl": baseURL, "token": *token})
	if err != nil {
		return err
	}
	srv, err := httpapi.NewWithFrontend(a, *token, desktopui.BootstrapHandler(assets, "window.__LEVO_BOOTSTRAP__="+string(boot)+";"))
	if err != nil {
		return err
	}
	windowCtl := newWindowControl()
	handler := &windowAPIHandler{next: srv.Handler(), control: windowCtl, token: *token}
	go func() { _ = http.Serve(ln, handler) }()
	fmt.Printf("levo desktop: %s\n", uiURL)
	if *noBrowser {
		waitForShutdown()
		return nil
	}
	return runDesktopUI(uiURL, detailsURL, windowCtl)
}

func waitForShutdown() {
	ctx := context.Background()
	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-sigCtx.Done()
}
