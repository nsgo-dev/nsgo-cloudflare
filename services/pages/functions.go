package pages

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	segjson "github.com/segmentio/encoding/json"
)

// Binding is something of the account that an environment's Functions reach by Name.
type Binding struct {
	Name string
	Kind BindingKind
	// Target is what it leads to: the ID of a KV namespace, a D1 database, a Durable Object namespace, a Hyperdrive configuration or a certificate, and the name of the others. AI and Browser have none.
	Target string
	// Jurisdiction is an R2 bucket's, empty for one without.
	Jurisdiction string
	// Entrypoint is the class of a service's Worker that answers, empty for its default one, and Environment the Worker's.
	Entrypoint, Environment string
}

// BindingKind is what a Binding leads to, by the name the API has for it.
type BindingKind string

const (
	KVNamespace     BindingKind = "kv_namespaces"
	D1Database      BindingKind = "d1_databases"
	R2Bucket        BindingKind = "r2_buckets"
	Queue           BindingKind = "queue_producers"
	Service         BindingKind = "services"
	DurableObject   BindingKind = "durable_object_namespaces"
	VectorizeIndex  BindingKind = "vectorize_bindings"
	Hyperdrive      BindingKind = "hyperdrive_bindings"
	AnalyticsEngine BindingKind = "analytics_engine_datasets"
	AI              BindingKind = "ai_bindings"
	Browser         BindingKind = "browsers"
	Certificate     BindingKind = "mtls_certificates"
)

// targetFields are the fields that hold a Binding's Target, by kind.
var targetFields = map[BindingKind]string{KVNamespace: "namespace_id", D1Database: "id", R2Bucket: "name", Queue: "name", Service: "service", DurableObject: "namespace_id", VectorizeIndex: "index_name",
	Hyperdrive: "id", AnalyticsEngine: "dataset", AI: "project_id", Browser: "", Certificate: "certificate_id"}

// Runtime is how an environment's Functions run.
type Runtime struct {
	// CompatibilityDate, such as "2026-01-31", says which behaviour of Workers they were written for. With LatestDate each deployment takes that of its day instead.
	CompatibilityDate  string
	LatestDate         bool
	CompatibilityFlags []string
	// Placement is "smart" for Functions that run near what they ask rather than near who asks them, and empty otherwise.
	Placement string
	// CPULimit is the most CPU time a request may take, zero for the plan's own.
	CPULimit time.Duration
	// FailOpen serves the static files alone once Functions may not run any more, as at the daily limit of Workers Free, where a request otherwise gets an error.
	FailOpen bool
}

// smartPlacement is the only Placement there is to choose.
const smartPlacement = "smart"

// MaxCPULimit is the highest Runtime.CPULimit.
const MaxCPULimit = 5 * time.Minute

// RuntimeChange is what SetRuntime changes of a Runtime. What is nil stays.
type RuntimeChange struct {
	CompatibilityDate  *string
	LatestDate         *bool
	CompatibilityFlags *[]string
	SmartPlacement     *bool
	// CPULimit of zero goes back to the plan's own.
	CPULimit *time.Duration
	FailOpen *bool
}

var (
	// ErrBindingExists is AddBinding's for a name that a binding or a variable has, and SetBinding's for one that something of another kind has.
	ErrBindingExists = errors.New("a binding or a variable with this name exists already")
	// ErrFromFile refuses to change what a Wrangler file sets: the next deployment would undo it.
	ErrFromFile = errors.New("the environment is set in the project's Wrangler file")
	// ErrLimitKept is SetRuntime's when Cloudflare left a CPU limit that was to go.
	ErrLimitKept = errors.New("Cloudflare kept the CPU limit")
)

// envConfig is an environment's settings as Cloudflare has them.
type envConfig map[string]json.RawMessage

// variablesKey and hashKey are where an envConfig has the variables, and the mark of the Wrangler file it comes from.
const (
	variablesKey = "env_vars"
	hashKey      = "wrangler_config_hash"
)

// named returns what e has under key, by name.
func (e envConfig) named(key string) map[string]map[string]any {
	raw, ok := e[key]
	if !ok || len(raw) == 0 {
		return nil
	}
	var all map[string]map[string]any
	// What is not such a map has nothing that could be shown or changed here.
	_ = segjson.Unmarshal(raw, &all)
	return all
}

