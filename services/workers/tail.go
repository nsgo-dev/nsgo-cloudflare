package workers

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

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfworkers "github.com/cloudflare/cloudflare-go/v7/workers"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Event is one run of a script, as a tail tells of it once the run ended.
type Event struct {
	Time time.Time
	// Trigger is what started the run.
	Trigger Trigger
	// Outcome is "ok", or how the run failed: "exception", "exceededCpu", "exceededMemory", "canceled" when the client left, and others.
	Outcome string
	// Method, URL and Status are a request's. Status is 0 when Cloudflare does not tell it. Cloudflare hides what looks like a secret in the URL.
	Method, URL string
	Status      int
	// Subject names what started another trigger's run: a cron expression, a queue, a recipient, an RPC method. For TriggerNotice it is Cloudflare's message.
	Subject    string
	Logs       []Log
	Exceptions []Exception
	// CPU and Wall are how long the run computed and took, 0 when Cloudflare does not tell.
	CPU, Wall time.Duration
}

// Failed reports whether the run ended by an exception or a limit rather than by itself or its client.
func (e Event) Failed() bool {
	switch e.Outcome {
	case "ok", "canceled", "responseStreamDisconnected", "":
		return len(e.Exceptions) > 0
	}
	return true
}

// Trigger is what starts a script.
type Trigger string

const (
	TriggerRequest Trigger = "request"
	TriggerCron    Trigger = "cron"
	TriggerAlarm   Trigger = "alarm"
	TriggerQueue   Trigger = "queue"
	TriggerEmail   Trigger = "email"
	TriggerRPC     Trigger = "rpc"
	TriggerTail    Trigger = "tail"
	// TriggerNotice is no run but a word of the tail itself, such as that it leaves out events of a busy script.
	TriggerNotice Trigger = "notice"
	// TriggerOther is one this package does not know.
	TriggerOther Trigger = "other"
)

// Log is a line a run wrote to its console.
type Log struct {
	Time time.Time
	// Level is "debug", "info", "log", "warn" or "error".
	Level string
	Text  string
}

// Exception is an error a run did not catch.
type Exception struct {
	Time          time.Time
	Name, Message string
	Stack         string
}

// TailState is how a tail's connection stands.
type TailState uint8

const (
	// TailConnecting is before the first connection.
	TailConnecting TailState = iota
	// TailLive hears events.
	TailLive
	// TailReconnecting lost its connection and tries again. Events meanwhile are lost.
	TailReconnecting
)

// tailProtocol is the WebSocket subprotocol of a tail.
const tailProtocol = "trace-v1"

// Socket is the open connection of a tail. Its messages are whole, so a fake can be a channel of JSON. It stands for its literal type, so another package can make one without importing this one.
type Socket = socket.Conn

// Dialer connects to url, asking for the WebSocket subprotocol a tail speaks.
type Dialer func(ctx context.Context, url, protocol string) (Socket, error)

// Tail follows the script's runs as they end, until the loop over it breaks or ctx ends, neither of which is an error. It connects again when the connection drops, and renews the tail before it expires. onState, unless nil, hears how the connection stands, on the loop's goroutine; a failure Cloudflare will not take back, or too many of them, ends the loop with its error.
//
//	for event, err := range client.Tail(ctx, account, "api", nil) {
//		if err != nil {
//			return err
//		}
//		fmt.Println(event.Method, event.URL, event.Outcome)
//	}
//
// Cloudflare lets ten tails follow a script at once, so leave the loop when nobody looks.
func (c *Client) Tail(ctx context.Context, accountID, script string, onState func(TailState)) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		state := func(s socket.State) {
			if onState != nil {
				onState(TailState(s))
			}
		}
		err := c.upkeep.Follow(ctx, state, refused, func(live func()) error {
			return c.follow(ctx, accountID, script, live, func(e Event) bool { return yield(e, nil) })
		})
		if err != nil {
			yield(Event{}, err)
		}
	}
}

// refused reports whether err is Cloudflare's last word, as for a script that was deleted, rather than a hitch.
func refused(err error) bool {
	e, ok := session.AsAPIError(err)
	return ok && e.Status < 500 && session.KindOf(err) != session.KindRateLimited
}

