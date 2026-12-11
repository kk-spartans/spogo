package daemon

import (
	"testing"
	"time"

	"github.com/steipete/spogo/internal/spotify"
	"github.com/steipete/spogo/internal/state"
)

func testSnapshot() *snapshot {
	return &snapshot{
		At:         time.Now(),
		IsPlaying:  true,
		PositionMS: 1000,
		Volume:     60,
		Repeat:     "off",
		DeviceID:   "device-1",
		DeviceName: "Phone",
		Track: spotify.Item{
			URI:        "spotify:track:aaa",
			ID:         "aaa",
			Name:       "Track A",
			Artists:    []string{"Artist"},
			Album:      "Album",
			DurationMS: 180000,
		},
		ContextURI:  "spotify:album:bbb",
		ContextType: "album",
		ContextName: "Album",
	}
}

func eventTypes(events []state.Event) []string {
	types := make([]string, 0, len(events))
	for _, event := range events {
		types = append(types, event.EventType)
	}
	return types
}

func TestDiffNoOpProducesNothing(t *testing.T) {
	prev := testSnapshot()
	cur := testSnapshot()
	cur.At = prev.At.Add(5 * time.Second)
	cur.PositionMS = prev.PositionMS + 5000
	if events := diffEvents("default", "connect", "poll", prev, cur, 5*time.Second); len(events) != 0 {
		t.Fatalf("unexpected events: %v", eventTypes(events))
	}
}

func TestDiffTrackChangePauseResume(t *testing.T) {
	prev := testSnapshot()
	cur := testSnapshot()
	cur.At = prev.At.Add(3 * time.Second)
	cur.Track = spotify.Item{URI: "spotify:track:ddd", ID: "ddd", Name: "Track D"}
	if events := diffEvents("default", "connect", "poll", prev, cur, 3*time.Second); len(events) != 1 || events[0].EventType != "track.changed" {
		t.Fatalf("track events: %v", eventTypes(events))
	}

	cur = testSnapshot()
	cur.At = prev.At.Add(3 * time.Second)
	cur.IsPlaying = false
	if events := diffEvents("default", "connect", "poll", prev, cur, 3*time.Second); len(events) != 1 || events[0].EventType != "playback.paused" {
		t.Fatalf("pause events: %v", eventTypes(events))
	}

	cur = testSnapshot()
	cur.At = prev.At.Add(3 * time.Second)
	cur.IsPlaying = false
	paused := testSnapshot()
	paused.IsPlaying = false
	paused.At = cur.At.Add(3 * time.Second)
	cur.At = paused.At
	cur.IsPlaying = true
	cur.PositionMS = paused.PositionMS
	if events := diffEvents("default", "connect", "poll", paused, cur, 3*time.Second); len(events) != 1 || events[0].EventType != "playback.resumed" {
		t.Fatalf("resume events: %v", eventTypes(events))
	}
}

func TestDiffSeekDetection(t *testing.T) {
	prev := testSnapshot()

	forward := testSnapshot()
	forward.At = prev.At.Add(5 * time.Second)
	forward.PositionMS = 20000
	events := diffEvents("default", "connect", "poll", prev, forward, 5*time.Second)
	if len(events) != 1 || events[0].EventType != "playback.seek" {
		t.Fatalf("forward seek events: %v", eventTypes(events))
	}
	if events[0].SeekDistanceMS == nil || *events[0].SeekDistanceMS != 14000 {
		t.Fatalf("forward distance = %v", derefInt(events[0].SeekDistanceMS))
	}
	if events[0].SeekAbsMS == nil || *events[0].SeekAbsMS != 14000 {
		t.Fatalf("forward abs = %v", events[0].SeekAbsMS)
	}

	backward := testSnapshot()
	backward.At = prev.At.Add(5 * time.Second)
	backward.PositionMS = 10000
	prev.PositionMS = 60000
	events = diffEvents("default", "connect", "poll", prev, backward, 5*time.Second)
	if len(events) != 1 || events[0].SeekDistanceMS == nil || *events[0].SeekDistanceMS >= 0 {
		t.Fatalf("backward seek: %v", eventTypes(events))
	}
	if *events[0].SeekAbsMS != 55000 {
		t.Fatalf("backward abs = %d", *events[0].SeekAbsMS)
	}

	pausedPrev := testSnapshot()
	pausedPrev.IsPlaying = false
	pausedPrev.PositionMS = 1000
	pausedCur := testSnapshot()
	pausedCur.IsPlaying = false
	pausedCur.At = pausedPrev.At.Add(5 * time.Second)
	pausedCur.PositionMS = 5000
	events = diffEvents("default", "connect", "poll", pausedPrev, pausedCur, 5*time.Second)
	if len(events) != 1 || events[0].EventType != "playback.seek" {
		t.Fatalf("paused seek: %v", eventTypes(events))
	}
}

