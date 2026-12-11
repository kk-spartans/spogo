package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// SocketEnv overrides the daemon socket path for both the daemon and CLI.
	SocketEnv = "SPOGO_SOCKET"
	// DBEnv overrides the SQLite database path.
	DBEnv = "SPOGO_DB"
	// ModeEnv selects auto|on|off daemon routing for the CLI.
	ModeEnv = "SPOGO_DAEMON"

	socketDirPerm = 0o700
	socketPerm    = 0o600
)

// Mode describes how the CLI should treat the daemon.
type ModeValue string

const (
	ModeAuto ModeValue = "auto"
	ModeOn   ModeValue = "on"
	ModeOff  ModeValue = "off"
)

// Mode resolves the daemon routing mode from SPOGO_DAEMON and --no-daemon.
func Mode(args []string) ModeValue {
	for _, arg := range args {
		if arg == "--no-daemon" {
			return ModeOff
		}
		if arg == "--" {
			break
		}
	}
	if truthyEnv(os.Getenv("SPOGO_NO_DAEMON")) {
		return ModeOff
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv(ModeEnv))) {
	case "off", "false", "0", "disable", "disabled":
		return ModeOff
	case "on", "true", "1", "force", "forced":
		return ModeOn
	case "", "auto":
		return ModeAuto
	default:
		return ModeAuto
	}
}

var proxiedCommands = map[string]struct{}{
	"search": {}, "track": {}, "album": {}, "artist": {}, "playlist": {},
	"show": {}, "episode": {}, "play": {}, "pause": {}, "next": {}, "prev": {},
	"seek": {}, "volume": {}, "shuffle": {}, "repeat": {}, "status": {},
	"queue": {}, "library": {}, "device": {}, "user": {},
}

var valueFlags = map[string]struct{}{
	"config": {}, "profile": {}, "timeout": {}, "market": {}, "language": {},
	"device": {}, "engine": {}, "auth": {}, "spotify-client-id": {},
	"spotify-redirect-uri": {},
}

// CommandName returns the first non-flag token, skipping values of known
// global flags. It returns false when no command can be determined.
func CommandName(args []string) (string, bool) {
	skipNext := false
	for _, arg := range args {
		if skipNext {
			skipNext = false
			continue
		}
		if arg == "--" {
			return "", false
		}
		if strings.HasPrefix(arg, "--") {
			name := strings.TrimPrefix(arg, "--")
			if idx := strings.IndexByte(name, '='); idx >= 0 {
				continue
			}
			if _, ok := valueFlags[name]; ok {
				skipNext = true
			}
			continue
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			continue
		}
		return arg, true
	}
	return "", false
}

// ShouldProxy reports whether args address a command that may be served by the
// daemon. Interactive/local commands (auth, completion, daemon) stay local.
func ShouldProxy(args []string) bool {
	name, ok := CommandName(args)
	if !ok {
		return false
	}
	_, ok = proxiedCommands[name]
	return ok
}

// DefaultSocketPath resolves the Unix socket location.
func DefaultSocketPath() string {
	if path := strings.TrimSpace(os.Getenv(SocketEnv)); path != "" {
		return path
	}
	if dir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); dir != "" {
		return filepath.Join(dir, "spogo", "spogo.sock")
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "spogo", "run", "spogo.sock")
}

// DefaultDBPath resolves the events database location. It lives next to the
// existing spogo auth/config storage (~/.config/spogo).
func DefaultDBPath() string {
	if path := strings.TrimSpace(os.Getenv(DBEnv)); path != "" {
		return path
	}
	if dir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); dir != "" {
		return filepath.Join(dir, "spogo", "events.db")
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "spogo", "events.db")
}

// EnsureSocketDir creates the socket directory with safe permissions.
func EnsureSocketDir(socketPath string) error {
	if socketPath == "" {
		return errors.New("empty socket path")
	}
	dir := filepath.Dir(socketPath)
	if dir == "" || dir == "." {
		return fmt.Errorf("socket path %q has no parent directory", socketPath)
	}
	if err := os.MkdirAll(dir, socketDirPerm); err != nil {
		return err
	}
	if err := os.Chmod(dir, socketDirPerm); err != nil {
		return err
	}
	return nil
}

// EnsureDBDir creates the database parent directory with safe permissions.
func EnsureDBDir(dbPath string) error {
	if dbPath == "" {
		return errors.New("empty db path")
	}
	dir := filepath.Dir(dbPath)
	if dir == "" || dir == "." {
		return nil
	}
	if err := os.MkdirAll(dir, socketDirPerm); err != nil {
		return err
	}
	return os.Chmod(dir, socketDirPerm)
}

func truthyEnv(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on", "force", "forced":
		return true
	default:
		return false
	}
}