func (e envConfig) text(key string) string {
	raw, ok := e[key]
	if !ok || len(raw) == 0 {
		return ""
	}
	var s string
	_ = segjson.Unmarshal(raw, &s)
	return s
}

var allBindingKeys = func() []string {
	keys := make([]string, 0, len(targetFields))
	for kind := range targetFields {
		keys = append(keys, string(kind))
	}
	slices.Sort(keys)
	return keys
}()

// kinds returns what name stands for in e, variablesKey among the kinds of bindings.
func (e envConfig) kinds(name string) []string {
	var list []string
	if _, ok := e.named(variablesKey)[name]; ok {
		list = append(list, variablesKey)
	}
	for _, key := range allBindingKeys {
		if _, ok := e.named(key)[name]; ok {
			list = append(list, key)
		}
	}
	return list
}

func (e envConfig) bindings() []Binding {
	var list []Binding
	for kind, target := range targetFields {
		for name, fields := range e.named(string(kind)) {
			text := func(key string) string { s, _ := fields[key].(string); return s }
			b := Binding{Name: name, Kind: kind, Target: text(target)}
			switch kind {
			case R2Bucket:
				b.Jurisdiction = text("jurisdiction")
			case Service:
				b.Entrypoint, b.Environment = text("entrypoint"), text("environment")
			}
			list = append(list, b)
		}
	}
	slices.SortFunc(list, func(a, b Binding) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(string(a.Kind), string(b.Kind)))
	})
	return list
}

func (e envConfig) runtime() Runtime {
	var r Runtime
	var limits struct {
		CPU float64 `json:"cpu_ms"`
	}
	var placement struct{ Mode string }
	if raw, ok := e["always_use_latest_compatibility_date"]; ok && len(raw) > 0 {
		_ = segjson.Unmarshal(raw, &r.LatestDate)
	}
	if raw, ok := e["compatibility_flags"]; ok && len(raw) > 0 {
		_ = segjson.Unmarshal(raw, &r.CompatibilityFlags)
	}
	if raw, ok := e["fail_open"]; ok && len(raw) > 0 {
		_ = segjson.Unmarshal(raw, &r.FailOpen)
	}
	if raw, ok := e["limits"]; ok && len(raw) > 0 {
		_ = segjson.Unmarshal(raw, &limits)
	}
	if raw, ok := e["placement"]; ok && len(raw) > 0 {
		_ = segjson.Unmarshal(raw, &placement)
	}
	// Some projects have the date with a time.
	r.CompatibilityDate, _, _ = strings.Cut(e.text("compatibility_date"), "T")
	r.CPULimit, r.Placement = time.Duration(limits.CPU*float64(time.Millisecond)), placement.Mode
	return r
}

// config reads the project's env from Cloudflare.
func (c *Client) config(ctx context.Context, accountID, project string, env Environment) (envConfig, error) {
	var now configs
	err := c.session.JSON(ctx, http.MethodGet, projectPath(accountID, project), nil, nil, &now)
	return now.Configs[env], err
}

// configs is the part of a project that has its environments' settings.
type configs struct {
	Configs map[Environment]envConfig `json:"deployment_configs"`
}

// patch sends change of the project's env, and returns the environment as it is then.
//
// Cloudflare merges it: of variables and of bindings, what change does not name stays, null deletes, and a name that is sent is stored as it came, with nothing left of what it was. So change must name nothing but what changes: a secret reads as empty, and sending it back would blank it. Every other setting is replaced whole.
func (c *Client) patch(ctx context.Context, accountID, project string, env Environment, change map[string]any) (envConfig, error) {
	var now configs
	err := c.session.JSON(ctx, http.MethodPatch, projectPath(accountID, project), nil, map[string]any{"deployment_configs": map[Environment]any{env: change}}, &now)
	return now.Configs[env], err
}

// editable is config for a change that a Wrangler file rules out.
func (c *Client) editable(ctx context.Context, accountID, project string, env Environment) (envConfig, error) {
	now, err := c.config(ctx, accountID, project, env)
	if err == nil && now.text(hashKey) != "" {
		err = ErrFromFile
	}
	return now, err
}

