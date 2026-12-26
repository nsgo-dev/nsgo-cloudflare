package cftest

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"time"
)

// dialConnector opens the log of a connector for who has a token for its tunnel.
func (s *Server) dialConnector(token, connectorID string) (stream, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tunnel, ok := strings.CutPrefix(s.grants[token], "/logs/")
	if !ok || s.connectorLogs == nil {
		return nil, errors.New("cftest: no connector's log for this token")
	}
	return s.connectorLogs(tunnel, connectorID)
}

// tunnelLog is the connection to a connector's log: the lines that are due when it is read, of the level asked for and those above.
type tunnelLog struct {
	lines  []map[string]any
	sent   int
	closed chan struct{}
}

func (l *tunnelLog) Read(ctx context.Context) ([]byte, error) {
	wait := time.Duration(0)
	if l.sent >= len(l.lines) {
		wait = 2500 * time.Millisecond
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-l.closed:
		return nil, net.ErrClosed
	case <-time.After(wait):
	}
	line := map[string]any{}
	for k, v := range l.lines[l.sent%len(l.lines)] {
		// cloudflared leaves the lowest level and the connector's own events out.
		if v != "debug" && v != "cloudflared" {
			line[k] = v
		}
	}
	// The first ones are from just before.
	line["time"] = time.Now().Add(-time.Duration(max(len(l.lines)-l.sent, 0)) * 1300 * time.Millisecond).UTC().Format(time.RFC3339)
	l.sent++
	return json.Marshal(map[string]any{"type": "logs", "logs": []any{line}})
}

// Write takes the message that starts the log.
func (l *tunnelLog) Write(_ context.Context, message []byte) error {
	var in struct {
		Type    string `json:"type"`
		Filters struct {
			Level string `json:"level"`
		} `json:"filters"`
	}
	if json.Unmarshal(message, &in) != nil || in.Type != "start_streaming" {
		return errors.New("expected start streaming as first event")
	}
	levels := []string{"debug", "info", "warn", "error"}
	least := slices.Index(levels, in.Filters.Level)
	l.lines = slices.DeleteFunc(slices.Clone(tunnelLines), func(line map[string]any) bool { return slices.Index(levels, line["level"].(string)) < least })
	return nil
}

func (l *tunnelLog) Ping(context.Context) error { return nil }

func (l *tunnelLog) Close() error {
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
	return nil
}

// tunnelLines are what a demo's connector logs, over and over, in cloudflared's words.
var tunnelLines = []map[string]any{
	{"level": "info", "event": "cloudflared", "message": "Registered tunnel connection", "fields": map[string]any{"connIndex": 0, "connection": "5f0f3c52-3d6e-4c0a-9b7e-2f6a1d9c8e41", "ip": "192.0.2.77", "location": "fra08", "protocol": "quic"}},
	{"level": "info", "event": "cloudflared", "message": "Updated to new configuration", "fields": map[string]any{"version": 7}},
	{"level": "debug", "event": "http", "message": "GET https://app.example.com/orders HTTP/1.1", "fields": map[string]any{"connIndex": 0, "content-length": 0, "headers": map[string]any{"Cf-Ipcountry": []string{"DE"}, "User-Agent": []string{"Mozilla/5.0"}}, "host": "app.example.com", "ingressRule": 0, "originService": "http://localhost:8080", "path": "/orders"}},
	{"level": "debug", "event": "http", "message": "200 OK", "fields": map[string]any{"connIndex": 0, "content-length": 5120, "ingressRule": 0, "originService": "http://localhost:8080"}},
	{"level": "error", "event": "http", "fields": map[string]any{"cfRay": "8c1f2a9b3d4e5f60-FRA", "connIndex": 0, "ingressRule": 1, "originService": "https://localhost:8443",
		"error": "Unable to reach the origin service. The service may be down or it may not be responding to traffic from cloudflared: dial tcp 127.0.0.1:8443: connect: connection refused"}},
	{"level": "warn", "event": "cloudflared", "message": "Connection terminated", "fields": map[string]any{"connIndex": 2, "error": "timeout: no recent network activity"}},
}
