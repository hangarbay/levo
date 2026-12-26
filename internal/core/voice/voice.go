// Package voice implements ascii/core/voice-channel.ascii: live transcription
// is held as an editable draft until finalized; a finalized utterance becomes
// a Start (new task) or Steer (active run, which invalidates tokens); voice
// never grants approvals.
package voice

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/hangarbay/levo/internal/domain"
)

var (
	// ErrNoStartTemplate is returned when a finalized utterance would start a
	// task but no start configuration (zone, budget) is available.
	ErrNoStartTemplate = errors.New("voice: no start template configured")
	// ErrEmptyUtterance is returned when a final utterance has no text.
	ErrEmptyUtterance = errors.New("voice: empty utterance")
)

// Dispatcher receives Start and Steer commands (the session orchestrator).
type Dispatcher interface {
	Start(ctx context.Context, cmd domain.RunCommand) (domain.RunId, error)
	Steer(ctx context.Context, cmd domain.RunCommand) error
}

// Channel is the voice/typed input channel. It is safe for concurrent use.
type Channel struct {
	disp Dispatcher
	// StartTemplate builds the Start command (zone, budget, task) for a goal.
	StartTemplate func(goal string) domain.RunCommand

	mu        sync.Mutex
	listening bool
	drafts    map[string]string
}

// New returns a channel over disp.
func New(disp Dispatcher, startTemplate func(goal string) domain.RunCommand) *Channel {
	return &Channel{disp: disp, StartTemplate: startTemplate, drafts: map[string]string{}}
}

// SetListening starts or stops live listening. Mute/stop calls it with false.
func (c *Channel) SetListening(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listening = on
	if !on {
		c.drafts = map[string]string{}
	}
}

// Listening reports whether the channel is live.
func (c *Channel) Listening() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.listening
}

// Ingest takes a transcription (typed or live voice). A non-final utterance is
// held as an editable draft and issues nothing. A finalized utterance becomes
// a Steer when runID is set, otherwise a Start built from StartTemplate.
// Interim drafts may be revised by calling Ingest again with final=false.
func (c *Channel) Ingest(ctx context.Context, source domain.UtteranceSource, runID *domain.RunId, text string, final bool) (*domain.RunCommand, error) {
	key := "new"
	if runID != nil {
		key = string(*runID)
	}
	c.mu.Lock()
	if !final {
		c.drafts[key] = text
		c.mu.Unlock()
		return nil, nil
	}
	delete(c.drafts, key)
	c.mu.Unlock()

	text = strings.TrimSpace(text)
	if text == "" {
		return nil, ErrEmptyUtterance
	}
	// Voice/typed input never carries approvals: only Start or Steer commands
	// can be produced here.
	if runID != nil {
		note := text
		cmd := domain.RunCommand{Kind: domain.CommandSteer, RunID: runID, Note: &note}
		if c.disp != nil {
			if err := c.disp.Steer(ctx, cmd); err != nil {
				return nil, err
			}
		}
		return &cmd, nil
	}
	if c.StartTemplate == nil {
		return nil, ErrNoStartTemplate
	}
	cmd := c.StartTemplate(text)
	cmd.Kind = domain.CommandStart
	if c.disp != nil {
		if _, err := c.disp.Start(ctx, cmd); err != nil {
			return nil, err
		}
	}
	return &cmd, nil
}

// Draft returns the held interim draft for a run (or "new" when runID is nil).
func (c *Channel) Draft(runID *domain.RunId) (string, bool) {
	key := "new"
	if runID != nil {
		key = string(*runID)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.drafts[key]
	return v, ok
}
