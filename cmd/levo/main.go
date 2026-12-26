// Command levo is the app entry point: no arguments opens the desktop window;
// subcommands are serve and version.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/hangarbay/levo/internal/app"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/autodriver"
	"github.com/hangarbay/levo/internal/surfaces/httpapi"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "0.0.0-dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Println("levo", version)
			return
		case "serve":
			if err := serve(os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, "levo serve:", err)
				os.Exit(1)
			}
			return
		case "desktop":
			if err := desktop(os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, "levo desktop:", err)
				os.Exit(1)
			}
			return
		case "-h", "--help", "help":
			fmt.Printf("levo %s - no arguments opens the desktop app; subcommands: serve, version\n", version)
			return
		default:
			if strings.HasPrefix(os.Args[1], "-") {
				if err := desktop(os.Args[1:]); err != nil {
					fmt.Fprintln(os.Stderr, "levo:", err)
					os.Exit(1)
				}
				return
			}
			fmt.Printf("levo %s - unknown command %q; no arguments opens the desktop app\n", version, os.Args[1])
			os.Exit(2)
		}
	}
	if err := desktop(nil); err != nil {
		fmt.Fprintln(os.Stderr, "levo:", err)
		os.Exit(1)
	}
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8787", "listen address (loopback only)")
	db := fs.String("db", "levo.db", "path to the SQLite store")
	modelURL := fs.String("model-url", "http://127.0.0.1:11434", "loopback OpenAI-compatible model endpoint")
	model := fs.String("model", "llama3", "model id")
	provider := fs.String("provider", "ollama", "provider id")
	token := fs.String("token", "", "API token (random when empty)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *token == "" {
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return err
		}
		*token = hex.EncodeToString(b[:])
	}
	ctx := context.Background()
	a, err := app.New(ctx, app.Config{
		StorePath: *db, Driver: autodriver.New(), ProviderID: domain.ProviderId(*provider), ModelID: domain.ModelId(*model), ModelURL: *modelURL, Now: time.Now,
	})
	if err != nil {
		return err
	}
	defer a.Store.Close()
	srv, err := httpapi.New(a, *token)
	if err != nil {
		return err
	}
	if a.ModelUnavailable != nil {
		fmt.Fprintf(os.Stderr, "warning: no model reachable at %s (%v); runs cannot step until it is started\n", *modelURL, a.ModelUnavailable)
	}
	fmt.Printf("levo local surface: http://%s/?token=%s\n", *addr, *token)
	return http.ListenAndServe(*addr, srv.Handler())
}
