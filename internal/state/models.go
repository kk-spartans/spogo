package state

import "time"

// Event is one observed playback state change. Only identifiers and compact
// state are stored; richer metadata is fetched from Spotify on demand.
type Event struct {
	TS        time.Time
	Profile   string
	Engine    string
	EventType string
	Source    string

	DeviceID   *string
	DeviceName *string

	TrackURI *string
	TrackID  *string

	PositionMS     *int64
	FromPositionMS *int64
	ToPositionMS   *int64
	SeekDistanceMS *int64
	SeekAbsMS      *int64

	FromValue *string
	ToValue   *string

	ContextURI  *string
	ContextType *string
	ContextName *string
}

// PlaybackSnapshot is a compact normalized playback state row.
type PlaybackSnapshot struct {
	TS            time.Time
	Profile       string
	IsPlaying     bool
	Shuffle       *bool
	Repeat        *string
	VolumePercent *int64
	PositionMS    *int64

	DeviceID   *string
	DeviceName *string
	DeviceType *string

	TrackURI *string
	TrackID  *string

	ContextURI  *string
	ContextType *string
	ContextName *string
}

// QueueContext records where playback is coming from and the track that was
// playing when it was observed. Queue contents are intentionally not stored.
type QueueContext struct {
	TS              time.Time
	Profile         string
	Source          string
	ContextURI      *string
	ContextType     *string
	ContextName     *string
	ContextURL      *string
	CurrentTrackURI *string
}

// StringPtr returns a pointer to s, or nil when empty.
func StringPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Int64Ptr returns a pointer to v.
func Int64Ptr(v int64) *int64 {
	return &v
}

// BoolPtr returns a pointer to v.
func BoolPtr(v bool) *bool {
	return &v
}
