package pages

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"time"

	cfpages "github.com/cloudflare/cloudflare-go/v7/pages"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/tail"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Run is one run of a deployment's Functions, as a tail tells of it once the run ended.
type Run struct {
	Time time.Time
	// Outcome is "ok", or how the run failed: "exception", "exceededCpu", "exceededMemory", "canceled" when the client left, and others.
	Outcome string
	// Method, URL and Status are the request's. Status is 0 when Cloudflare does not tell it. Cloudflare hides what looks like a secret in the URL.
	Method, URL string
	Status      int
	// Notice is a word of the tail itself in place of a run, such as that it leaves out some of a busy deployment.
	Notice     string
	Console    []ConsoleLine
	Exceptions []Exception
	// CPU and Wall are how long the run computed and took, 0 when Cloudflare does not tell.
	CPU, Wall time.Duration
}

// Failed reports whether the run ended by an exception or a limit rather than by itself or its client.
func (r Run) Failed() bool {
	switch r.Outcome {
	case "ok", "canceled", "responseStreamDisconnected", "":
		return len(r.Exceptions) > 0
	}
	return true
}

// ConsoleLine is a line a run wrote to its console.
type ConsoleLine struct {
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
	// TailLive hears of runs.
	TailLive
	// TailReconnecting lost its connection and tries again. Runs meanwhile are lost.
	TailReconnecting
)

// Socket is the open connection of a tail. Its messages are whole, so a fake can be a channel of JSON. It stands for its literal type, so another package can make one without importing this one.
type Socket = socket.Conn

// Dialer connects to url, asking for the WebSocket subprotocol a tail speaks.
type Dialer func(ctx context.Context, url, protocol string) (Socket, error)

// errNoTail is Cloudflare's answer without an address, which it documents as optional.
var errNoTail = errors.New("Cloudflare gave no live log for this deployment")

// Tail follows the runs of a deployment's Functions as they end, until the loop over it breaks or ctx ends, neither of which is an error. Cloudflare keeps none of them. It connects again when the connection drops, and renews the tail before it expires. onState, unless nil, hears how the connection stands, on the loop's goroutine; a failure Cloudflare will not take back, or too many of them, ends the loop with its error.
func (c *Client) Tail(ctx context.Context, accountID, project, deploymentID string, onState func(TailState)) iter.Seq2[Run, error] {
	return func(yield func(Run, error) bool) {
		source := tail.Source{
			New: func(ctx context.Context) (tail.Made, error) {
				params := cfpages.ProjectDeploymentTailNewParams{AccountID: sdk.String(accountID)}
				params.Filters.Value, params.Filters.Present = []map[string]any{}, true
				made, err := c.projects.Deployments.Tails.New(ctx, project, deploymentID, params, session.Once())
				if err != nil {
					return tail.Made{}, err
				}
				if made.URL == "" {
					return tail.Made{}, errNoTail
				}
				// The SDK does not know of the end, which Wrangler reads.
				var expires string
				_ = json.Unmarshal([]byte(made.JSON.ExtraFields["expires_at"].Raw()), &expires)
				return tail.Made{ID: made.ID, URL: made.URL, Expires: expires}, nil
			},
			Delete: func(ctx context.Context, id string) error {
				_, err := c.projects.Deployments.Tails.Delete(ctx, project, deploymentID, id, cfpages.ProjectDeploymentTailDeleteParams{AccountID: sdk.String(accountID)})
				return err
			},
			Dial: c.Dial, Upkeep: c.upkeep,
		}
		state := func(s socket.State) {
			if onState != nil {
				onState(TailState(s))
			}
		}
		for e, err := range source.Follow(ctx, state) {
			if !yield(runOf(e), err) {
				return
			}
		}
	}
}

func runOf(e tail.Event) Run {
	r := Run{Time: e.Time, Outcome: e.Outcome, Method: e.Method, URL: e.URL, Status: e.Status, CPU: e.CPU, Wall: e.Wall}
	if e.Trigger == tail.Notice {
		r.Notice = e.Subject
	}
	for _, l := range e.Logs {
		r.Console = append(r.Console, ConsoleLine(l))
	}
	for _, x := range e.Exceptions {
		r.Exceptions = append(r.Exceptions, Exception(x))
	}
	return r
}
