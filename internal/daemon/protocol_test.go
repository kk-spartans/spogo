package daemon

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestRequestRoundTrip(t *testing.T) {
	var buffer bytes.Buffer
	req := Request{V: protocolVersion, ID: "abc", Argv: []string{"status", "--json"}}
	if err := encodeRequest(&buffer, req); err != nil {
		t.Fatalf("encode: %v", err)
	}
	if !bytes.HasSuffix(buffer.Bytes(), []byte("\n")) {
		t.Fatalf("expected newline-terminated NDJSON")
	}
	dec := json.NewDecoder(&buffer)
	var decoded Request
	if err := dec.Decode(&decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.ID != "abc" || len(decoded.Argv) != 2 || decoded.V != protocolVersion {
		t.Fatalf("unexpected request: %+v", decoded)
	}
}

func TestDecodeResponseStream(t *testing.T) {
	stream := bytes.NewBufferString(
		`{"id":"1","type":"stdout","data":"hello"}` + "\n" +
			`{"id":"1","type":"stderr","data":"oops"}` + "\n" +
			`{"id":"1","type":"exit","code":3}` + "\n",
	)
	var frames []Response
	err := decodeResponse(json.NewDecoder(stream), func(frame Response) error {
		frames = append(frames, frame)
		return nil
	})
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(frames) != 3 {
		t.Fatalf("frames = %d", len(frames))
	}
	if frames[0].Type != frameStdout || frames[0].Data != "hello" {
		t.Fatalf("stdout frame: %+v", frames[0])
	}
	if frames[2].Type != frameExit || frames[2].Code != 3 {
		t.Fatalf("exit frame: %+v", frames[2])
	}
}

func TestValidateRequest(t *testing.T) {
	valid := Request{V: protocolVersion, ID: "id", Argv: []string{"status"}}
	if err := validateRequest(&valid); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	cases := []Request{
		{V: 99, ID: "id", Argv: []string{"status"}},
		{V: protocolVersion, Argv: []string{"status"}},
		{V: protocolVersion, ID: "id"},
		{V: protocolVersion, ID: "id", Argv: []string{"daemon"}},
	}
	for _, tc := range cases {
		if err := validateRequest(&tc); err == nil {
			t.Fatalf("expected rejection: %+v", tc)
		}
	}
}

func TestCommandNameAndProxy(t *testing.T) {
	cases := []struct {
		args    []string
		command string
		proxy   bool
	}{
		{[]string{"status"}, "status", true},
		{[]string{"--json", "status"}, "status", true},
		{[]string{"--profile", "work", "status"}, "status", true},
		{[]string{"--profile=work", "status"}, "status", true},
		{[]string{"auth", "status"}, "auth", false},
		{[]string{"completion", "bash"}, "completion", false},
		{[]string{"daemon"}, "daemon", false},
		{[]string{"--help"}, "", false},
		{[]string{}, "", false},
	}
	for _, tc := range cases {
		name, ok := CommandName(tc.args)
		if name != tc.command {
			t.Fatalf("%v: command = %q, want %q", tc.args, name, tc.command)
		}
		if ok != (tc.command != "") {
			t.Fatalf("%v: ok = %v", tc.args, ok)
		}
		if ShouldProxy(tc.args) != tc.proxy {
			t.Fatalf("%v: proxy = %v, want %v", tc.args, !tc.proxy, tc.proxy)
		}
	}
}

func TestMode(t *testing.T) {
	t.Setenv(ModeEnv, "")
	if Mode(nil) != ModeAuto {
		t.Fatalf("default mode")
	}
	if Mode([]string{"--no-daemon", "status"}) != ModeOff {
		t.Fatalf("--no-daemon")
	}
	t.Setenv(ModeEnv, "off")
	if Mode(nil) != ModeOff {
		t.Fatalf("env off")
	}
	t.Setenv(ModeEnv, "on")
	if Mode(nil) != ModeOn {
		t.Fatalf("env on")
	}
	t.Setenv(ModeEnv, "bogus")
	if Mode(nil) != ModeAuto {
		t.Fatalf("unknown env should fall back to auto")
	}
}
