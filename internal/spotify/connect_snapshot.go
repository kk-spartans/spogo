package spotify

import (
	"context"
	"encoding/json"
	"math/rand"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	dealerReadLimit   = 8 << 20
	dealerBackoffMin  = 500 * time.Millisecond
	dealerBackoffMax  = 30 * time.Second
	dealerHandshakeTO = 10 * time.Second
)

// StateSnapshot is a normalized view of the Spotify connect-state response
// plus the raw payload. Secret material is never included.
type StateSnapshot struct {
	Raw string

	IsPlaying  bool
	PositionMS int
	Shuffle    bool
	Repeat     string

	Volume     int
	DeviceID   string
	DeviceName string
	DeviceType string

	Track Item

	ContextURI  string
	ContextType string
	ContextName string

	Next []Item
	Prev []Item
}

// StateSnapshot fetches the current connect-state and maps the fields the
// daemon needs for diffing and queue capture.
func (c *ConnectClient) StateSnapshot(ctx context.Context) (*StateSnapshot, error) {
	state, err := c.connectState(ctx)
	if err != nil {
		return nil, err
	}
	snapshot := &StateSnapshot{}
	if raw, err := json.Marshal(state.raw); err == nil {
		snapshot.Raw = string(raw)
	}
	player := state.playerState
	if player != nil {
		if paused, ok := player["is_paused"].(bool); ok {
			snapshot.IsPlaying = !paused
		} else {
			snapshot.IsPlaying = getBool(player, "is_playing")
		}
		snapshot.PositionMS = getInt(player, "position_as_of_timestamp")
		if snapshot.PositionMS == 0 {
			snapshot.PositionMS = getInt(player, "position_ms")
		}
		snapshot.Shuffle = getBool(player, "shuffle")
		snapshot.Repeat = getString(player, "repeat_mode")
		if snapshot.Repeat == "" {
			snapshot.Repeat = getString(player, "repeat")
		}
		snapshot.Track = extractPlaybackTrack(player)
		snapshot.ContextURI, snapshot.ContextType, snapshot.ContextName = snapshotContext(player)
		snapshot.Next = snapshotTracks(player, "next_tracks")
		snapshot.Prev = snapshotTracks(player, "prev_tracks")
	}
	for _, device := range mapDevices(state) {
		if !device.Active {
			continue
		}
		snapshot.DeviceID = device.ID
		snapshot.DeviceName = device.Name
		snapshot.DeviceType = device.Type
		snapshot.Volume = device.Volume
		break
	}
	return snapshot, nil
}

func snapshotContext(player map[string]any) (uri, kind, name string) {
	if player == nil {
		return "", "", ""
	}
	uri = getString(player, "context_uri")
	if uri == "" {
		if contextMap, ok := getMap(player, "context"); ok {
			uri = getString(contextMap, "uri")
			if name == "" {
				name = getString(contextMap, "name")
			}
		}
	}
	if uri == "" {
		if value, ok := player["context_uri_string"].(string); ok {
			uri = value
		}
	}
	kind = typeFromURI(uri)
	if meta, ok := getMap(player, "context_metadata"); ok {
		if value := getString(meta, "name"); value != "" {
			name = value
		}
		if name == "" {
			if value := getString(meta, "context_description"); value != "" {
				name = value
			}
		}
		if value := getString(meta, "type"); value != "" && kind == "" {
			kind = value
		}
	}
	if name == "" {
		if meta, ok := getMap(player, "context", "metadata"); ok {
			name = getString(meta, "name")
		}
	}
	return uri, kind, name
}

func snapshotTracks(player map[string]any, key string) []Item {
	entries, ok := player[key].([]any)
	if !ok {
		return nil
	}
	tracks := make([]Item, 0, len(entries))
	for _, entry := range entries {
		if item, ok := extractConnectTrack(entry); ok {
			tracks = append(tracks, item)
		}
	}
	return tracks
}

// Watch keeps a persistent dealer websocket alive and calls onChange whenever
// Spotify pushes something that may change playback state. It reconnects with
// exponential backoff and returns only when ctx is cancelled.
func (c *ConnectClient) Watch(ctx context.Context, onChange func()) {
	backoff := dealerBackoffMin
	for {
		if ctx.Err() != nil {
			return
		}
		started := time.Now()
		err := c.watchOnce(ctx, onChange)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			return
		}
		if time.Since(started) > 30*time.Second {
			backoff = dealerBackoffMin
		}
		jitter := time.Duration(rand.Float64() * float64(backoff) * 0.2)
		timer := time.NewTimer(backoff + jitter)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > dealerBackoffMax {
			backoff = dealerBackoffMax
		}
	}
}

func (c *ConnectClient) watchOnce(ctx context.Context, onChange func()) error {
	auth, err := c.session.auth(ctx)
	if err != nil {
		return err
	}
	url := dealerURL
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
		if strings.HasSuffix(url, "?") || strings.HasSuffix(url, "&") {
			sep = ""
		}
	}
	url += sep + "access_token=" + auth.AccessToken

	timeout := c.client.Timeout
	if timeout <= 0 {
		timeout = dealerHandshakeTO
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	conn, resp, err := websocket.Dial(dialCtx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"User-Agent": []string{defaultUserAgent()},
		},
	})
	cancel()
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	if err != nil {
		return redactedDealerError{err: err, accessToken: auth.AccessToken}
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
	conn.SetReadLimit(dealerReadLimit)

	connectionID, err := readDealerConnectionID(ctx, conn)
	if err != nil {
		return err
	}
	if err := c.registerDevice(ctx, auth, connectionID); err != nil {
		return err
	}
	c.session.mu.Lock()
	c.session.connectionID = connectionID
	c.session.registeredAt = time.Now()
	c.session.dealerActive = true
	c.session.mu.Unlock()
	defer func() {
		c.session.mu.Lock()
		c.session.dealerActive = false
		c.session.mu.Unlock()
	}()

	if onChange != nil {
		onChange()
	}
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		if dealerMessageInteresting(data) && onChange != nil {
			onChange()
		}
	}
}

func readDealerConnectionID(ctx context.Context, conn *websocket.Conn) (string, error) {
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return "", redactedDealerError{err: err}
		}
		var payload map[string]any
		if err := json.Unmarshal(data, &payload); err != nil {
			continue
		}
		headers, ok := payload["headers"].(map[string]any)
		if !ok {
			continue
		}
		for key, value := range headers {
			if !strings.EqualFold(key, "Spotify-Connection-Id") {
				continue
			}
			if id, ok := value.(string); ok && id != "" {
				return id, nil
			}
		}
	}
}

func dealerMessageInteresting(data []byte) bool {
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		return false
	}
	if getString(payload, "type") == "ping" {
		return false
	}
	if uri := getString(payload, "uri"); uri != "" {
		lower := strings.ToLower(uri)
		if strings.Contains(lower, "connect-state") || strings.Contains(lower, "player") ||
			strings.Contains(lower, "cluster") {
			return true
		}
	}
	if _, ok := payload["player_state"]; ok {
		return true
	}
	if _, ok := payload["cluster"]; ok {
		return true
	}
	return false
}
