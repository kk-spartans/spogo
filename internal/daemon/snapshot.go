package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/steipete/spogo/internal/spotify"
	"github.com/steipete/spogo/internal/state"
)

// seekTolerance is the amount of drift tolerated before a position jump is
// treated as a real seek rather than playback progress.
const seekToleranceMS = 2000

type snapshot struct {
	At time.Time

	IsPlaying  bool
	PositionMS int
	Shuffle    bool
	Repeat     string

	Volume     int
	DeviceID   string
	DeviceName string
	DeviceType string

	Track spotify.Item

	ContextURI  string
	ContextType string
	ContextName string
}

func snapshotAt(now time.Time) time.Time {
	if now.IsZero() {
		return time.Now()
	}
	return now
}

func fromSpotifySnapshot(now time.Time, source *spotify.StateSnapshot) *snapshot {
	if source == nil {
		return nil
	}
	return &snapshot{
		At:          snapshotAt(now),
		IsPlaying:   source.IsPlaying,
		PositionMS:  source.PositionMS,
		Shuffle:     source.Shuffle,
		Repeat:      source.Repeat,
		Volume:      source.Volume,
		DeviceID:    source.DeviceID,
		DeviceName:  source.DeviceName,
		DeviceType:  source.DeviceType,
		Track:       source.Track,
		ContextURI:  source.ContextURI,
		ContextType: source.ContextType,
		ContextName: source.ContextName,
	}
}

func fromPlaybackStatus(now time.Time, status spotify.PlaybackStatus) *snapshot {
	snap := &snapshot{
		At:         snapshotAt(now),
		IsPlaying:  status.IsPlaying,
		PositionMS: status.ProgressMS,
		Shuffle:    status.Shuffle,
		Repeat:     status.Repeat,
		Volume:     status.Device.Volume,
		DeviceID:   status.Device.ID,
		DeviceName: status.Device.Name,
		DeviceType: status.Device.Type,
	}
	if status.Item != nil {
		snap.Track = *status.Item
	}
	return snap
}

