package cli

import (
	"context"
	"io"
	"os/signal"
	"syscall"
	"time"

	"github.com/steipete/spogo/internal/app"
	"github.com/steipete/spogo/internal/daemon"
)

// DaemonCmd runs the long-lived per-user daemon in the foreground. Service
// supervision is left to systemd; there are intentionally no start/stop
// subcommands. The watcher is push-driven and performs no periodic polling.
type DaemonCmd struct {
	Socket   string        `help:"Unix socket path." env:"SPOGO_SOCKET"`
	DB       string        `help:"SQLite events database path." env:"SPOGO_DB"`
	LogLevel string        `help:"Log level (debug|info|warn|error)." default:"info" env:"SPOGO_LOG_LEVEL"`
	IdleExit time.Duration `help:"Exit after this long with no clients (0 disables)." default:"0" env:"SPOGO_IDLE_EXIT"`
}

// Run implements the daemon command.
func (cmd *DaemonCmd) Run(appCtx *app.Context) error {
	cfg := daemon.Config{
		SocketPath: cmd.Socket,
		DBPath:     cmd.DB,
		LogLevel:   cmd.LogLevel,
		IdleExit:   cmd.IdleExit,
	}
	ctx, stop := signal.NotifyContext(appCtx.CommandContext(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	exec := daemon.ExecutorFunc(func(ctx context.Context, argv []string, stdout, stderr io.Writer, prepare daemon.PrepareFunc) int {
		if prepare == nil {
			return RunArgs(ctx, argv, stdout, stderr, nil)
		}
		return RunArgs(ctx, argv, stdout, stderr, func(appCtx *app.Context) func() {
			return prepare(appCtx)
		})
	})
	return daemon.Run(ctx, cfg, exec)
}
