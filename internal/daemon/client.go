package daemon

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// DialTimeout keeps the fallback path fast: a missing daemon must not add
// noticeable latency to one-shot commands.
const DialTimeout = 75 * time.Millisecond

// maxFrameBytes bounds a single NDJSON frame read from the daemon.
const maxFrameBytes = 16 << 20

// Call forwards one CLI invocation to the daemon at socketPath.
//
// handled is false only when the daemon could not be reached; callers should
// then fall back to in-process execution. Once the connection is established,
// errors are reported on stderr and reflected in the returned exit code.
func Call(socketPath string, argv []string, stdout, stderr io.Writer) (code int, handled bool) {
	if socketPath == "" {
		return 1, false
	}
	conn, err := net.DialTimeout("unix", socketPath, DialTimeout)
	if err != nil {
		return 1, false
	}
	defer func() { _ = conn.Close() }()

	req := Request{
		V:         protocolVersion,
		ID:        newRequestID(),
		Argv:      argv,
		StdoutTTY: isTerminal(os.Stdout),
		StderrTTY: isTerminal(os.Stderr),
	}
	if err := encodeRequest(conn, req); err != nil {
		_, _ = fmt.Fprintf(stderr, "spogo: daemon write: %v\n", err)
		return 1, true
	}

	reader := bufio.NewReaderSize(conn, 64<<10)
	dec := json.NewDecoder(reader)
	var exitCode int
	err = decodeResponse(dec, func(frame Response) error {
		if frame.ID != "" && frame.ID != req.ID {
			return nil
		}
		switch frame.Type {
		case frameStdout:
			_, err := io.WriteString(stdout, frame.Data)
			return err
		case frameStderr:
			_, err := io.WriteString(stderr, frame.Data)
			return err
		case frameError:
			_, _ = fmt.Fprintf(stderr, "spogo: %s\n", frame.Message)
			return nil
		case frameExit:
			exitCode = frame.Code
			return nil
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, io.EOF) {
			return exitCode, true
		}
		_, _ = fmt.Fprintf(stderr, "spogo: daemon read: %v\n", err)
		return 1, true
	}
	return exitCode, true
}

func isTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}
