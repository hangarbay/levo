package testkit

import (
	"context"
	"errors"
	"sync"
)

// ErrNoScriptedResponse is returned when the scripted queue is empty.
var ErrNoScriptedResponse = errors.New("testkit: no scripted model response left")

// ScriptedResponse is one queued reply (or error) from the fake model.
type ScriptedResponse struct {
	Text string
	Err  error
}

// ScriptedAdapter is a deterministic stand-in for a model provider adapter
// until model.provider-adapter-spi lands in Phase 2. It replays responses in
// order and records every request it received.
type ScriptedAdapter struct {
	mu        sync.Mutex
	responses []ScriptedResponse
	requests  []string
}

// NewScriptedAdapter returns an adapter preloaded with responses.
func NewScriptedAdapter(responses ...ScriptedResponse) *ScriptedAdapter {
	return &ScriptedAdapter{responses: append([]ScriptedResponse(nil), responses...)}
}

// ScriptedText is a convenience constructor for text-only responses.
func ScriptedText(texts ...string) *ScriptedAdapter {
	responses := make([]ScriptedResponse, len(texts))
	for i, t := range texts {
		responses[i] = ScriptedResponse{Text: t}
	}
	return NewScriptedAdapter(responses...)
}

// Complete returns the next scripted response and records the request.
func (a *ScriptedAdapter) Complete(_ context.Context, request string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requests = append(a.requests, request)
	if len(a.responses) == 0 {
		return "", ErrNoScriptedResponse
	}
	next := a.responses[0]
	a.responses = a.responses[1:]
	return next.Text, next.Err
}

// Requests returns a copy of the requests seen so far.
func (a *ScriptedAdapter) Requests() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.requests...)
}

// Remaining reports how many scripted responses are left.
func (a *ScriptedAdapter) Remaining() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.responses)
}
