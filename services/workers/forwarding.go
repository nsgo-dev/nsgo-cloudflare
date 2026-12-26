package workers

import (
	"context"
	"errors"
	"net/http"
	"slices"
)

// Forwarding is where else the events of a script's runs go: to Workers of the account, and to its Logpush jobs. Both are part of Workers Paid.
type Forwarding struct {
	// Logpush has the account's Logpush jobs for Workers take the script's events. Without such a job they go nowhere.
	Logpush bool
	Tails   []TailWorker
}

// TailWorker is a script whose tail handler gets the events of another's runs.
type TailWorker struct {
	Name string `json:"service"`
	// Environment is a legacy environment of it, and Namespace the dispatch namespace that has it, where it is in one.
	Environment string `json:"environment,omitempty"`
	Namespace   string `json:"namespace,omitempty"`
}

// Forwarding returns where the events of the script's runs go.
func (c *Client) Forwarding(ctx context.Context, accountID, script string) (Forwarding, error) {
	var got struct {
		Logpush bool         `json:"logpush"`
		Tails   []TailWorker `json:"tail_consumers"`
	}
	err := c.session.JSON(ctx, http.MethodGet, scriptPath(accountID, script, "script-settings"), nil, nil, &got)
	return Forwarding(got), err
}

// SetLogpush sets Forwarding.Logpush, at once and without a new version of the script.
func (c *Client) SetLogpush(ctx context.Context, accountID, script string, on bool) error {
	return c.session.JSON(ctx, http.MethodPatch, scriptPath(accountID, script, "script-settings"), nil, map[string]any{"logpush": on}, nil)
}

// ErrTailsChanged is SetTails' failure when somebody else changed them since they were read.
var ErrTailsChanged = errors.New("the Tail Workers were changed elsewhere since they were read")

// SetTails has the Workers next get the events of the script's runs in place of was, at once and without a new version of the script.
func (c *Client) SetTails(ctx context.Context, accountID, script string, was, next []TailWorker) error {
	now, err := c.Forwarding(ctx, accountID, script)
	if err != nil {
		return err
	}
	if len(now.Tails) != len(was) || slices.ContainsFunc(was, func(t TailWorker) bool { return !slices.Contains(now.Tails, t) }) {
		return ErrTailsChanged
	}
	return c.session.JSON(ctx, http.MethodPatch, scriptPath(accountID, script, "script-settings"), nil, map[string]any{"tail_consumers": append([]TailWorker{}, next...)}, nil)
}