// follow makes one tail, connects to it and yields its events until the connection drops, then deletes it.
func (c *Client) follow(ctx context.Context, accountID, script string, live func(), yield func(Event) bool) error {
	made, err := c.scripts.Tail.New(ctx, script, cfworkers.ScriptTailNewParams{AccountID: cloudflare.F(accountID)}, session.Once())
	if err != nil {
		return err
	}
	defer func() {
		// The caller is gone by now, and the tail would count against the script's ten until it expires.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_, _ = c.scripts.Tail.Delete(ctx, script, made.ID, cfworkers.ScriptTailDeleteParams{AccountID: cloudflare.F(accountID)})
	}()
	dialing, dialed := context.WithTimeout(ctx, 30*time.Second)
	conn, err := c.Dial(dialing, made.URL, tailProtocol)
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
	if left := time.Until(expiry(made.ExpiresAt)) - time.Minute; left > 0 {
		timer := time.AfterFunc(left, func() { stop(socket.ErrRenew) })
		defer timer.Stop()
	}
	return c.upkeep.Read(reading, conn, func(message []byte) bool {
		event, ok := parseEvent(message)
		return !ok || yield(event)
	})
}

// expiry is when a tail ends, the zero time when Cloudflare's answer cannot be read, which renews nothing.
func expiry(text string) time.Time {
	t, _ := time.Parse(time.RFC3339, text)
	return t
}

// parseEvent reads a tail's message, and reports false for one that is none, such as an answer to a command.
func parseEvent(data []byte) (Event, bool) {
	var in struct {
		Outcome        string          `json:"outcome"`
		Entrypoint     string          `json:"entrypoint"`
		EventTimestamp float64         `json:"eventTimestamp"`
		CPUTime        float64         `json:"cpuTime"`
		WallTime       float64         `json:"wallTime"`
		Event          json.RawMessage `json:"event"`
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
	if json.Unmarshal(data, &in) != nil || in.Outcome == "" && len(in.Event) == 0 {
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
	e.trigger(in.Event, in.Entrypoint)
	for _, l := range in.Logs {
		var parts []json.RawMessage
		if json.Unmarshal(l.Message, &parts) != nil {
			parts = []json.RawMessage{l.Message}
		}
		words := make([]string, len(parts))
		for i, p := range parts {
			words[i] = printed(p)
		}
		e.Logs = append(e.Logs, Log{Time: at(l.Timestamp), Level: l.Level, Text: strings.Join(words, " ")})
	}
	for _, x := range in.Exceptions {
		e.Exceptions = append(e.Exceptions, Exception{Time: at(x.Timestamp), Name: x.Name, Message: printed(x.Message), Stack: x.Stack})
	}
	return e, true
}

// trigger tells what started the run by which fields its event has, as they carry no type.
func (e *Event) trigger(event json.RawMessage, entrypoint string) {
	var in struct {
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
	_ = json.Unmarshal(event, &in)
	switch {
	case in.Request != nil:
		e.Trigger, e.Method, e.URL, e.Status = TriggerRequest, strings.ToUpper(in.Request.Method), in.Request.URL, in.Response.Status
	case in.Cron != nil:
		e.Trigger, e.Subject = TriggerCron, *in.Cron
	case len(in.ScheduledTime) > 0:
		e.Trigger = TriggerAlarm
	case in.Queue != nil:
		e.Trigger, e.Subject = TriggerQueue, *in.Queue
	case in.RcptTo != nil:
		e.Trigger, e.Subject = TriggerEmail, *in.RcptTo
	case in.RPCMethod != nil:
		e.Trigger, e.Subject = TriggerRPC, *in.RPCMethod
		if entrypoint != "" {
			e.Subject = entrypoint + "." + e.Subject
		}
	case len(in.ConsumedEvents) > 0:
		e.Trigger = TriggerTail
	case in.Message != nil:
		e.Trigger, e.Subject = TriggerNotice, *in.Message
	default:
		e.Trigger = TriggerOther
	}
}

// printed is a value as a console prints it: a string as it is, anything else as JSON.
func printed(value json.RawMessage) string {
	var s string
	if json.Unmarshal(value, &s) == nil && string(value) != "null" {
		return s
	}
	var compact bytes.Buffer
	if json.Compact(&compact, value) != nil {
		return string(value)
	}
	return compact.String()
}
