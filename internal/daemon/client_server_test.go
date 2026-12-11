package daemon

import (
	"bytes"
	"context"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/steipete/spogo/internal/app"
)

func startTestServer(t *testing.T, exec Executor) string {
	t.Helper()
	dir := t.TempDir()
	socket := filepath.Join(dir, "spogo.sock")
	db := filepath.Join(dir, "events.db")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{
			SocketPath:     socket,
			DBPath:         db,
			LogLevel:       "error",
			DisableWatcher: true,
		}, exec)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			_ = err
		case <-time.After(2 * time.Second):
		}
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := net.Dial("unix", socket); err == nil {
			return socket
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("daemon did not start listening")
	return ""
}

func TestServerRoundTripPreservesStreamsAndExitCode(t *testing.T) {
	exec := ExecutorFunc(func(ctx context.Context, argv []string, stdout, stderr io.Writer, prepare PrepareFunc) int {
		_, _ = stdout.Write([]byte("hello out\n"))
		_, _ = stderr.Write([]byte("hello err\n"))
		return 7
	})
	socket := startTestServer(t, exec)
	var out, errOut bytes.Buffer
	code, handled := Call(socket, []string{"status"}, &out, &errOut)
	if !handled {
		t.Fatalf("expected handled")
	}
	if code != 7 {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(out.String(), "hello out") {
		t.Fatalf("stdout = %q", out.String())
	}
	if !strings.Contains(errOut.String(), "hello err") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestServerPrepareInjectsAndReleases(t *testing.T) {
	released := make(chan struct{}, 1)
	exec := ExecutorFunc(func(ctx context.Context, argv []string, stdout, stderr io.Writer, prepare PrepareFunc) int {
		appCtx := &app.Context{}
		release := prepare(appCtx)
		if release == nil {
			t.Errorf("expected release function")
			return 1
		}
		release()
		released <- struct{}{}
		return 0
	})
	socket := startTestServer(t, exec)
	var out, errOut bytes.Buffer
	code, handled := Call(socket, []string{"status"}, &out, &errOut)
	if !handled || code != 0 {
		t.Fatalf("handled=%v code=%d err=%s", handled, code, errOut.String())
	}
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatalf("prepare was not called")
	}
}

func TestCallUnavailableDaemonFallsBack(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "missing.sock")
	code, handled := Call(socket, []string{"status"}, &bytes.Buffer{}, &bytes.Buffer{})
	if handled {
		t.Fatalf("expected unhandled for missing daemon")
	}
	if code == 0 {
		t.Fatalf("expected non-zero fallback code")
	}
}

func TestServerRejectsRecursiveDaemon(t *testing.T) {
	exec := ExecutorFunc(func(ctx context.Context, argv []string, stdout, stderr io.Writer, prepare PrepareFunc) int {
		t.Errorf("executor should not run")
		return 0
	})
	socket := startTestServer(t, exec)
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := encodeRequest(conn, Request{V: protocolVersion, ID: "recursive", Argv: []string{"daemon"}}); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 4096)
	n, err := conn.Read(buffer)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(buffer[:n]), "recursive daemon") {
		t.Fatalf("unexpected response: %s", buffer[:n])
	}
}
