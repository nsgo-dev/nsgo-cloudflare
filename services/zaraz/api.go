// Package zaraz runs the third-party tools of a website, such as analytics and advertising, at Cloudflare instead of in the visitor's browser: a client for Cloudflare Zaraz, and a view of it.
package zaraz

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Why SwitchTool changes nothing.
var (
	// ErrSecrets is for settings with a secret variable: Cloudflare takes the settings only whole and does not tell a secret's value, so that writing them back could lose it.
	ErrSecrets = errors.New("zaraz: the settings hold a secret variable, whose value Cloudflare does not tell")
	// ErrNoTool is for a tool that is not in the settings anymore.
	ErrNoTool = errors.New("zaraz: there is no such tool")
)

// Config is what Zaraz does on a website, each list by name.
type Config struct {
	Tools     []Tool
	Triggers  []Trigger
	Variables []Variable
}

// Tool is a third-party tool that Zaraz loads.
type Tool struct {
	ID, Name string
	// Component is the managed component it runs, such as "google-analytics_v4", or the Worker that is one of the account's own.
	Component string
	Enabled   bool
	// Actions is how many things it does, each at its triggers.
	Actions int
}

// Trigger says when tools act.
type Trigger struct{ ID, Name, Description string }

// The types of a Variable.
const (
	VariableText   = "string"
	VariableSecret = "secret"
	VariableWorker = "worker"
)

// Variable is a value that tools and triggers take by its name.
type Variable struct {
	ID, Name string
	// Type is one of the Variable constants.
	Type string
	// Value is the text, or the name of the Worker that gives it. It is empty for a secret.
	Value string
}

// Secret reports whether a variable is a secret, which keeps SwitchTool from changing anything.
func (c Config) Secret() bool {
	return slices.ContainsFunc(c.Variables, func(v Variable) bool { return v.Type == VariableSecret })
}

// Version is settings that were published once.
type Version struct {
	ID          int64
	Description string
	Created     time.Time
}

// HistoryPage is how many versions History returns at most.
const HistoryPage = 10

// Client calls the Zaraz API.
type Client struct{ s *session.Session }

// NewClient returns a client using s.
func NewClient(s *session.Session) *Client { return &Client{s} }

func at(zoneID, what string) string {
	return "zones/" + url.PathEscape(zoneID) + "/settings/zaraz/" + what
}

// object is a JSON object whose values stay as they came, so that writing it back keeps what this package does not know.
type object = map[string]json.RawMessage

// Config returns the settings that were changed last, published or not.
func (c *Client) Config(ctx context.Context, zoneID string) (Config, error) {
	raw, err := c.config(ctx, zoneID)
	if err != nil {
		return Config{}, err
	}
	return read(raw)
}

func (c *Client) config(ctx context.Context, zoneID string) (raw object, err error) {
	err = c.s.JSON(ctx, http.MethodGet, at(zoneID, "config"), nil, nil, &raw)
	return raw, err
}

