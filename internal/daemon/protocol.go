package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
)

const protocolVersion = 1

// Frame types exchanged over the Unix socket.
const (
	frameStdout = "stdout"
	frameStderr = "stderr"
	frameExit   = "exit"
	frameError  = "error"
)

// Request is one CLI invocation sent to the daemon as a single JSON line.
type Request struct {
	V         int      `json:"v"`
	ID        string   `json:"id"`
	Argv      []string `json:"argv"`
	TimeoutMS int64    `json:"timeout_ms,omitempty"`
	StdoutTTY bool     `json:"stdout_tty,omitempty"`
	StderrTTY bool     `json:"stderr_tty,omitempty"`
	NoDaemon  bool     `json:"no_daemon,omitempty"`
}

// Response is one NDJSON frame streamed back to the CLI.
type Response struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Data    string `json:"data,omitempty"`
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

func newRequestID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "0"
	}
	return hex.EncodeToString(raw[:])
}

func encodeRequest(w io.Writer, req Request) error {
	if req.V == 0 {
		req.V = protocolVersion
	}
	if req.ID == "" {
		req.ID = newRequestID()
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(req)
}

func decodeResponse(dec *json.Decoder, onFrame func(Response) error) error {
	for {
		var frame Response
		if err := dec.Decode(&frame); err != nil {
			return err
		}
		if err := onFrame(frame); err != nil {
			return err
		}
		if frame.Type == frameExit {
			return nil
		}
	}
}

func validateRequest(req *Request) error {
	if req.V != protocolVersion {
		return fmt.Errorf("unsupported protocol version %d", req.V)
	}
	if req.ID == "" {
		return fmt.Errorf("missing request id")
	}
	if len(req.Argv) == 0 {
		return fmt.Errorf("empty argv")
	}
	command, _ := CommandName(req.Argv)
	if command == "daemon" {
		return fmt.Errorf("refusing recursive daemon invocation")
	}
	return nil
}
