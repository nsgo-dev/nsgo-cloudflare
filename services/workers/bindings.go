package workers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

var (
	// ErrBindingExists is AddBindings' answer for a name that is taken.
	ErrBindingExists = errors.New("a binding with this name exists already")
	// ErrBindingType is a binding of a type that AddBindings and SetBindings do not make: a secret, which AddSecret does, or one this package does not know.
	ErrBindingType = errors.New("a binding of this type cannot be set here")
	// ErrBindingJSON is a JSON variable whose Target is not JSON.
	ErrBindingJSON = errors.New("a JSON variable needs valid JSON")
)

// DroppedError is a change that Cloudflare made, but without bindings that were to stay. The Worker runs without them now; deploying the version before brings them back.
type DroppedError struct{ Names []string }

func (e *DroppedError) Error() string {
	return "the Worker was deployed without " + strings.Join(e.Names, ", ") + ", which Cloudflare did not keep"
}

// bindingFields are the fields of the types of bindings this package sets, beside their name and type.
var bindingFields = map[string][]string{
	"plain_text":               {"text"},
	"json":                     {"json"},
	"kv_namespace":             {"namespace_id"},
	"d1":                       {"database_id", "id"},
	"r2_bucket":                {"bucket_name", "jurisdiction"},
	"queue":                    {"queue_name"},
	"service":                  {"service", "entrypoint", "environment"},
	"durable_object_namespace": {"class_name", "script_name", "environment", "namespace_id"},
	"workflow":                 {"workflow_name", "class_name", "script_name"},
	"vectorize":                {"index_name"},
	"hyperdrive":               {"id"},
	"analytics_engine":         {"dataset"},
	"ai":                       nil,
	"browser":                  nil,
	"images":                   nil,
	"version_metadata":         nil,
}

// unknown reports whether fields say more of b than it holds.
func (b Binding) unknown(fields map[string]json.RawMessage) bool {
	for key, raw := range fields {
		if key != "name" && key != "type" && string(raw) != "null" && !slices.Contains(bindingFields[b.Type], key) {
			return true
		}
	}
	return false
}

// Settable reports whether SetBindings can write b again without losing something of it.
func (b Binding) Settable() bool {
	_, ok := bindingFields[b.Type]
	return ok && !b.more
}

// Secret reports whether b has a value that nobody can read back.
func (b Binding) Secret() bool { return b.Type == "secret_text" || b.Type == "secret_key" }

// definition is b as the API takes it for script.
func (b Binding) definition(script string) (map[string]any, error) {
	if _, ok := bindingFields[b.Type]; !ok {
		return nil, ErrBindingType
	}
	d := map[string]any{"name": b.Name, "type": b.Type}
	optional := func(key, value string) {
		if value != "" {
			d[key] = value
		}
	}
	elsewhere := b.Script
	if elsewhere == script {
		elsewhere = ""
	}
	switch b.Type {
	case "plain_text":
		d["text"] = b.Target
	case "json":
		if !json.Valid([]byte(b.Target)) {
			return nil, ErrBindingJSON
		}
		d["json"] = json.RawMessage(b.Target)
	case "r2_bucket":
		d["bucket_name"] = b.Target
		optional("jurisdiction", b.Jurisdiction)
	case "service":
		d["service"] = b.Target
		optional("entrypoint", b.Entrypoint)
		optional("environment", b.Environment)
	case "durable_object_namespace":
		// By its class, as the namespace of a class is made with the Worker.
		d["class_name"] = b.Class
		optional("script_name", elsewhere)
		optional("environment", b.Environment)
	case "workflow":
		d["workflow_name"] = b.Target
		optional("script_name", elsewhere)
		if elsewhere == "" {
			d["class_name"] = b.Class
		}
	default:
		if fields := bindingFields[b.Type]; len(fields) > 0 {
			d[fields[0]] = b.Target
		}
	}
	return d, nil
}

// AddBindings binds the script to more, and deploys it with them. It fails with ErrBindingExists rather than replace one. What it is bound to already stays, secrets too.
//
// Cloudflare changes a script's newest version, and makes and deploys another of it. It refuses while the newest takes no traffic, as after going back to an older one, which NotDeployed tells. Wrangler puts back what its configuration file says at its next deployment, but for the secrets.
func (c *Client) AddBindings(ctx context.Context, accountID, script string, add ...Binding) error {
	return c.bind(ctx, accountID, script, add, func(Binding) error { return ErrBindingExists })
}

