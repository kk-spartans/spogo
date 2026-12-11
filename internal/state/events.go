package state

import (
	"context"
	"fmt"
	"time"
)

// InsertEvent appends one event row and returns its id.
func (s *Store) InsertEvent(ctx context.Context, e Event) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("nil store")
	}
	ts := e.TS
	if ts.IsZero() {
		ts = time.Now()
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO events (
		ts, profile, engine, event_type, source,
		device_id, device_name, track_uri, track_id,
		position_ms, from_position_ms, to_position_ms, seek_distance_ms, seek_abs_ms,
		from_value, to_value, context_uri, context_type, context_name
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ts.UTC().Format(time.RFC3339Nano),
		e.Profile,
		e.Engine,
		e.EventType,
		e.Source,
		nullString(e.DeviceID),
		nullString(e.DeviceName),
		nullString(e.TrackURI),
		nullString(e.TrackID),
		nullInt(e.PositionMS),
		nullInt(e.FromPositionMS),
		nullInt(e.ToPositionMS),
		nullInt(e.SeekDistanceMS),
		nullInt(e.SeekAbsMS),
		nullString(e.FromValue),
		nullString(e.ToValue),
		nullString(e.ContextURI),
		nullString(e.ContextType),
		nullString(e.ContextName),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// InsertPlaybackSnapshot appends one compact playback row.
func (s *Store) InsertPlaybackSnapshot(ctx context.Context, snapshot PlaybackSnapshot) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("nil store")
	}
	ts := snapshot.TS
	if ts.IsZero() {
		ts = time.Now()
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO playback_snapshots (
		ts, profile, is_playing, shuffle, repeat, volume_percent, position_ms,
		device_id, device_name, device_type, track_uri, track_id,
		context_uri, context_type, context_name
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ts.UTC().Format(time.RFC3339Nano),
		snapshot.Profile,
		boolInt(snapshot.IsPlaying),
		nullBool(snapshot.Shuffle),
		nullString(snapshot.Repeat),
		nullInt(snapshot.VolumePercent),
		nullInt(snapshot.PositionMS),
		nullString(snapshot.DeviceID),
		nullString(snapshot.DeviceName),
		nullString(snapshot.DeviceType),
		nullString(snapshot.TrackURI),
		nullString(snapshot.TrackID),
		nullString(snapshot.ContextURI),
		nullString(snapshot.ContextType),
		nullString(snapshot.ContextName),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func nullString(v *string) any {
	if v == nil || *v == "" {
		return nil
	}
	return *v
}

func nullInt(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func nullBool(v *bool) any {
	if v == nil {
		return nil
	}
	return boolInt(*v)
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
