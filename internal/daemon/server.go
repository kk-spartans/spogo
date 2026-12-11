package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/steipete/spogo/internal/app"
	"github.com/steipete/spogo/internal/state"
)

// PrepareFunc injects request-scoped dependencies into the command context and
// returns a cleanup function.
type PrepareFunc func(*app.Context) func()

// Executor runs one CLI invocation. cli.RunArgs implements this shape.
type Executor interface {
	Execute(ctx context.Context, argv []string, stdout, stderr io.Writer, prepare PrepareFunc) int
}

// ExecutorFunc adapts a function to Executor.
type ExecutorFunc func(ctx context.Context, argv []string, stdout, stderr io.Writer, prepare PrepareFunc) int

// Execute implements Executor.
func (f ExecutorFunc) Execute(ctx context.Context, argv []string, stdout, stderr io.Writer, prepare PrepareFunc) int {
	return f(ctx, argv, stdout, stderr, prepare)
}

// Config controls daemon startup.
type Config struct {
	SocketPath     string
	DBPath         string
	LogLevel       string
	IdleExit       time.Duration
	DisableWatcher bool
}

// Run starts the daemon. It blocks until ctx is cancelled or the listener
// fails.
func Run(ctx context.Context, cfg Config, exec Executor) error {
	if exec == nil {
		return errors.New("daemon executor required")
	}
	if cfg.SocketPath == "" {
		cfg.SocketPath = DefaultSocketPath()
	}
	if cfg.DBPath == "" {
		cfg.DBPath = DefaultDBPath()
	}
	logger, err := newLogger(cfg.LogLevel)
	if err != nil {
		return err
	}
	if err := EnsureSocketDir(cfg.SocketPath); err != nil {
		return fmt.Errorf("socket dir: %w", err)
	}
	if err := EnsureDBDir(cfg.DBPath); err != nil {
		return fmt.Errorf("db dir: %w", err)
	}
	store, err := state.Open(cfg.DBPath)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer func() { _ = store.Close() }()

	manager := NewManager(nil)
	watcher := newWatcher(manager, store, logger)
	listener, err := listen(cfg.SocketPath)
	if err != nil {
		return err
	}
	defer func() {
		_ = listener.Close()
		_ = os.Remove(cfg.SocketPath)
	}()

	server := &server{
		socketPath: cfg.SocketPath,
		exec:       exec,
		manager:    manager,
		watcher:    watcher,
		logger:     logger,
		idleExit:   cfg.IdleExit,
	}
	server.lastActivity.Store(time.Now().UnixNano())

	go func() {
		<-ctx.Done()
		_ = listener.Close()
	}()
	if !cfg.DisableWatcher {
		go watcher.Run(ctx)
	}
	if cfg.IdleExit > 0 {
		go server.watchIdle(ctx)
	}
	logger.Info("spogo daemon listening", "socket", cfg.SocketPath, "db", cfg.DBPath)
	err = server.serve(ctx, listener)
	if errors.Is(err, context.Canceled) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func newLogger(level string) (*slog.Logger, error) {
	var slogLevel slog.Level
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "info":
		slogLevel = slog.LevelInfo
	case "debug":
		slogLevel = slog.LevelDebug
	case "warn", "warning":
		slogLevel = slog.LevelWarn
	case "error":
		slogLevel = slog.LevelError
	default:
		return nil, fmt.Errorf("unknown log level %q (use debug|info|warn|error)", level)
	}
	handler := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slogLevel})
	return slog.New(handler), nil
}

type server struct {
	socketPath string
	exec       Executor
	manager    *Manager
	watcher    *Watcher
	logger     *slog.Logger
	idleExit   time.Duration

	lastActivity atomic.Int64
	active       atomic.Int64
}

func (s *server) serve(ctx context.Context, listener net.Listener) error {
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		s.active.Add(1)
		s.lastActivity.Store(time.Now().UnixNano())
		go func() {
			defer s.active.Add(-1)
			defer s.lastActivity.Store(time.Now().UnixNano())
			s.handle(ctx, conn)
		}()
	}
}

func (s *server) watchIdle(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.active.Load() > 0 {
				continue
			}
			last := time.Unix(0, s.lastActivity.Load())
			if time.Since(last) >= s.idleExit {
				s.logger.Info("idle exit", "after", s.idleExit.String())
				_ = os.Remove(s.socketPath)
				os.Exit(0)
			}
		}
	}
}

func (s *server) handle(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	if !peerAllowed(conn) {
		s.logger.Warn("rejected connection from different uid")
		return
	}
	reader := bufio.NewReaderSize(conn, 64<<10)
	line, err := readLine(reader)
	if err != nil {
		s.logger.Debug("read request", "err", err)
		return
	}
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		s.logger.Debug("decode request", "err", err)
		return
	}
	encoder := &frameEncoder{enc: json.NewEncoder(conn)}
	encoder.enc.SetEscapeHTML(false)
	if err := validateRequest(&req); err != nil {
		_ = encoder.write(Response{ID: req.ID, Type: frameError, Message: err.Error()})
		_ = encoder.write(Response{ID: req.ID, Type: frameExit, Code: 1})
		return
	}

	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if req.TimeoutMS > 0 {
		var timeoutCancel context.CancelFunc
		reqCtx, timeoutCancel = context.WithTimeout(reqCtx, time.Duration(req.TimeoutMS)*time.Millisecond)
		defer timeoutCancel()
	}
	go watchDisconnect(conn, cancel)

	stdout := &frameWriter{encoder: encoder, id: req.ID, kind: frameStdout}
	stderr := &frameWriter{encoder: encoder, id: req.ID, kind: frameStderr}

	command, _ := CommandName(req.Argv)
	s.logger.Debug("request", "id", req.ID, "command", command)

	code := s.run(reqCtx, req.Argv, stdout, stderr)
	s.watcher.Kick()
	_ = encoder.write(Response{ID: req.ID, Type: frameExit, Code: code})
}

func (s *server) run(ctx context.Context, argv []string, stdout, stderr io.Writer) (code int) {
	defer func() {
		if recovered := recover(); recovered != nil {
			s.logger.Error("command panic", "panic", fmt.Sprint(recovered))
			_, _ = fmt.Fprintf(stderr, "internal error: %v\n", recovered)
			code = 1
		}
	}()
	prepare := func(appCtx *app.Context) func() {
		if appCtx == nil {
			return nil
		}
		lease, err := s.manager.Acquire(appCtx)
		if err != nil {
			s.logger.Debug("warm client unavailable", "err", err)
			return nil
		}
		appCtx.SetSpotify(lease.Client)
		return lease.Release
	}
	return s.exec.Execute(ctx, argv, stdout, stderr, prepare)
}

func readLine(reader *bufio.Reader) ([]byte, error) {
	line, err := reader.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(line) > maxFrameBytes {
		return nil, fmt.Errorf("request too large")
	}
	if len(line) == 0 {
		return nil, io.EOF
	}
	return line, nil
}

func watchDisconnect(conn net.Conn, cancel context.CancelFunc) {
	buffer := make([]byte, 1)
	for {
		if _, err := conn.Read(buffer); err != nil {
			cancel()
			return
		}
	}
}

type frameEncoder struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func (e *frameEncoder) write(frame Response) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.enc.Encode(frame)
}

type frameWriter struct {
	encoder *frameEncoder
	id      string
	kind    string
}

func (w *frameWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := w.encoder.write(Response{ID: w.id, Type: w.kind, Data: string(p)}); err != nil {
		return 0, err
	}
	return len(p), nil
}
