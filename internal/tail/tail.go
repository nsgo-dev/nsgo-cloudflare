// Package tail follows the runs of a script, or of a Pages deployment's Functions, as Cloudflare streams them once they ended. The services' clients give the events types of their own.
package tail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/url"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Event is one run. Its fields are those of workers.Event.
type Event struct {
	Time        time.Time
	Trigger     string
	Outcome     string
	Method, URL string
	Status      int
	Subject     string
	Logs        []Log
	Exceptions  []Exception
	CPU, Wall   time.Duration
}

// What an Event's Trigger can be.
const (
	Request = "request"
	Cron    = "cron"
	Alarm   = "alarm"
	Queue   = "queue"
	Email   = "email"
	RPC     = "rpc"
	Tail    = "tail"
	Notice  = "notice"
	Other   = "other"
)

// Log is a line a run wrote to its console.
type Log struct {
	Time  time.Time
	Level string
	Text  string
}

// Exception is an error a run did not catch.
type Exception struct {
	Time          time.Time
	Name, Message string
	Stack         string
}

// protocol is the WebSocket subprotocol of a tail.
const protocol = "trace-v1"

// Made is a tail as Cloudflare made it. Expires is empty when it does not tell.
type Made struct{ ID, URL, Expires string }

// Source makes the tails of one script or deployment, and connects to them.
type Source struct {
	// New must not make a second tail when the answer is lost.
	New    func(ctx context.Context) (Made, error)
	Delete func(ctx context.Context, id string) error
	Dial   func(ctx context.Context, url, protocol string) (socket.Conn, error)
	Upkeep socket.Upkeep
}

// Follow yields the runs as they end, until the loop over it breaks or ctx ends, neither of which is an error. It connects again when the connection drops, and renews the tail before it expires. state, unless nil, hears how the connection stands, on the loop's goroutine; a failure Cloudflare will not take back, or too many of them, ends the loop with its error.
func (s Source) Follow(ctx context.Context, state func(socket.State)) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		if state == nil {
			state = func(socket.State) {}
		}
		err := s.Upkeep.Follow(ctx, state, Refused, func(live func()) error {
			return s.follow(ctx, live, func(e Event) bool { return yield(e, nil) })
		})
		if err != nil {
			yield(Event{}, err)
		}
	}
}

// Refused reports whether err is Cloudflare's last word, as for a script that was deleted, rather than a hitch.
func Refused(err error) bool {
	e, ok := session.AsAPIError(err)
	return ok && e.Status < 500 && session.KindOf(err) != session.KindRateLimited
}

// follow makes one tail, connects to it and yields its events until the connection drops, then deletes it.
func (s Source) follow(ctx context.Context, live func(), yield func(Event) bool) error {
	made, err := s.New(ctx)
	if err != nil {
		return err
	}
	defer func() {
		// The caller is gone by now, and the tail would count against the few Cloudflare allows until it expires.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = s.Delete(ctx, made.ID)
	}()
	dialing, dialed := context.WithTimeout(ctx, 30*time.Second)
	conn, err := s.Dial(dialing, made.URL, protocol)
	dialed()
	if err != nil {
		// Whoever has the tail's address can read the log, so it stays out of the error.
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = &url.Error{Op: ue.Op, URL: "the tail", Err: ue.Err}
		}
		return fmt.Errorf("connecting to the live log: %w", err)
	}
	defer conn.Close()
	// Cloudflare's own client opens with this; without debug the tail tells of runs alone.
	if err := conn.Write(ctx, []byte(`{"debug":false}`)); err != nil {
		return err
	}
	live()

	reading, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	// An expired tail keeps its connection and falls silent, so it is replaced before that.
	if left := time.Until(expiry(made.Expires)) - time.Minute; left > 0 {
		timer := time.AfterFunc(left, func() { stop(socket.ErrRenew) })
		defer timer.Stop()
	}
	return s.Upkeep.Read(reading, conn, func(message []byte) bool {
		event, ok := Parse(message)
		return !ok || yield(event)
	})
}

// expiry is when a tail ends, the zero time when Cloudflare's answer cannot be read, which renews nothing.
func expiry(text string) time.Time {
	t, _ := time.Parse(time.RFC3339, text)
	return t
}

// EventData holds the decoded event payload fields so callers can decode them in a single pass.
type EventData struct {
	Request *struct {
		Method string `json:"method"`
		URL    string `json:"url"`
	} `json:"request"`
	Response struct {
		Status int `json:"status"`
	} `json:"response"`
	Cron           *string         `json:"cron"`
	ScheduledTime  json.RawMessage `json:"scheduledTime"`
	Queue          *string         `json:"queue"`
	RcptTo         *string         `json:"rcptTo"`
	RPCMethod      *string         `json:"rpcMethod"`
	ConsumedEvents json.RawMessage `json:"consumedEvents"`
	Message        *string         `json:"message"`
}

