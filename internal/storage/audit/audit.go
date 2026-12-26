// Package audit implements ascii/storage/audit-log.ascii: the text log is
// always on for runs, screenshots are optional (already redacted by the
// caller), and retention precedence is delete_at_task_end over ttl_seconds.
package audit

import (
	"context"
	"sync"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/domain"
)

// Entry is one audit record. Screenshots are stored separately and only when
// the policy allows them.
type Entry struct {
	RunID  domain.RunId
	TaskID domain.TaskId
	Event  domain.RunEvent
}

// Log is an in-memory audit log (persistence through local-store is a later
// phase concern; the contract surface is identical).
type Log struct {
	mu          sync.Mutex
	entries     []Entry
	screenshots map[string][]byte // taskID + "|" + runID -> redacted PNG
	runTask     map[domain.RunId]domain.TaskId
	now         func() int64
}

// New returns an empty audit log. now defaults to time.Now.
func New(now func() int64) *Log {
	if now == nil {
		now = func() int64 { return time.Now().Unix() }
	}
	return &Log{screenshots: map[string][]byte{}, runTask: map[domain.RunId]domain.TaskId{}, now: now}
}

// Record appends the text entry for evt. The text log is always on while a run
// is active; task_id and run_id are read from the event payload.
func (l *Log) Record(evt domain.RunEvent) {
	e := Entry{
		RunID:  domain.RunId(evt.Payload["run_id"]),
		TaskID: domain.TaskId(evt.Payload["task_id"]),
		Event:  evt,
	}
	if e.RunID == "" && e.TaskID != "" {
		e.RunID = domain.RunId(e.TaskID)
	}
	l.mu.Lock()
	// Learn run -> task attribution from events that carry both (TaskStarted),
	// then attribute later events of the same run.
	if e.RunID != "" && e.TaskID != "" {
		l.runTask[e.RunID] = e.TaskID
	} else if e.TaskID == "" && e.RunID != "" {
		e.TaskID = l.runTask[e.RunID]
	}
	l.entries = append(l.entries, e)
	l.mu.Unlock()
}

// Attach subscribes to the event bus and records every event until ctx is
// done.
func (l *Log) Attach(ctx context.Context, bus *eventbus.Bus, subscriberID string) error {
	ch, err := bus.Subscribe(subscriberID, eventbus.Options{Audit: true})
	if err != nil {
		return err
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case evt, ok := <-ch:
				if !ok {
					return
				}
				l.Record(evt)
			}
		}
	}()
	return nil
}

// RecordScreenshot stores an already-redacted screenshot only when the task's
// retention policy allows screenshots. It is a no-op otherwise.
func (l *Log) RecordScreenshot(taskID domain.TaskId, runID domain.RunId, redactedPNG []byte, policy domain.RetentionPolicy) {
	if !policy.StoreScreenshots || len(redactedPNG) == 0 {
		return
	}
	l.mu.Lock()
	l.screenshots[string(taskID)+"|"+string(runID)] = append([]byte(nil), redactedPNG...)
	l.mu.Unlock()
}

// Entries returns a copy of all text entries.
func (l *Log) Entries() []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Entry(nil), l.entries...)
}

// EntriesFor returns text entries for one task.
func (l *Log) EntriesFor(taskID domain.TaskId) []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Entry
	for _, e := range l.entries {
		if e.TaskID == taskID {
			out = append(out, e)
		}
	}
	return out
}

// ScreenshotCountFor reports stored screenshots for a task.
func (l *Log) ScreenshotCountFor(taskID domain.TaskId) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for k := range l.screenshots {
		if len(k) > len(taskID) && k[:len(taskID)] == string(taskID) {
			n++
		}
	}
	return n
}

// Export returns a copy of the task's entries (redaction already applied).
func (l *Log) Export(taskID domain.TaskId) []Entry { return l.EntriesFor(taskID) }

// Wipe removes every text entry and screenshot for the task and returns how
// many records were removed.
func (l *Log) Wipe(taskID domain.TaskId) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.entries[:0]
	removed := 0
	for _, e := range l.entries {
		if e.TaskID == taskID {
			removed++
			continue
		}
		kept = append(kept, e)
	}
	l.entries = append([]Entry(nil), kept...)
	for k := range l.screenshots {
		if len(k) > len(taskID) && k[:len(taskID)] == string(taskID) {
			delete(l.screenshots, k)
			removed++
		}
	}
	return removed
}

// ApplyRetention enforces the retention policy for one task:
// delete_at_task_end wins over ttl_seconds and removes text entries and
// screenshots immediately; otherwise entries older than ttl_seconds are
// removed. It returns the number of removed records.
func (l *Log) ApplyRetention(taskID domain.TaskId, policy domain.RetentionPolicy, taskEnded bool) int {
	if policy.DeleteAtTaskEnd && taskEnded {
		return l.Wipe(taskID)
	}
	cutoff := l.now() - policy.TTLSeconds
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.entries[:0]
	removed := 0
	for _, e := range l.entries {
		if e.TaskID == taskID && e.Event.At < cutoff {
			removed++
			continue
		}
		kept = append(kept, e)
	}
	l.entries = append([]Entry(nil), kept...)
	if policy.TTLSeconds <= 0 {
		for k := range l.screenshots {
			if len(k) > len(taskID) && k[:len(taskID)] == string(taskID) {
				delete(l.screenshots, k)
				removed++
			}
		}
	}
	return removed
}
