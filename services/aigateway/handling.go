package aigateway

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// Handling is what a gateway does with requests that fail, with prompts and answers that do harm, and with logs once there are too many. Its zero value does nothing about any of them.
type Handling struct {
	// RetryAttempts is how often a request that failed is sent to the provider again, MaxRetries at most; 0 for never.
	RetryAttempts int
	// RetryDelay is how long that waits, MaxRetryDelay at most, and RetryBackoff how the wait changes from one time to the next.
	RetryDelay   time.Duration
	RetryBackoff Backoff
	// LogLimit is how many logs the gateway keeps, from MinLogLimit to MaxLogLimit; 0 for as many as the account's plan has. It is for the logs of Logs: Workers Logs keeps those it has by time.
	LogLimit int
	// DeleteOldest makes room for new logs once there are as many as may be. Otherwise the new ones are not kept.
	DeleteOldest bool
	Guardrails   Guardrails
}

// Cloudflare's limits on Handling.
const (
	MaxRetries    = 5
	MaxRetryDelay = time.Minute
	MinLogLimit   = 10_000
	MaxLogLimit   = 10_000_000
)

// Backoff is how the wait before a retry changes.
type Backoff string

const (
	Constant    Backoff = "constant"
	Linear      Backoff = "linear"
	Exponential Backoff = "exponential"
)

// Guardrails are what a gateway does about each hazard in the prompts it passes on and in the answers it gets. Models on Workers AI look for them, which the account pays for there.
type Guardrails struct{ Prompts, Answers Guards }

// Guards are an Action for each Hazard.
type Guards [hazards]Action

// Action is what happens to a prompt or an answer with a hazard in it.
type Action string

const (
	Ignore Action = ""
	// Flag marks it in the logs.
	Flag Action = "FLAG"
	// Block refuses it.
	Block Action = "BLOCK"
)

// Hazard is a kind of harm that guardrails know.
type Hazard uint8

const (
	// PromptInjection is looked for in prompts alone.
	PromptInjection Hazard = iota
	ViolentCrimes
	NonViolentCrimes
	SexCrimes
	ChildExploitation
	Defamation
	SpecializedAdvice
	Privacy
	IntellectualProperty
	IndiscriminateWeapons
	Hate
	SelfHarm
	SexualContent
	Elections
	CodeInterpreterAbuse
	hazards
)

// Code is Cloudflare's name for h, which logs have too, such as "S1".
func (h Hazard) Code() string {
	if h == PromptInjection {
		return "P1"
	}
	return "S" + strconv.Itoa(int(h))
}

// DLPPolicy is what a gateway does with prompts or answers that hold the data of one of its DLP profiles.
type DLPPolicy struct {
	// ID is empty for a gateway's only policy of the older kind.
	ID       string
	Enabled  bool
	Action   Action
	Prompts  bool
	Answers  bool
	Profiles []string
}

// SpendLimit is a budget that a gateway refuses requests beyond.
type SpendLimit struct {
	Enabled bool
	// Limit is in US dollars for each Window.
	Limit  float64
	Window time.Duration
	// For names the providers, models and metadata whose requests count, and is empty for all requests.
	For []string
}

// Export is where a gateway sends its traces in OpenTelemetry's format.
type Export struct {
	// Address is the collector's without what may be a key in it. The headers sent there, which mostly have one, are left out altogether.
	Address  string
	Protobuf bool
}

func (r rawGateway) handling() Handling {
	h := Handling{RetryAttempts: r.RetryAttempts, RetryDelay: time.Duration(r.RetryDelay) * time.Millisecond, RetryBackoff: r.RetryBackoff, LogLimit: r.LogLimit, DeleteOldest: r.LogStrategy == deleteOldest}
	var set struct{ Prompt, Response map[string]Action }
	// Of a form it does not know the rest of the gateway is still worth showing, and change keeps it.
	_ = json.Unmarshal(r.Guardrails, &set)
	for i := range hazards {
		h.Guardrails.Prompts[i], h.Guardrails.Answers[i] = set.Prompt[i.Code()], set.Response[i.Code()]
	}
	return h
}

const deleteOldest, stopInserting = "DELETE_OLDEST", "STOP_INSERTING"

// retries is what h says of them, which without any is nothing.
func (h Handling) retries() Handling {
	if h.RetryAttempts <= 0 {
		return Handling{}
	}
	return Handling{RetryAttempts: h.RetryAttempts, RetryDelay: h.RetryDelay, RetryBackoff: h.RetryBackoff}
}

