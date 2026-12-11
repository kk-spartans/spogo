package state

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// InsertQueueContext stores where playback is coming from. Queue contents are
// intentionally not stored.
func (s *Store) InsertQueueContext(ctx context.Context, snapshot QueueContext) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("nil store")
	}
	ts := snapshot.TS
	if ts.IsZero() {
		ts = time.Now()
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO queue_context (
		ts, profile, source, context_uri, context_type, context_name, context_url,
		current_track_uri
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		ts.UTC().Format(time.RFC3339Nano),
		snapshot.Profile,
		snapshot.Source,
		nullString(snapshot.ContextURI),
		nullString(snapshot.ContextType),
		nullString(snapshot.ContextName),
		nullString(snapshot.ContextURL),
		nullString(snapshot.CurrentTrackURI),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// LatestQueueContextID returns the most recent context id, or 0 when empty.
func (s *Store) LatestQueueContextID(ctx context.Context) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("nil store")
	}
	var id sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT MAX(id) FROM queue_context`).Scan(&id)
	if err != nil {
		return 0, err
	}
	if !id.Valid {
		return 0, nil
	}
	return id.Int64, nil
}
