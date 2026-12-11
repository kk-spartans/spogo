package state

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestStoreMigratesAndPersistsEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InsertEvent(context.Background(), Event{
		TS:             time.Now(),
		Profile:        "default",
		Engine:         "connect",
		EventType:      "playback.seek",
		Source:         "dealer_push",
		TrackURI:       StringPtr("spotify:track:abc"),
		FromPositionMS: Int64Ptr(1000),
		ToPositionMS:   Int64Ptr(9000),
		SeekDistanceMS: Int64Ptr(8000),
		SeekAbsMS:      Int64Ptr(8000),
		ContextURI:     StringPtr("spotify:album:xyz"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	var (
		eventType string
		distance  int64
	)
	if err := reopened.DB().QueryRow(`SELECT event_type, seek_distance_ms FROM events ORDER BY id DESC LIMIT 1`).Scan(&eventType, &distance); err != nil {
		t.Fatal(err)
	}
	if eventType != "playback.seek" || distance != 8000 {
		t.Fatalf("row = %s / %d", eventType, distance)
	}
}

func TestQueueContextStoresOnlyContext(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if _, err := store.InsertQueueContext(ctx, QueueContext{
		TS:              time.Now(),
		Profile:         "default",
		Source:          "dealer_push",
		ContextURI:      StringPtr("spotify:playlist:p1"),
		ContextType:     StringPtr("playlist"),
		ContextURL:      StringPtr("https://open.spotify.com/playlist/p1"),
		CurrentTrackURI: StringPtr("spotify:track:t1"),
	}); err != nil {
		t.Fatal(err)
	}
	id, err := store.LatestQueueContextID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if id == 0 {
		t.Fatalf("expected context id")
	}
	var uri, track string
	if err := store.DB().QueryRow(`SELECT context_uri, current_track_uri FROM queue_context WHERE id = ?`, id).Scan(&uri, &track); err != nil {
		t.Fatal(err)
	}
	if uri != "spotify:playlist:p1" || track != "spotify:track:t1" {
		t.Fatalf("row = %s / %s", uri, track)
	}
}

func TestSchemaHasNoQueueItemsOrRawColumns(t *testing.T) {
	store := openTestStore(t)
	rows, err := store.DB().Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	tables := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables[name] = true
	}
	if tables["queue_items"] || tables["queue_snapshots"] {
		t.Fatalf("queue contents tables should not exist: %v", tables)
	}
	for _, table := range []string{"events", "playback_snapshots", "queue_context"} {
		if !tables[table] {
			t.Fatalf("missing table %s", table)
		}
	}
}
