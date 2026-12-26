package workers

import (
	"context"
	"iter"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfworkers "github.com/cloudflare/cloudflare-go/v7/workers"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/tail"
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
	source := tail.Source{
		New: func(ctx context.Context) (tail.Made, error) {
			made, err := c.scripts.Tail.New(ctx, script, cfworkers.ScriptTailNewParams{AccountID: cloudflare.F(accountID)}, session.Once())
			if err != nil {
				return tail.Made{}, err
			}
			return tail.Made{ID: made.ID, URL: made.URL, Expires: made.ExpiresAt}, nil
		},
		Delete: func(ctx context.Context, id string) error {
			_, err := c.scripts.Tail.Delete(ctx, script, id, cfworkers.ScriptTailDeleteParams{AccountID: cloudflare.F(accountID)})
			return err
		},
		Dial: c.Dial, Upkeep: c.upkeep,
	}
	return func(yield func(Event, error) bool) {
		state := func(s socket.State) {
			if onState != nil {
				onState(TailState(s))
			}
		}
		for e, err := range source.Follow(ctx, state) {
			if !yield(eventOf(e), err) {
				return
			}
		}
	}
}

func eventOf(e tail.Event) Event {
	out := Event{Time: e.Time, Trigger: Trigger(e.Trigger), Outcome: e.Outcome, Method: e.Method, URL: e.URL, Status: e.Status, Subject: e.Subject, CPU: e.CPU, Wall: e.Wall}
	for _, l := range e.Logs {
		out.Logs = append(out.Logs, Log(l))
	}
	for _, x := range e.Exceptions {
		out.Exceptions = append(out.Exceptions, Exception(x))
	}
	return out
}
