package daemon

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/steipete/spogo/internal/app"
	"github.com/steipete/spogo/internal/config"
	"github.com/steipete/spogo/internal/spotify"
)

// ClientBuilder constructs a spotify client for a request context. Tests can
// replace it; production uses the regular app.Context factory.
type ClientBuilder func(*app.Context) (spotify.API, error)

// Manager keeps warm spotify clients alive between requests. Entries are keyed
// by the effective profile settings and invalidated when auth-relevant files
// change on disk.
type Manager struct {
	build ClientBuilder

	mu      sync.Mutex
	entries map[string]*entry
}

type entry struct {
	mu     sync.Mutex
	client spotify.API
	stamp  fileStamp
}

// Lease is an exclusive handle to a warm client. Release must be called when
// the command finishes.
type Lease struct {
	Client spotify.API

	release func()
}

// Release unlocks the entry. Safe to call more than once.
func (l *Lease) Release() {
	if l == nil {
		return
	}
	if l.release != nil {
		l.release()
		l.release = nil
	}
}

// NewManager builds a manager using the supplied client builder.
func NewManager(build ClientBuilder) *Manager {
	if build == nil {
		build = func(ctx *app.Context) (spotify.API, error) {
			return ctx.Spotify()
		}
	}
	return &Manager{
		build:   build,
		entries: make(map[string]*entry),
	}
}

// Acquire locks the warm client for the request's profile and rebuilds it when
// the underlying files changed. The returned lease must be released.
func (m *Manager) Acquire(ctx *app.Context) (*Lease, error) {
	if m == nil || ctx == nil {
		return nil, errors.New("nil manager or context")
	}
	e := m.entry(cacheKey(ctx))
	e.mu.Lock()
	if err := m.ensure(ctx, e); err != nil {
		e.mu.Unlock()
		return nil, err
	}
	return &Lease{Client: e.client, release: e.mu.Unlock}, nil
}

// Client returns the warm client without holding the command lock. It is used
// by the background watcher, which must not block user commands.
func (m *Manager) Client(ctx *app.Context) (spotify.API, error) {
	if m == nil || ctx == nil {
		return nil, errors.New("nil manager or context")
	}
	e := m.entry(cacheKey(ctx))
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := m.ensure(ctx, e); err != nil {
		return nil, err
	}
	return e.client, nil
}

func (m *Manager) entry(key string) *entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[key]
	if e == nil {
		e = &entry{}
		m.entries[key] = e
	}
	return e
}

func (m *Manager) ensure(ctx *app.Context, e *entry) error {
	stamp := fileStamps(ctx)
	if e.client != nil && e.stamp == stamp {
		return nil
	}
	client, err := m.build(ctx)
	if err != nil {
		return err
	}
	e.client = client
	e.stamp = stamp
	return nil
}

type fileStamp struct {
	configSize int64
	configMod  int64
	cookieSize int64
	cookieMod  int64
	oauthSize  int64
	oauthMod   int64
}

func fileStamps(ctx *app.Context) fileStamp {
	cookiePath := strings.TrimSpace(ctx.Profile.CookiePath)
	if cookiePath == "" {
		cookiePath = config.CookiePath(ctx.ConfigPath, ctx.ProfileKey)
	}
	return fileStamp{
		configSize: statSize(ctx.ConfigPath), configMod: statMod(ctx.ConfigPath),
		cookieSize: statSize(cookiePath), cookieMod: statMod(cookiePath),
		oauthSize: statSize(config.OAuthTokenPath(ctx.ConfigPath, ctx.ProfileKey)), oauthMod: statMod(config.OAuthTokenPath(ctx.ConfigPath, ctx.ProfileKey)),
	}
}

func statSize(path string) int64 {
	if path == "" {
		return 0
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func statMod(path string) int64 {
	if path == "" {
		return 0
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.ModTime().UnixNano()
}

func cacheKey(ctx *app.Context) string {
	profile := ctx.Profile
	parts := []string{
		ctx.ConfigPath,
		ctx.ProfileKey,
		profile.Engine,
		profile.Auth,
		profile.Market,
		profile.Language,
		profile.Device,
		profile.SpotifyClientID,
		profile.SpotifyRedirectURI,
		profile.CookiePath,
		profile.Browser,
		profile.BrowserProfile,
		strconv.FormatBool(ctx.Settings.Verbose),
	}
	return strings.Join(parts, "\x00")
}