// SetBindings is AddBindings replacing those there are of the same names, whatever their type. It fails with ErrSecretExists where that is a secret, whose value would be lost.
func (c *Client) SetBindings(ctx context.Context, accountID, script string, set ...Binding) error {
	return c.bind(ctx, accountID, script, set, func(had Binding) error {
		if had.Secret() {
			return ErrSecretExists
		}
		return nil
	})
}

// bind sets bindings; taken says whether one may replace had, which has its name.
func (c *Client) bind(ctx context.Context, accountID, script string, set []Binding, taken func(had Binding) error) error {
	definitions := make([]map[string]any, len(set))
	for i, b := range set {
		var err error
		if definitions[i], err = b.definition(script); err != nil {
			return err
		}
	}
	now, err := c.bound(ctx, accountID, script)
	if err != nil {
		return err
	}
	var kept []Binding
	for _, had := range now {
		if !slices.ContainsFunc(set, func(b Binding) bool { return b.Name == had.Name }) {
			kept = append(kept, had)
		} else if err := taken(had); err != nil {
			return err
		}
	}
	_, err = c.revise(ctx, accountID, script, map[string]any{}, kept, definitions...)
	return err
}

// DeleteBinding takes away the binding name, a variable or a secret too, and deploys the script without it, as AddBindings does. What it leads to stays. One that is not there counts as deleted.
func (c *Client) DeleteBinding(ctx context.Context, accountID, script, name string) error {
	now, err := c.bound(ctx, accountID, script)
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(slices.Clone(now), func(b Binding) bool { return b.Name == name })
	if len(kept) == len(now) {
		return nil
	}
	_, err = c.revise(ctx, accountID, script, map[string]any{}, kept)
	return err
}

// bound returns the bindings of the script's newest version, which are those a change can keep: Cloudflare drops the name of any other without a word.
func (c *Client) bound(ctx context.Context, accountID, script string) ([]Binding, error) {
	list, _, err := c.Versions(ctx, accountID, script, 1)
	if err != nil {
		return nil, err
	}
	if len(list) > 0 {
		v, err := c.Version(ctx, accountID, script, slices.MaxFunc(list, func(a, b Version) int { return a.Number - b.Number }).ID)
		if err != nil || v.Bindings != nil {
			return v.Bindings, err
		}
	}
	// To take an answer without a list for one without bindings would delete them all.
	s, err := c.Settings(ctx, accountID, script)
	return s.Bindings, err
}

// revise changes settings of the script and deploys it with kept, bindings it has, and set, new ones, and returns what it then runs with. The list Cloudflare gets takes the place of the one before, so what is in neither is gone, and it has no condition to hold the change to the version kept was read from: one that somebody else adds in between is lost.
func (c *Client) revise(ctx context.Context, accountID, script string, settings map[string]any, kept []Binding, set ...map[string]any) (Settings, error) {
	bound := []map[string]any{}
	for _, b := range kept {
		typ := "inherit"
		if b.Type == "assets" {
			// Nothing but its name belongs to it.
			typ = b.Type
		}
		bound = append(bound, map[string]any{"type": typ, "name": b.Name})
	}
	settings["bindings"] = append(bound, set...)
	data, err := json.Marshal(settings)
	if err != nil {
		return Settings{}, err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	// A buffer takes every write.
	_ = form.WriteField("settings", string(data))
	_ = form.Close()
	resp, err := c.session.Do(ctx, http.MethodPatch, scriptPath(accountID, script, "settings"), nil, form.FormDataContentType(), &body)
	if err != nil {
		return Settings{}, err
	}
	var got struct {
		Result scriptSettings `json:"result"`
	}
	if err := session.Read(resp, &got); err != nil {
		return Settings{}, err
	}
	now := got.Result.settings()
	if now.Bindings == nil && len(kept) > 0 {
		// The answer does not tell whether they are still there.
		if now, err = c.Settings(ctx, accountID, script); err != nil {
			return Settings{}, err
		}
	}
	var dropped []string
	for _, b := range kept {
		if !slices.ContainsFunc(now.Bindings, func(o Binding) bool { return o.Name == b.Name }) {
			dropped = append(dropped, b.Name)
		}
	}
	if len(dropped) > 0 {
		return now, &DroppedError{dropped}
	}
	return now, nil
}

// NotDeployed reports whether err is Cloudflare refusing to change settings or secrets because the script's newest version, the only one it changes, takes no traffic. Deploying that one, or uploading another, makes way.
func NotDeployed(err error) bool {
	e, ok := session.AsAPIError(err)
	return ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == 10214 || p.Code == 10215 })
}