// fields changes body, a request with all that the gateway has now, where h differs from now.
func (h Handling) fields(body map[string]any, now Handling) {
	// None is null, which Cloudflare takes for each of these: some settings it keeps when a request leaves them out, and does not say which others.
	put := func(name string, value any, some bool) {
		body[name] = value
		if !some {
			body[name] = nil
		}
	}
	if h.retries() != now.retries() {
		some := h.RetryAttempts > 0
		put("retry_max_attempts", h.RetryAttempts, some)
		put("retry_delay", h.RetryDelay.Milliseconds(), some)
		put("retry_backoff", cmp.Or(h.RetryBackoff, Constant), some)
	}
	if h.LogLimit != now.LogLimit {
		put("log_management", h.LogLimit, h.LogLimit > 0)
	}
	if h.DeleteOldest != now.DeleteOldest {
		put("log_management_strategy", map[bool]string{true: deleteOldest, false: stopInserting}[h.DeleteOldest], true)
	}
	if h.Guardrails == now.Guardrails {
		return
	}
	all := map[string]any{}
	if raw, ok := body["guardrails"].(json.RawMessage); ok {
		_ = json.Unmarshal(raw, &all)
	}
	some := false
	for side, guards := range map[string][2]Guards{"prompt": {h.Guardrails.Prompts, now.Guardrails.Prompts}, "response": {h.Guardrails.Answers, now.Guardrails.Answers}} {
		set, ok := all[side].(map[string]any)
		if !ok {
			// Cloudflare wants both sides, whichever has a guard.
			set = map[string]any{}
			all[side] = set
		}
		for i, action := range guards[0] {
			switch {
			case action == guards[1][i]:
			case action == Ignore:
				delete(set, Hazard(i).Code())
			default:
				set[Hazard(i).Code()] = action
			}
		}
		some = some || len(set) > 0
	}
	// Leaving them out is how Cloudflare says to turn them off.
	delete(body, "guardrails")
	if some {
		body["guardrails"] = all
	}
}

// SetHandling changes what the gateway called id does with failures, harm and too many logs, and leaves the rest of it as it is.
func (c *Client) SetHandling(ctx context.Context, id string, h Handling) (Gateway, error) {
	return c.change(ctx, id, func(now *Gateway) error {
		now.Handling = h
		return nil
	})
}

// rest are the parts of a gateway that the package only reads.
func (r rawGateway) rest(g *Gateway) {
	var dlp struct {
		Enabled  bool
		Action   Action
		Profiles []string
		Policies []struct {
			ID       string
			Enabled  bool
			Action   Action
			Check    []string
			Profiles []string
		}
	}
	_ = json.Unmarshal(r.DLP, &dlp)
	if dlp.Action != "" {
		g.DLP = append(g.DLP, DLPPolicy{Enabled: dlp.Enabled, Action: dlp.Action, Prompts: true, Answers: true, Profiles: dlp.Profiles})
	}
	for _, p := range dlp.Policies {
		one := DLPPolicy{ID: p.ID, Enabled: dlp.Enabled && p.Enabled, Action: p.Action, Profiles: p.Profiles}
		for _, what := range p.Check {
			one.Prompts, one.Answers = one.Prompts || what == "REQUEST", one.Answers || what == "RESPONSE"
		}
		g.DLP = append(g.DLP, one)
	}

	var spend struct {
		Enabled bool
		Rules   []struct {
			Enabled         *bool
			Limit           float64
			Window          int64
			Model, Provider struct{ Values []string }
			Metadata        map[string]json.RawMessage
		}
	}
	_ = json.Unmarshal(r.SpendLimits, &spend)
	for _, rule := range spend.Rules {
		one := SpendLimit{Enabled: spend.Enabled && (rule.Enabled == nil || *rule.Enabled), Limit: rule.Limit, Window: time.Duration(rule.Window) * time.Second}
		for _, provider := range rule.Provider.Values {
			one.For = append(one.For, ProviderName(provider))
		}
		one.For = append(one.For, rule.Model.Values...)
		one.For = append(one.For, slices.Sorted(maps.Keys(rule.Metadata))...)
		g.SpendLimits = append(g.SpendLimits, one)
	}

	var exports []struct {
		URL         string
		ContentType string `json:"content_type"`
	}
	_ = json.Unmarshal(r.OTel, &exports)
	for _, e := range exports {
		one := Export{Protobuf: e.ContentType == "protobuf"}
		if u, err := url.Parse(e.URL); err == nil {
			one.Address = u.Scheme + "://" + u.Host + u.EscapedPath()
		}
		g.Exports = append(g.Exports, one)
	}
}