// Parse reads a tail's message, and reports false for one that is none, such as an answer to a command.
func Parse(data []byte) (Event, bool) {
	var in struct {
		Outcome        string     `json:"outcome"`
		Entrypoint     string     `json:"entrypoint"`
		EventTimestamp float64    `json:"eventTimestamp"`
		CPUTime        float64    `json:"cpuTime"`
		WallTime       float64    `json:"wallTime"`
		Event          *EventData `json:"event"`
		Logs           []struct {
			Message   json.RawMessage `json:"message"`
			Level     string          `json:"level"`
			Timestamp float64         `json:"timestamp"`
		} `json:"logs"`
		Exceptions []struct {
			Name      string          `json:"name"`
			Message   json.RawMessage `json:"message"`
			Stack     string          `json:"stack"`
			Timestamp float64         `json:"timestamp"`
		} `json:"exceptions"`
	}
	if json.Unmarshal(data, &in) != nil || in.Outcome == "" && in.Event == nil {
		return Event{}, false
	}
	ms := func(n float64) time.Duration { return time.Duration(n * float64(time.Millisecond)) }
	at := func(n float64) time.Time {
		if n == 0 {
			return time.Time{}
		}
		return time.UnixMilli(int64(n))
	}
	e := Event{Time: at(in.EventTimestamp), Outcome: in.Outcome, CPU: ms(in.CPUTime), Wall: ms(in.WallTime)}
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	e.TellData(in.Event, in.Entrypoint)
	if len(in.Logs) > 0 {
		e.Logs = make([]Log, len(in.Logs))
		for i, l := range in.Logs {
			var parts []json.RawMessage
			var text string
			if msg := bytes.TrimSpace(l.Message); len(msg) > 0 && msg[0] == '[' && json.Unmarshal(msg, &parts) == nil {
				switch len(parts) {
				case 0:
				case 1:
					text = Printed(parts[0])
				default:
					var b strings.Builder
					for j, p := range parts {
						if j > 0 {
							b.WriteByte(' ')
						}
						b.WriteString(Printed(p))
					}
					text = b.String()
				}
			} else {
				text = Printed(l.Message)
			}
			e.Logs[i] = Log{Time: at(l.Timestamp), Level: l.Level, Text: text}
		}
	}
	if len(in.Exceptions) > 0 {
		e.Exceptions = make([]Exception, len(in.Exceptions))
		for i, x := range in.Exceptions {
			e.Exceptions[i] = Exception{Time: at(x.Timestamp), Name: x.Name, Message: Printed(x.Message), Stack: x.Stack}
		}
	}
	return e, true
}

// Tell sets what started the run by which fields its event has, as they carry no type.
func (e *Event) Tell(event json.RawMessage, entrypoint string) {
	var in EventData
	_ = json.Unmarshal(event, &in)
	e.TellData(&in, entrypoint)
}

// TellData sets what started the run from already-decoded event fields.
func (e *Event) TellData(in *EventData, entrypoint string) {
	if in == nil {
		e.Trigger = Other
		return
	}
	switch {
	case in.Request != nil:
		e.Trigger, e.Method, e.URL, e.Status = Request, strings.ToUpper(in.Request.Method), in.Request.URL, in.Response.Status
	case in.Cron != nil:
		e.Trigger, e.Subject = Cron, *in.Cron
	case len(in.ScheduledTime) > 0:
		e.Trigger = Alarm
	case in.Queue != nil:
		e.Trigger, e.Subject = Queue, *in.Queue
	case in.RcptTo != nil:
		e.Trigger, e.Subject = Email, *in.RcptTo
	case in.RPCMethod != nil:
		e.Trigger, e.Subject = RPC, *in.RPCMethod
		if entrypoint != "" {
			e.Subject = entrypoint + "." + e.Subject
		}
	case len(in.ConsumedEvents) > 0:
		e.Trigger = Tail
	case in.Message != nil:
		e.Trigger, e.Subject = Notice, *in.Message
	default:
		e.Trigger = Other
	}
}

// hasJSONWhitespace reports whether raw has any JSON whitespace outside quoted strings.
func hasJSONWhitespace(raw []byte) bool {
	inString := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			if c == '\\' {
				i++
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case ' ', '\t', '\n', '\r':
			return true
		}
	}
	return false
}

// Printed is a value as a console prints it: a string as it is, anything else as JSON.
func Printed(value json.RawMessage) string {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 {
		return string(value)
	}
	if trimmed[0] == '"' {
		if len(trimmed) >= 2 && trimmed[len(trimmed)-1] == '"' {
			inner := trimmed[1 : len(trimmed)-1]
			simple := true
			for i := 0; i < len(inner); i++ {
				if c := inner[i]; c == '\\' || c == '"' || c < 0x20 {
					simple = false
					break
				}
			}
			if simple {
				return string(inner)
			}
		}
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
	}
	// If value has no insignificant whitespace outside strings, json.Compact either produces value verbatim or fails and falls back to string(value).
	if !hasJSONWhitespace(value) {
		return string(value)
	}
	var compact bytes.Buffer
	compact.Grow(len(trimmed))
	if json.Compact(&compact, value) != nil {
		return string(value)
	}
	return compact.String()
}