// read takes a Config out of Cloudflare's settings.
func read(raw object) (Config, error) {
	var c Config
	data, err := json.Marshal(raw)
	if err != nil {
		return c, err
	}
	type worker struct {
		Name string `json:"escapedWorkerName"`
	}
	var in struct {
		Tools map[string]struct {
			Name, Component string
			Enabled         bool
			Worker          worker
			Actions         object
			// Older is where tools had their actions before.
			Older []json.RawMessage `json:"neoEvents"`
		}
		Triggers  map[string]struct{ Name, Description string }
		Variables map[string]struct {
			Name, Type string
			Value      json.RawMessage
		}
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return c, err
	}
	for id, t := range in.Tools {
		actions := len(t.Actions)
		if t.Actions == nil {
			actions = len(t.Older)
		}
		c.Tools = append(c.Tools, Tool{ID: id, Name: cmp.Or(t.Name, id), Component: cmp.Or(t.Worker.Name, t.Component), Enabled: t.Enabled, Actions: actions})
	}
	for id, t := range in.Triggers {
		c.Triggers = append(c.Triggers, Trigger{ID: id, Name: cmp.Or(t.Name, id), Description: t.Description})
	}
	for id, v := range in.Variables {
		to := Variable{ID: id, Name: cmp.Or(v.Name, id), Type: v.Type}
		switch v.Type {
		case VariableText:
			// One that is not a text has nothing to show.
			_ = json.Unmarshal(v.Value, &to.Value)
		case VariableWorker:
			var w worker
			_ = json.Unmarshal(v.Value, &w)
			to.Value = w.Name
		}
		c.Variables = append(c.Variables, to)
	}
	slices.SortFunc(c.Tools, func(a, b Tool) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	slices.SortFunc(c.Triggers, func(a, b Trigger) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	slices.SortFunc(c.Variables, func(a, b Variable) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	return c, nil
}

// SwitchTool turns a tool on or off in the settings as they are now, keeps all else in them, and returns them. It fails with ErrSecrets or ErrNoTool when it cannot.
func (c *Client) SwitchTool(ctx context.Context, zoneID, toolID string, on bool) (Config, error) {
	raw, err := c.config(ctx, zoneID)
	if err != nil {
		return Config{}, err
	}
	now, err := read(raw)
	if err != nil {
		return Config{}, err
	}
	i := slices.IndexFunc(now.Tools, func(t Tool) bool { return t.ID == toolID })
	switch {
	case i < 0:
		return Config{}, ErrNoTool
	case now.Tools[i].Enabled == on:
		return now, nil
	case now.Secret():
		return Config{}, ErrSecrets
	}
	var tools map[string]object
	if err := json.Unmarshal(raw["tools"], &tools); err != nil {
		return Config{}, err
	}
	if tools[toolID] == nil {
		return Config{}, ErrNoTool
	}
	tools[toolID]["enabled"] = json.RawMessage(strconv.FormatBool(on))
	if raw["tools"], err = json.Marshal(tools); err != nil {
		return Config{}, err
	}
	if err := c.s.JSON(ctx, http.MethodPut, at(zoneID, "config"), nil, raw, nil); err != nil {
		return Config{}, err
	}
	now.Tools[i].Enabled = on
	return now, nil
}

// Previews reports whether changes wait for Publish before visitors get them. Else each works at once.
func (c *Client) Previews(ctx context.Context, zoneID string) (bool, error) {
	var workflow string
	err := c.s.JSON(ctx, http.MethodGet, at(zoneID, "workflow"), nil, nil, &workflow)
	return workflow == "preview", err
}

// Publish gives visitors the settings that were changed last. The description, which may be empty, says in the history what they are.
func (c *Client) Publish(ctx context.Context, zoneID, description string) error {
	return c.s.JSON(ctx, http.MethodPost, at(zoneID, "publish"), nil, description, nil)
}

// History returns the published settings after the first skip ones, HistoryPage at most. Cloudflare keeps them while Previews holds.
func (c *Client) History(ctx context.Context, zoneID string, skip int) ([]Version, error) {
	var list []struct {
		ID          int64
		Description string
		CreatedAt   time.Time
	}
	if err := c.s.JSON(ctx, http.MethodGet, at(zoneID, "history"), url.Values{"offset": {strconv.Itoa(skip)}, "limit": {strconv.Itoa(HistoryPage)}}, nil, &list); err != nil {
		return nil, err
	}
	versions := make([]Version, len(list))
	for i, v := range list {
		versions[i] = Version{ID: v.ID, Description: v.Description, Created: v.CreatedAt}
	}
	return versions, nil
}

// Restore puts the settings of a version in the place of those there are. Visitors get them with Publish.
func (c *Client) Restore(ctx context.Context, zoneID string, version int64) error {
	return c.s.JSON(ctx, http.MethodPut, at(zoneID, "history"), nil, version, nil)
}

// Export returns the published settings as JSON, with the values of the secret variables in them.
func (c *Client) Export(ctx context.Context, zoneID string) ([]byte, error) {
	resp, err := c.s.Do(ctx, http.MethodGet, at(zoneID, "export"), nil, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}
