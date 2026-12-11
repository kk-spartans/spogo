package daemon

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/steipete/spogo/internal/state"
)

func newTestWatcher(t *testing.T) (*Watcher, *state.Store) {
	t.Helper()
	store, err := state.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return newWatcher(nil, store, logger), store
}

func TestWatcherBaselineThenPush(t *testing.T) {
	watcher, store := newTestWatcher(t)
	ctx := context.Background()

	base := testSnapshot()
	base.At = time.Now()
	watcher.apply(ctx, "dealer_push", "default", "connect", base)

	countRows := func(table string) int {
		var count int
		if err := store.DB().QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if countRows("events") != 0 {
		t.Fatalf("baseline should not emit events")
	}
	if countRows("playback_snapshots") != 1 {
		t.Fatalf("baseline snapshot rows = %d", countRows("playback_snapshots"))
	}
	if countRows("queue_context") != 1 {
		t.Fatalf("baseline context rows = %d", countRows("queue_context"))
	}

	// A second push with identical state must write nothing.
	same := testSnapshot()
	same.At = base.At.Add(2 * time.Second)
	watcher.apply(ctx, "dealer_push", "default", "connect", same)
	if countRows("events") != 0 || countRows("playback_snapshots") != 1 || countRows("queue_context") != 1 {
		t.Fatalf("no-op push wrote rows: events=%d snapshots=%d context=%d",
			countRows("events"), countRows("playback_snapshots"), countRows("queue_context"))
	}

	// A track change emits track.changed, one snapshot, and one context row.
	changed := testSnapshot()
	changed.At = base.At.Add(3 * time.Second)
	changed.Track.URI = "spotify:track:ddd"
	changed.Track.ID = "ddd"
	changed.PositionMS = 0
	watcher.apply(ctx, "dealer_push", "default", "connect", changed)
	if countRows("events") != 1 {
		t.Fatalf("events = %d", countRows("events"))
	}
	if countRows("playback_snapshots") != 2 {
		t.Fatalf("snapshots = %d", countRows("playback_snapshots"))
	}
	if countRows("queue_context") != 2 {
		t.Fatalf("context rows = %d", countRows("queue_context"))
	}
	var eventType string
	if err := store.DB().QueryRow(`SELECT event_type FROM events ORDER BY id DESC LIMIT 1`).Scan(&eventType); err != nil {
		t.Fatal(err)
	}
	if eventType != "track.changed" {
		t.Fatalf("event type = %s", eventType)
	}
}
