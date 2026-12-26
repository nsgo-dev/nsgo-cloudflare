package rules

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Trace is a request to try on a zone's settings.
type Trace struct {
	// URL is whole, with its scheme and a host of the account.
	URL, Method string
	// Country is where the visitor is, by its two letters, and empty leaves that to Cloudflare.
	Country string
}

// TraceStep is something of Cloudflare's that looked at a traced request: a ruleset with its rules in Steps, or one of the rules.
type TraceStep struct {
	// Type is what the step is, such as "ruleset" or "rule", and ID what Cloudflare calls it.
	Type, ID string
	// Name is a ruleset's, and Description what its author wrote of a rule or a ruleset.
	Name, Description string
	// Action is what a rule does, and Expression which requests it is for.
	Action, Expression string
	// Matched is a step that had an effect on the request.
	Matched bool
	Steps   []TraceStep
}

// TraceResult is what a traced request met, in that order.
type TraceResult struct {
	// Status is the answer's, 0 when Cloudflare does not say.
	Status int
	Steps  []TraceStep
}

// ErrTraceURL is a Trace whose URL is no address of a website.
var ErrTraceURL = errors.New("the URL needs a scheme and a host")

// TraceURL is text as the URL of a Trace: one without a scheme gets "https". It is false for what is no address of a website.
func TraceURL(text string) (string, bool) {
	text = strings.TrimSpace(text)
	if !strings.Contains(text, "://") {
		text = "https://" + text
	}
	u, err := url.Parse(text)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" || strings.ContainsAny(u.Host, " ") {
		return "", false
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), true
}

// Trace has Cloudflare say which rules and settings of the account a request would meet. The request is made up and never gets to the origin, whatever its method.
func (c *Client) Trace(ctx context.Context, accountID string, t Trace) (TraceResult, error) {
	address, ok := TraceURL(t.URL)
	if !ok {
		return TraceResult{}, ErrTraceURL
	}
	body := map[string]any{"url": address, "method": t.Method, "skip_response": true}
	if t.Country != "" {
		body["context"] = map[string]any{"geoloc": map[string]string{"iso_code": strings.ToUpper(t.Country)}}
	}
	type step struct {
		Type        string `json:"type"`
		ID          string `json:"step_name"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Action      string `json:"action"`
		Expression  string `json:"expression"`
		Matched     bool   `json:"matched"`
		Trace       []step `json:"trace"`
	}
	var out struct {
		Status int    `json:"status_code"`
		Trace  []step `json:"trace"`
	}
	if err := c.session.JSON(ctx, http.MethodPost, "accounts/"+url.PathEscape(accountID)+"/request-tracer/trace", nil, body, &out); err != nil {
		return TraceResult{}, err
	}
	var steps func(list []step) []TraceStep
	steps = func(list []step) []TraceStep {
		all := make([]TraceStep, len(list))
		for i, s := range list {
			all[i] = TraceStep{Type: s.Type, ID: s.ID, Name: s.Name, Description: s.Description, Action: s.Action, Expression: s.Expression, Matched: s.Matched, Steps: steps(s.Trace)}
		}
		return all
	}
	return TraceResult{Status: out.Status, Steps: steps(out.Trace)}, nil
}

// find returns the zone's rules that are among steps, by their ID. Only the phases that have an action of steps are read, and one that cannot be is left out: what it says is in the trace all the same.
func (c *Client) find(ctx context.Context, zoneID string, steps []TraceStep) map[string]place {
	found := map[string]place{}
	for _, phase := range Phases {
		mine := slices.DeleteFunc(slices.Clone(steps), func(s TraceStep) bool { return s.Action != phase.Action() || found[s.ID].phase != "" })
		if len(mine) == 0 {
			continue
		}
		set, err := c.Rules(ctx, zoneID, phase)
		if err != nil {
			continue
		}
		for _, r := range set.Rules {
			if slices.ContainsFunc(mine, func(s TraceStep) bool { return s.ID == r.ID }) {
				found[r.ID] = place{phase, r}
			}
		}
	}
	return found
}

// place is where a rule of the zone is.
type place struct {
	phase Phase
	rule  Rule
}
