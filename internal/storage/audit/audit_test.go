package audit_test

import (
	"context"
	"testing"
	"time"

	"github.com/hangarbay/levo/internal/core/eventbus"
	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/storage/audit"
)

func evt(typ domain.RunEventType, at int64, run, task string) domain.RunEvent {
	return domain.RunEvent{Type: typ, At: at, Payload: map[string]string{"run_id": run, "task_id": task}}
}

func TestAudit_TextAlwaysOnScreenshotsOptionalAndExport(t *testing.T) {
	now := int64(1000)
	log := audit.New(func() int64 { return now })
	log.Record(evt(domain.EventTaskStarted, 990, "run-1", "task-1"))
	log.Record(evt(domain.EventTokenConsumed, 995, "run-1", "task-1"))
	log.Record(evt(domain.EventTaskStarted, 996, "run-2", "task-2"))
	if got := len(log.EntriesFor("task-1")); got != 2 {
		t.Fatalf("task-1 text entries = %d, want 2 (text log always on)", got)
	}
	// Screenshots are stored only when policy allows.
	noShots := domain.RetentionPolicy{StoreScreenshots: false, TTLSeconds: 3600}
	log.RecordScreenshot("task-1", "run-1", []byte("png"), noShots)
	if n := log.ScreenshotCountFor("task-1"); n != 0 {
		t.Fatalf("screenshots stored despite policy off: %d", n)
	}
	withShots := domain.RetentionPolicy{StoreScreenshots: true, TTLSeconds: 3600}
	log.RecordScreenshot("task-1", "run-1", []byte("png"), withShots)
	if n := log.ScreenshotCountFor("task-1"); n != 1 {
		t.Fatalf("screenshots = %d, want 1", n)
	}
	// Export covers only the task and honors the same stored records.
	exported := log.Export("task-1")
	if len(exported) != 2 || exported[0].TaskID != "task-1" {
		t.Fatalf("export = %+v", exported)
	}
}

func TestAudit_RetentionPrecedence(t *testing.T) {
	now := int64(10000)
	log := audit.New(func() int64 { return now })
	log.Record(evt(domain.EventTaskStarted, 500, "run-1", "task-1"))     // old
	log.Record(evt(domain.EventActionExecuted, 9900, "run-1", "task-1")) // fresh
	log.Record(evt(domain.EventTaskStarted, 500, "run-2", "task-2"))
	shots := domain.RetentionPolicy{StoreScreenshots: true}
	shots.TTLSeconds = 3600
	log.RecordScreenshot("task-1", "run-1", []byte("png"), shots)
	log.RecordScreenshot("task-2", "run-2", []byte("png"), shots)

	// TTL expiry removes old entries, keeps fresh ones while the task is active.
	removed := log.ApplyRetention("task-1", shots, false)
	if removed != 1 {
		t.Fatalf("ttl removed = %d, want 1", removed)
	}
	if got := len(log.EntriesFor("task-1")); got != 1 {
		t.Fatalf("task-1 entries after ttl = %d, want 1", got)
	}
	// delete_at_task_end wins: at task end both text and screenshots go, even
	// for fresh entries.
	del := domain.RetentionPolicy{StoreScreenshots: true, TTLSeconds: 3600, DeleteAtTaskEnd: true}
	removed = log.ApplyRetention("task-1", del, true)
	if removed != 2 { // 1 text entry + 1 screenshot
		t.Fatalf("delete-at-task-end removed = %d, want 2", removed)
	}
	if len(log.EntriesFor("task-1")) != 0 || log.ScreenshotCountFor("task-1") != 0 {
		t.Fatal("task-1 records survived delete-at-task-end")
	}
	// Other tasks untouched.
	if len(log.EntriesFor("task-2")) != 1 || log.ScreenshotCountFor("task-2") != 1 {
		t.Fatal("retention sweep touched another task")
	}
	if n := log.Wipe("task-2"); n != 2 {
		t.Fatalf("Wipe = %d, want 2", n)
	}
}

func TestAudit_AttachRecordsBusEvents(t *testing.T) {
	bus := eventbus.New()
	log := audit.New(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := log.Attach(ctx, bus, "audit"); err != nil {
		t.Fatal(err)
	}
	if err := bus.Publish(evt(domain.EventTaskStarted, 1, "run-1", "task-1")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for len(log.Entries()) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := log.Entries(); len(got) != 1 || got[0].Event.Type != domain.EventTaskStarted {
		t.Fatalf("entries = %+v", got)
	}
}