func TestDiffUnknownPositionSkipsSeek(t *testing.T) {
	prev := testSnapshot()
	prev.PositionMS = 0
	cur := testSnapshot()
	cur.At = prev.At.Add(5 * time.Second)
	cur.PositionMS = 5000
	if events := diffEvents("default", "connect", "dealer_push", prev, cur, 5*time.Second); len(events) != 0 {
		t.Fatalf("missing previous position should not emit seek: %v", eventTypes(events))
	}

	prev = testSnapshot()
	prev.PositionMS = 5000
	cur = testSnapshot()
	cur.At = prev.At.Add(5 * time.Second)
	cur.PositionMS = 0
	if events := diffEvents("default", "connect", "dealer_push", prev, cur, 5*time.Second); len(events) != 0 {
		t.Fatalf("missing current position should not emit seek: %v", eventTypes(events))
	}
}

func TestDiffSmallDriftIgnored(t *testing.T) {
	prev := testSnapshot()
	cur := testSnapshot()
	cur.At = prev.At.Add(5 * time.Second)
	cur.PositionMS = 6200 // expected 6000, drift 200ms
	if events := diffEvents("default", "connect", "poll", prev, cur, 5*time.Second); len(events) != 0 {
		t.Fatalf("unexpected events: %v", eventTypes(events))
	}
}

func TestDiffToggles(t *testing.T) {
	prev := testSnapshot()
	cur := testSnapshot()
	cur.At = prev.At.Add(time.Second)
	cur.PositionMS = prev.PositionMS + 1000
	cur.Volume = 20
	cur.Shuffle = true
	cur.Repeat = "track"
	cur.DeviceID = "device-2"
	cur.DeviceName = "Laptop"
	cur.ContextURI = "spotify:playlist:eee"
	cur.ContextType = "playlist"
	events := diffEvents("default", "connect", "poll", prev, cur, time.Second)
	want := map[string]bool{
		"volume.changed":  true,
		"shuffle.changed": true,
		"repeat.changed":  true,
		"device.changed":  true,
		"context.changed": true,
	}
	if len(events) != len(want) {
		t.Fatalf("events = %v", eventTypes(events))
	}
	for _, event := range events {
		if !want[event.EventType] {
			t.Fatalf("unexpected event %s", event.EventType)
		}
	}
}

func TestQueueContextAndFingerprint(t *testing.T) {
	snap := testSnapshot()
	row := buildQueueContext(snap, "default", "dealer_push")
	if row.ContextURL == nil || *row.ContextURL != "https://open.spotify.com/album/bbb" {
		t.Fatalf("context url = %v", row.ContextURL)
	}
	if row.ContextURI == nil || *row.ContextURI != "spotify:album:bbb" {
		t.Fatalf("context uri = %v", row.ContextURI)
	}
	if row.CurrentTrackURI == nil || *row.CurrentTrackURI != "spotify:track:aaa" {
		t.Fatalf("current track = %v", row.CurrentTrackURI)
	}

	before := queueFingerprint(snap)
	snap.Track.URI = "spotify:track:changed"
	if after := queueFingerprint(snap); after == before {
		t.Fatalf("fingerprint did not change on track change")
	}
	snap.ContextURI = "spotify:playlist:other"
	if after := queueFingerprint(snap); after == before {
		t.Fatalf("fingerprint did not change on context change")
	}
}

func derefInt(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}
