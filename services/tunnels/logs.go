package tunnels

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/zero_trust"
	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"
	"github.com/tidwall/pretty"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// LogLine is a line of a connector's log.
type LogLine struct {
	Time  time.Time
	Level LogLevel
	// Event is what the line is about: "cloudflared" for the connector itself, or "http", "tcp" or "udp" for traffic through it.
	Event   string
	Message string
	// Fields are what the line says besides, such as the error, by name.
	Fields []LogField
}

// LogField is a named value of a LogLine, in JSON unless it is a string.
type LogField struct {
	Name, Value string
}

// LogLevel is how much a line of a log matters.
type LogLevel string

const (
	// LogDebug lines tell of every request, with its address and headers.
	LogDebug LogLevel = "debug"
	LogInfo  LogLevel = "info"
	LogWarn  LogLevel = "warn"
	LogError LogLevel = "error"
)

// LogOptions choose what Logs follows.
type LogOptions struct {
	// ConnectorID is the connector to follow. Cloudflare picks one when it is empty, which only says enough when the tunnel has a single one.
	ConnectorID string
	// Level leaves out the lines that matter less, already at the connector. Empty leaves out none.
	Level LogLevel
}

// LogState is how the connection to a connector's log stands.
type LogState uint8

const (
	// LogConnecting is before the first connection.
	LogConnecting LogState = iota
	// LogLive hears lines.
	LogLive
	// LogReconnecting lost its connection and tries again. Lines meanwhile are lost.
	LogReconnecting
)

var (
	// ErrLogsBusy is a connector that already sends its log to someone else, which it does for one user at a time.
	ErrLogsBusy = errors.New("someone else is following this connector's log")
	// ErrNoConnector is a connector that Cloudflare does not reach: it stopped, or its cloudflared is too old to send its log.
	ErrNoConnector = errors.New("the connector does not answer")
)

// Socket is the open connection to a connector's log. Its messages are whole, so a fake can be a channel of JSON. It stands for its literal type, so another package can make one without importing this one.
type Socket = socket.Conn

// Dialer connects to url. A connector's log has no WebSocket subprotocol to ask for.
type Dialer func(ctx context.Context, url, protocol string) (Socket, error)

// management is where Cloudflare passes requests on to a tunnel's connectors. The API's reference stops at the token for it: the address, and what is said there, are those of cloudflared's own tail command.
const management = "wss://management.argotunnel.com/logs"

const (
	// closedBusy is the code a connector closes a connection with while it sends its log to someone else.
	closedBusy = 4002
	// statusUnreached is what Cloudflare answers for a connector it has no connection to.
	statusUnreached = 530
)

// Logs follows what a connector of the tunnel logs from now on, until the loop over it breaks or ctx ends, neither of which is an error. It connects again when the connection drops, as it does after an hour. onState, unless nil, hears how the connection stands, on the loop's goroutine; a failure that does not mend itself, or too many of them, ends the loop with its error.
//
// A connector drops lines rather than slow its traffic down, and sends to one user at a time, so leave the loop when nobody looks. Reading a log takes the permission to edit tunnels.
func (c *Client) Logs(ctx context.Context, accountID, id string, o LogOptions, onState func(LogState)) iter.Seq2[LogLine, error] {
	return func(yield func(LogLine, error) bool) {
		state := func(s socket.State) {
			if onState != nil {
				onState(LogState(s))
			}
		}
		final := func(err error) bool {
			e, ok := session.AsAPIError(err)
			return errors.Is(err, ErrLogsBusy) || ok && e.Status < 500 && session.KindOf(err) != session.KindRateLimited
		}
		err := c.upkeep.Follow(ctx, state, final, func(live func()) error {
			return c.follow(ctx, accountID, id, o, live, func(l LogLine) bool { return yield(l, nil) })
		})
		if err != nil {
			yield(LogLine{}, err)
		}
	}
}

// follow makes one connection and yields its lines until it drops.
func (c *Client) follow(ctx context.Context, accountID, id string, o LogOptions, live func(), yield func(LogLine) bool) error {
	params := zero_trust.TunnelCloudflaredManagementNewParams{AccountID: sdk.String(accountID)}
	params.Resources.Value, params.Resources.Present = []zero_trust.TunnelCloudflaredManagementNewParamsResource{zero_trust.TunnelCloudflaredManagementNewParamsResourceLogs}, true
	token, err := c.tunnels.Management.New(ctx, id, params)
	if err != nil {
		return err
	}
	if token == nil || *token == "" {
		return errors.New("Cloudflare returned no token")
	}
	query := url.Values{"access_token": {*token}}
	if o.ConnectorID != "" {
		query.Set("connector_id", o.ConnectorID)
	}
	dialing, dialed := context.WithTimeout(ctx, 30*time.Second)
	conn, err := c.Dial(dialing, management+"?"+query.Encode(), "")
	dialed()
	if err != nil {
		if e, ok := errors.AsType[*socket.StatusError](err); ok && e.Status == statusUnreached {
			return ErrNoConnector
		}
		return fmt.Errorf("connecting to the live log: %w", err)
	}
	defer conn.Close()
	start := map[string]any{"type": "start_streaming"}
	if o.Level != "" {
		start["filters"] = map[string]any{"level": o.Level}
	}
	message, _ := segjson.Marshal(start)
	if err := conn.Write(ctx, message); err != nil {
		return err
	}
	live()
	err = c.upkeep.Read(ctx, conn, func(message []byte) bool {
		for _, l := range parseLines(message) {
			if !yield(l) {
				return false
			}
		}
		return true
	})
	if socket.Closed(err) == closedBusy {
		return ErrLogsBusy
	}
	return err
}

// parseLines reads a connector's message, which holds no lines when it is about something else.
func parseLines(message []byte) []LogLine {
	var in struct {
		Type string `json:"type"`
		Logs []struct {
			Time    string          `json:"time"`
			Level   LogLevel        `json:"level"`
			Event   string          `json:"event"`
			Message string          `json:"message"`
			Fields  json.RawMessage `json:"fields"`
		} `json:"logs"`
	}
	rest, err := segjson.Parse(message, &in, segjson.DontCopyRawMessage)
	if err != nil || len(rest) != 0 || in.Type != "logs" {
		return nil
	}
	lines := make([]LogLine, len(in.Logs))
	for i := range in.Logs {
		l := &in.Logs[i]
		// The lowest level and the connector's own events are the zero values that cloudflared leaves out.
		line := LogLine{Level: cmp.Or(l.Level, LogDebug), Event: cmp.Or(l.Event, "cloudflared"), Message: l.Message}
		if at, err := time.Parse(time.RFC3339, l.Time); err == nil {
			line.Time = at
		} else {
			line.Time = time.Now()
		}
		if len(l.Fields) > 0 {
			if r := gjson.ParseBytes(l.Fields); r.IsObject() {
				r.ForEach(func(k, v gjson.Result) bool {
					line.Fields = append(line.Fields, LogField{Name: k.Str, Value: fieldResultText(v)})
					return true
				})
				if len(line.Fields) > 1 {
					slices.SortFunc(line.Fields, func(a, b LogField) int { return strings.Compare(a.Name, b.Name) })
				}
			}
		}
		lines[i] = line
	}
	return lines
}

// fieldResultText formats an already-parsed JSON field value as a string as it is, and anything else as compact JSON.
func fieldResultText(r gjson.Result) string {
	switch r.Type {
	case gjson.String:
		return r.Str
	case gjson.JSON:
		return string(pretty.UglyInPlace([]byte(r.Raw)))
	default:
		return r.Raw
	}
}
