package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/steipete/spogo/internal/app"
	"github.com/steipete/spogo/internal/config"
	"github.com/steipete/spogo/internal/spotify"
	"github.com/steipete/spogo/internal/testutil"
)

func TestManagerCachesClientUntilFilesChange(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.toml")
	if err := config.Save(configPath, config.Default()); err != nil {
		t.Fatal(err)
	}
	builds := 0
	manager := NewManager(func(ctx *app.Context) (spotify.API, error) {
		builds++
		return &testutil.SpotifyMock{}, nil
	})
	appCtx, err := app.NewContext(app.Settings{ConfigPath: configPath})
	if err != nil {
		t.Fatal(err)
	}

	first, err := manager.Acquire(appCtx)
	if err != nil {
		t.Fatal(err)
	}
	if first.Client == nil {
		t.Fatalf("expected client")
	}
	first.Release()

	second, err := manager.Acquire(appCtx)
	if err != nil {
		t.Fatal(err)
	}
	second.Release()
	if builds != 1 {
		t.Fatalf("builds = %d, want 1", builds)
	}

	time.Sleep(2 * time.Millisecond)
	if err := os.Chtimes(configPath, time.Now().Add(time.Minute), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	third, err := manager.Acquire(appCtx)
	if err != nil {
		t.Fatal(err)
	}
	third.Release()
	if builds != 2 {
		t.Fatalf("builds = %d, want 2 after config change", builds)
	}
}

func TestManagerClientDoesNotBlockAcquire(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.toml")
	if err := config.Save(configPath, config.Default()); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(func(ctx *app.Context) (spotify.API, error) {
		return &testutil.SpotifyMock{}, nil
	})
	appCtx, err := app.NewContext(app.Settings{ConfigPath: configPath})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Client(appCtx); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		lease, err := manager.Acquire(appCtx)
		if err == nil {
			lease.Release()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("Acquire blocked after Client returned")
	}
}