// diffEvents compares two snapshots and returns the events worth recording.
// No-op diffs produce no events.
func diffEvents(profile, engine, source string, prev, cur *snapshot, elapsed time.Duration) []state.Event {
	if prev == nil || cur == nil {
		return nil
	}
	var events []state.Event
	base := func(kind string) state.Event {
		return state.Event{
			TS:          cur.At,
			Profile:     profile,
			Engine:      engine,
			EventType:   kind,
			Source:      source,
			DeviceID:    state.StringPtr(cur.DeviceID),
			DeviceName:  state.StringPtr(cur.DeviceName),
			TrackURI:    state.StringPtr(cur.Track.URI),
			TrackID:     state.StringPtr(cur.Track.ID),
			ContextURI:  state.StringPtr(cur.ContextURI),
			ContextType: state.StringPtr(cur.ContextType),
			ContextName: state.StringPtr(cur.ContextName),
		}
	}

	trackChanged := prev.Track.URI != cur.Track.URI && cur.Track.URI != ""
	if trackChanged {
		event := base("track.changed")
		event.FromValue = state.StringPtr(prev.Track.URI)
		event.ToValue = state.StringPtr(cur.Track.URI)
		events = append(events, event)
	}

	if prev.IsPlaying != cur.IsPlaying {
		if cur.IsPlaying {
			events = append(events, base("playback.resumed"))
		} else {
			events = append(events, base("playback.paused"))
		}
	}

	// Some clients omit position_as_of_timestamp in partial connect-state
	// pushes (it arrives as 0). A 0 position is "unknown", not a seek, so
	// skip detection unless both sides carry a usable position.
	if !trackChanged && prev.IsPlaying == cur.IsPlaying && prev.Track.URI != "" && prev.Track.URI == cur.Track.URI &&
		prev.PositionMS > 0 && cur.PositionMS > 0 {
		expected := int64(0)
		if prev.IsPlaying {
			expected = elapsed.Milliseconds()
			if expected < 0 {
				expected = 0
			}
		}
		delta := int64(cur.PositionMS) - int64(prev.PositionMS)
		if absInt64(delta-expected) > seekToleranceMS {
			event := base("playback.seek")
			fromPosition := prev.PositionMS + int(expected)
			distance := int64(cur.PositionMS - fromPosition)
			event.PositionMS = intPtr(cur.PositionMS)
			event.FromPositionMS = intPtr(fromPosition)
			event.ToPositionMS = intPtr(cur.PositionMS)
			event.SeekDistanceMS = intPtr(int(distance))
			event.SeekAbsMS = intPtr(int(absInt64(distance)))
			events = append(events, event)
		}
	}

	if prev.Volume != cur.Volume {
		event := base("volume.changed")
		event.FromValue = state.StringPtr(fmt.Sprintf("%d", prev.Volume))
		event.ToValue = state.StringPtr(fmt.Sprintf("%d", cur.Volume))
		events = append(events, event)
	}
	if prev.Shuffle != cur.Shuffle {
		event := base("shuffle.changed")
		event.FromValue = state.StringPtr(boolString(prev.Shuffle))
		event.ToValue = state.StringPtr(boolString(cur.Shuffle))
		events = append(events, event)
	}
	if prev.Repeat != cur.Repeat {
		event := base("repeat.changed")
		event.FromValue = state.StringPtr(prev.Repeat)
		event.ToValue = state.StringPtr(cur.Repeat)
		events = append(events, event)
	}
	if prev.DeviceID != cur.DeviceID && cur.DeviceID != "" {
		event := base("device.changed")
		event.FromValue = state.StringPtr(deviceValue(prev))
		event.ToValue = state.StringPtr(deviceValue(cur))
		events = append(events, event)
	}
	if prev.ContextURI != cur.ContextURI && cur.ContextURI != "" {
		event := base("context.changed")
		event.FromValue = state.StringPtr(prev.ContextURI)
		event.ToValue = state.StringPtr(cur.ContextURI)
		events = append(events, event)
	}
	return events
}

func deviceValue(s *snapshot) string {
	if s == nil {
		return ""
	}
	if s.DeviceName != "" {
		return s.DeviceName
	}
	return s.DeviceID
}

func boolString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func intPtr(v int) *int64 {
	value := int64(v)
	return &value
}

// queueFingerprint identifies the context/current-track pair. It changes on
// every track change, which is exactly when queue context is recorded.
func queueFingerprint(s *snapshot) string {
	if s == nil {
		return ""
	}
	hash := sha256.New()
	_, _ = hash.Write([]byte(s.ContextURI))
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write([]byte(s.Track.URI))
	return hex.EncodeToString(hash.Sum(nil))
}

func buildQueueContext(s *snapshot, profile, source string) state.QueueContext {
	return state.QueueContext{
		TS:              s.At,
		Profile:         profile,
		Source:          source,
		ContextURI:      state.StringPtr(s.ContextURI),
		ContextType:     state.StringPtr(s.ContextType),
		ContextName:     state.StringPtr(s.ContextName),
		ContextURL:      state.StringPtr(contextURL(s.ContextURI)),
		CurrentTrackURI: state.StringPtr(s.Track.URI),
	}
}

func contextURL(uri string) string {
	if uri == "" {
		return ""
	}
	parts := strings.Split(uri, ":")
	if len(parts) != 3 || parts[0] != "spotify" {
		return ""
	}
	switch parts[1] {
	case "playlist":
		return "https://open.spotify.com/playlist/" + parts[2]
	case "album":
		return "https://open.spotify.com/album/" + parts[2]
	case "artist":
		return "https://open.spotify.com/artist/" + parts[2]
	case "show":
		return "https://open.spotify.com/show/" + parts[2]
	case "episode":
		return "https://open.spotify.com/episode/" + parts[2]
	}
	return ""
}
