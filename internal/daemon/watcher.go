package daemon

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/steipete/spogo/internal/app"
	"github.com/steipete/spogo/internal/spotify"
	"github.com/steipete/spogo/internal/state"
)

const (
	dealerRetryDelay = 5 * time.Second
	authRetryDelay   = 15 * time.Second
	pushDebounce     = 150 * time.Millisecond
)

// Watcher keeps playback state warm and records diffs into SQLite. It is
// push-driven: dealer notifications (and RPC commands) kick a reconciliation
// that fetches connect-state once. There is no periodic polling.
type Watcher struct {
	mgr *Manager
	db  *state.Store
	log *slog.Logger

	kick chan struct{}

	mu sync.Mutex
	st watchState
}

type watchState struct {
	prev    *snapshot
	prevAt  time.Time
	queueFP string
	failed  bool
}

type stateSnapshotter interface {
	StateSnapshot(context.Context) (*spotify.StateSnapshot, error)
}

type stateWatcher interface {
	Watch(context.Context, func())
}

func newWatcher(mgr *Manager, db *state.Store, log *slog.Logger) *Watcher {
	return &Watcher{
		mgr:  mgr,
		db:   db,
		log:  log,
		kick: make(chan struct{}, 1),
	}
}

// Kick asks the watcher to reconcile as soon as possible. Duplicate kicks are
// coalesced.
func (w *Watcher) Kick() {
	if w == nil {
		return
	}
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

// Run starts the dealer loop and the push-driven reconcile worker.
func (w *Watcher) Run(ctx context.Context) {
	go w.dealer(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.kick:
			// Coalesce bursts of dealer pushes into one state fetch.
			timer := time.NewTimer(pushDebounce)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			for {
				select {
				case <-w.kick:
					continue
				default:
				}
				break
			}
			w.reconcile(ctx, "dealer_push")
		}
	}
}

func (w *Watcher) dealer(ctx context.Context) {
	for ctx.Err() == nil {
		appCtx, err := w.appContext(ctx)
		if err != nil {
			w.log.Debug("watcher: context", "err", err)
			sleepContext(ctx, authRetryDelay)
			continue
		}
		client, err := w.mgr.Client(appCtx)
		if err != nil {
			w.recordFailure()
			w.log.Debug("watcher: client unavailable", "err", err)
			sleepContext(ctx, authRetryDelay)
			continue
		}
		watcher, ok := client.(stateWatcher)
		if !ok {
			// Engines without a dealer stream only reconcile when a command
			// runs. Wait for the profile to change rather than polling.
			sleepContext(ctx, authRetryDelay)
			continue
		}
		w.clearFailure()
		w.log.Info("dealer watch starting", "profile", appCtx.ProfileKey)
		watchCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			watcher.Watch(watchCtx, w.Kick)
		}()
		select {
		case <-ctx.Done():
			cancel()
			<-done
			return
		case <-done:
			cancel()
		}
		sleepContext(ctx, dealerRetryDelay)
	}
}

func (w *Watcher) reconcile(ctx context.Context, source string) {
	appCtx, err := w.appContext(ctx)
	if err != nil {
		w.log.Debug("watcher: context", "err", err)
		return
	}
	client, err := w.mgr.Client(appCtx)
	if err != nil {
		w.recordFailure()
		w.log.Debug("watcher: client unavailable", "err", err)
		return
	}
	w.clearFailure()
	now := time.Now()
	var snap *snapshot
	if snapshotter, ok := client.(stateSnapshotter); ok {
		stateSnap, err := snapshotter.StateSnapshot(ctx)
		if err != nil {
			w.log.Debug("watcher: state snapshot", "err", err)
			return
		}
		snap = fromSpotifySnapshot(now, stateSnap)
	} else {
		status, err := client.Playback(ctx)
		if err != nil {
			w.log.Debug("watcher: playback", "err", err)
			return
		}
		snap = fromPlaybackStatus(now, status)
	}
	if snap == nil {
		return
	}
	w.apply(ctx, source, appCtx.ProfileKey, engineName(appCtx), snap)
}

func (w *Watcher) apply(ctx context.Context, source, profile, engine string, cur *snapshot) {
	if w.db == nil || cur == nil {
		return
	}

	w.mu.Lock()
	st := w.st
	baseline := st.prev == nil
	var elapsed time.Duration
	if !baseline {
		elapsed = cur.At.Sub(st.prevAt)
	}
	var events []state.Event
	if !baseline {
		events = diffEvents(profile, engine, source, st.prev, cur, elapsed)
	}
	fingerprint := queueFingerprint(cur)
	contextChanged := baseline || fingerprint != st.queueFP
	if contextChanged {
		st.queueFP = fingerprint
	}
	st.prev = cur
	st.prevAt = cur.At
	w.st = st
	w.mu.Unlock()

	if baseline || len(events) > 0 {
		if _, err := w.db.InsertPlaybackSnapshot(ctx, playbackSnapshot(profile, cur)); err != nil {
			w.log.Warn("watcher: insert playback snapshot", "err", err)
		}
	}
	for _, event := range events {
		if _, err := w.db.InsertEvent(ctx, event); err != nil {
			w.log.Warn("watcher: insert event", "err", err)
		}
	}
	if contextChanged {
		row := buildQueueContext(cur, profile, source)
		if _, err := w.db.InsertQueueContext(ctx, row); err != nil {
			w.log.Warn("watcher: insert queue context", "err", err)
		}
	}
	if len(events) > 0 {
		w.log.Debug("events stored", "count", len(events), "source", source)
	}
}

func (w *Watcher) appContext(ctx context.Context) (*app.Context, error) {
	appCtx, err := app.NewContext(app.Settings{})
	if err != nil {
		return nil, err
	}
	appCtx.SetCommandContext(ctx)
	return appCtx, nil
}

func (w *Watcher) recordFailure() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.st.failed {
		return
	}
	w.st.failed = true
	w.log.Info("watcher waiting for Spotify auth")
}

func (w *Watcher) clearFailure() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.st.failed = false
}

func engineName(appCtx *app.Context) string {
	if appCtx == nil {
		return "connect"
	}
	engine := appCtx.Profile.Engine
	if engine == "" {
		return "connect"
	}
	return engine
}

func playbackSnapshot(profile string, s *snapshot) state.PlaybackSnapshot {
	return state.PlaybackSnapshot{
		TS:            s.At,
		Profile:       profile,
		IsPlaying:     s.IsPlaying,
		Shuffle:       state.BoolPtr(s.Shuffle),
		Repeat:        state.StringPtr(s.Repeat),
		VolumePercent: intPtr(s.Volume),
		PositionMS:    intPtr(s.PositionMS),
		DeviceID:      state.StringPtr(s.DeviceID),
		DeviceName:    state.StringPtr(s.DeviceName),
		DeviceType:    state.StringPtr(s.DeviceType),
		TrackURI:      state.StringPtr(s.Track.URI),
		TrackID:       state.StringPtr(s.Track.ID),
		ContextURI:    state.StringPtr(s.ContextURI),
		ContextType:   state.StringPtr(s.ContextType),
		ContextName:   state.StringPtr(s.ContextName),
	}
}

func sleepContext(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
