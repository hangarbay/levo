package main

import (
	"errors"
	"net/http"
	"strings"
	"sync"
)

// windowControl is the process-local bridge between the HTTP surface and the
// native window implementation. The compact overlay (and its expanded state)
// is the primary window; diagnostic details opt into a larger view.
type windowControl struct {
	mu   sync.Mutex
	mode string
	show func(mode string) error
}

func newWindowControl() *windowControl { return &windowControl{mode: "overlay"} }

func validWindowMode(mode string) bool {
	switch mode {
	case "overlay", "composer", "expanded", "details":
		return true
	}
	return false
}

// SetImpl installs the native window controller. Callers may pass nil to mark
// the controller unavailable (browser fallback).
func (c *windowControl) SetImpl(show func(mode string) error, mode string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.show = show
	if mode != "" {
		c.mode = mode
	}
}

func (c *windowControl) SetUnavailable() {
	c.SetImpl(nil, "overlay")
}

// Show switches the native window between compact overlay, expanded overlay,
// and the optional details view.
func (c *windowControl) Show(mode string) error {
	if !validWindowMode(mode) {
		return errors.New("unknown window mode")
	}
	c.mu.Lock()
	if c.mode == mode && c.show != nil {
		c.mu.Unlock()
		return nil
	}
	show := c.show
	c.mu.Unlock()
	if show == nil {
		return errors.New("window control is unavailable in this surface")
	}
	if err := show(mode); err != nil {
		return err
	}
	c.mu.Lock()
	c.mode = mode
	c.mu.Unlock()
	return nil
}

func (c *windowControl) Mode() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mode
}

// windowAPIHandler exposes the small, non-model window controls on the same
// authenticated loopback surface as the rest of Levo.
type windowAPIHandler struct {
	next    http.Handler
	control *windowControl
	token   string
}

func (h *windowAPIHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/api/window/") {
		h.next.ServeHTTP(w, r)
		return
	}
	if h.token == "" || r.Header.Get("X-Levo-Token") != h.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/api/window/mode":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeWindowMode(w, h.control.Mode())
		return
	case "/api/window/overlay", "/api/window/composer", "/api/window/expanded", "/api/window/details":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		mode := strings.TrimPrefix(r.URL.Path, "/api/window/")
		if err := h.control.Show(mode); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeWindowMode(w, h.control.Mode())
		return
	default:
		http.NotFound(w, r)
	}
}

func writeWindowMode(w http.ResponseWriter, mode string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"mode":"` + mode + `"}`))
}