// AddBinding gives the Functions of env b from the next deployment on, or returns ErrBindingExists. An environment that a Wrangler file sets returns ErrFromFile, here and from the other changes of its Functions.
func (c *Client) AddBinding(ctx context.Context, accountID, project string, env Environment, b Binding) error {
	now, err := c.editable(ctx, accountID, project, env)
	if err != nil {
		return err
	}
	if len(now.kinds(b.Name)) > 0 {
		return ErrBindingExists
	}
	return c.putBinding(ctx, accountID, project, env, now, b)
}

// SetBinding has the binding of b's name and kind lead to what b says, and adds it when there is none.
func (c *Client) SetBinding(ctx context.Context, accountID, project string, env Environment, b Binding) error {
	now, err := c.editable(ctx, accountID, project, env)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(now.kinds(b.Name), func(kind string) bool { return kind != string(b.Kind) }) {
		return ErrBindingExists
	}
	return c.putBinding(ctx, accountID, project, env, now, b)
}

func (c *Client) putBinding(ctx context.Context, accountID, project string, env Environment, now envConfig, b Binding) error {
	target, ok := targetFields[b.Kind]
	if !ok {
		return errors.New("pages: no kind of binding is called " + string(b.Kind))
	}
	// It is stored as it is sent, so what this package does not know of it goes back too.
	fields := map[string]any{}
	maps.Copy(fields, now.named(string(b.Kind))[b.Name])
	set := func(key, value string) {
		delete(fields, key)
		if value != "" {
			fields[key] = value
		}
	}
	if target != "" {
		set(target, b.Target)
	}
	switch b.Kind {
	case R2Bucket:
		set("jurisdiction", b.Jurisdiction)
	case Service:
		set("entrypoint", b.Entrypoint)
		set("environment", cmp.Or(b.Environment, string(Production)))
	}
	maps.DeleteFunc(fields, func(_ string, v any) bool { return v == nil })
	_, err := c.patch(ctx, accountID, project, env, map[string]any{string(b.Kind): map[string]any{b.Name: fields}})
	return err
}

// DeleteBinding takes the binding name from the Functions of env, from the next deployment on. What it leads to stays. One that is not there counts as deleted.
func (c *Client) DeleteBinding(ctx context.Context, accountID, project string, env Environment, name string) error {
	now, err := c.editable(ctx, accountID, project, env)
	if err != nil {
		return err
	}
	change := map[string]any{}
	for _, kind := range now.kinds(name) {
		if kind != variablesKey {
			change[kind] = map[string]any{name: nil}
		}
	}
	if len(change) == 0 {
		return nil
	}
	_, err = c.patch(ctx, accountID, project, env, change)
	return err
}

// SetRuntime changes how the Functions of env run, from the next deployment on.
func (c *Client) SetRuntime(ctx context.Context, accountID, project string, env Environment, to RuntimeChange) error {
	now, err := c.editable(ctx, accountID, project, env)
	if err != nil {
		return err
	}
	change := map[string]any{}
	if to.CompatibilityDate != nil {
		change["compatibility_date"] = *to.CompatibilityDate
	}
	if to.LatestDate != nil {
		change["always_use_latest_compatibility_date"] = *to.LatestDate
	}
	if to.CompatibilityFlags != nil {
		change["compatibility_flags"] = append([]string{}, *to.CompatibilityFlags...)
	}
	if to.SmartPlacement != nil {
		mode := ""
		if *to.SmartPlacement {
			mode = smartPlacement
		}
		change["placement"] = map[string]string{"mode": mode}
	}
	if to.FailOpen != nil {
		change["fail_open"] = *to.FailOpen
	}
	if to.CPULimit != nil {
		var limits map[string]any
		_ = segjson.Unmarshal(now["limits"], &limits)
		delete(limits, "cpu_ms")
		if ms := to.CPULimit.Milliseconds(); ms > 0 {
			if limits == nil {
				limits = map[string]any{}
			}
			limits["cpu_ms"] = ms
		}
		change["limits"] = nil
		if len(limits) > 0 {
			change["limits"] = limits
		}
	}
	if len(change) == 0 {
		return nil
	}
	now, err = c.patch(ctx, accountID, project, env, change)
	// How a limit goes away is not documented, so the answer has to show that it did.
	if err == nil && to.CPULimit != nil && *to.CPULimit == 0 && now.runtime().CPULimit > 0 {
		return ErrLimitKept
	}
	return err
}
