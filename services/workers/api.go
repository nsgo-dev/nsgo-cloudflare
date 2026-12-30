// Package workers lists and runs an account's Workers scripts: their deployments, secrets, triggers, numbers and live logs. Client is for a program's own use, View for an app's screen.
package workers

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	cfworkers "github.com/cloudflare/cloudflare-go/v7/workers"
	cfzones "github.com/cloudflare/cloudflare-go/v7/zones"
	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"
	"github.com/tidwall/pretty"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Script is a Worker of the account.
type Script struct {
	Name              string
	Created, Modified time.Time
	// Handlers are the events its default export answers, such as "fetch" and "scheduled".
	Handlers []string
	// UsageModel is how it is billed, "standard" for all but old scripts.
	UsageModel        string
	CompatibilityDate string
	// DeployedFrom is what uploaded it last, such as "wrangler" or "dash".
	DeployedFrom string
}

// Settings are what a script runs with.
type Settings struct {
	CompatibilityDate  string
	CompatibilityFlags []string
	UsageModel         string
	// Placement is "smart" when Cloudflare chooses where the script runs by what it talks to, or else what the script is to run near: a cloud region such as "aws:us-east-1", a host with its port, or a hostname. It is empty for a script that runs where its visitor is.
	Placement string
	// CPULimit is the CPU time a request can take, zero for what the plan gives.
	CPULimit time.Duration
	Bindings []Binding
}

// Binding is something a script reaches by name in its env.
type Binding struct {
	Name string
	// Type is the API's word, such as "kv_namespace", "d1", "plain_text" or "secret_text".
	Type string
	// Target is what it is bound to: a namespace's or database's ID, a bucket's or queue's name, a variable's text, or a JSON variable's JSON. It is empty for a secret, and for a binding that has nothing to name, such as "ai".
	Target string
	// Class is the class behind a Durable Object or a workflow, and Script the Worker that has it, empty for the script itself.
	Class, Script string
	// Entrypoint is what a service answers with, empty for its default export, and Environment a legacy environment of it.
	Entrypoint, Environment string
	// Jurisdiction is that of an R2 bucket which has one, such as "eu".
	Jurisdiction string

	// more is whether Cloudflare told more of it than this package knows, which setting it again would lose.
	more bool
}

// Secret is a script's secret. Cloudflare never gives its value back.
type Secret struct {
	Name string
	// Type is "secret_text", or "secret_key" for a Web Crypto key.
	Type string
}

// Client reads and changes the scripts of accounts.
type Client struct {
	// Dial opens the socket of a tail. NewClient's connects with the session's HTTP client; a test puts a fake here.
	Dial Dialer

	upkeep socket.Upkeep
	// tags are the IDs by which the Builds API knows the scripts of an account, by their names, as List last read them.
	tagging sync.Mutex
	tags    map[string]map[string]string

	session   *session.Session
	scripts   *cfworkers.ScriptService
	domains   *cfworkers.DomainService
	routes    *cfworkers.RouteService
	subdomain *cfworkers.SubdomainService
	zones     *cfzones.ZoneService
	access    *access.Client
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{Dial: socket.Dialer(s.HTTPClient()), upkeep: socket.Usual, tags: map[string]map[string]string{}, session: s, scripts: cfworkers.NewScriptService(s.Options()...), domains: cfworkers.NewDomainService(s.Options()...),
		routes: cfworkers.NewRouteService(s.Options()...), subdomain: cfworkers.NewSubdomainService(s.Options()...), zones: cfzones.NewZoneService(s.Options()...), access: access.NewClient(s)}
}

// scriptPath is the API's path of script, and of what rest names under it.
func scriptPath(accountID, script string, rest ...string) string {
	path := "accounts/" + url.PathEscape(accountID) + "/workers/scripts/" + url.PathEscape(script)
	for _, r := range rest {
		path += "/" + url.PathEscape(r)
	}
	return path
}

// List returns every script of the account, by name.
func (c *Client) List(ctx context.Context, accountID string) ([]Script, error) {
	// Decode directly to skip the SDK's reflection-heavy union fields that Script does not use.
	var page struct {
		sdk.Status
		Result []struct {
			ID                string    `json:"id"`
			Tag               string    `json:"tag"`
			CreatedOn         time.Time `json:"created_on"`
			ModifiedOn        time.Time `json:"modified_on"`
			Handlers          []string  `json:"handlers"`
			UsageModel        string    `json:"usage_model"`
			CompatibilityDate string    `json:"compatibility_date"`
			LastDeployedFrom  string    `json:"last_deployed_from"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.scripts.List(ctx, cfworkers.ScriptListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list, tags := make([]Script, len(page.Result)), make(map[string]string, len(page.Result))
	for i := range page.Result {
		s := &page.Result[i]
		tags[s.ID] = s.Tag
		list[i] = Script{Name: s.ID, Created: s.CreatedOn, Modified: s.ModifiedOn, Handlers: s.Handlers, UsageModel: s.UsageModel,
			CompatibilityDate: s.CompatibilityDate, DeployedFrom: s.LastDeployedFrom}
	}
	slices.SortFunc(list, func(a, b Script) int {
		return cmp.Or(input.CompareFold(a.Name, b.Name), strings.Compare(a.Name, b.Name))
	})
	c.tagging.Lock()
	c.tags[accountID] = tags
	c.tagging.Unlock()
	return list, nil
}

// Delete removes the script with its deployments, secrets and triggers. Cloudflare refuses while other Workers are bound to it unless force, which breaks their bindings and deletes the Durable Objects the script implements. A script that is not there counts as deleted.
func (c *Client) Delete(ctx context.Context, accountID, script string, force bool) error {
	params := cfworkers.ScriptDeleteParams{AccountID: sdk.String(accountID)}
	if force {
		params.Force = sdk.Bool(true)
	}
	_, err := c.scripts.Delete(ctx, script, params)
	return session.Gone(err)
}

// Upload is what a Worker is made of: code, static assets, or both.
type Upload struct {
	Name string
	// File is the name of the module the script starts in, such as "index.js", and Source its text. Both are empty for a Worker of Assets alone.
	File   string
	Source []byte
	// Modules are the others, by the paths they are imported from, such as "lib/auth.js". Those without a ContentType get their extension's.
	Modules []Module
	// Assets are the files it serves, nil for none.
	Assets *Assets
	// KeepAssets keeps the files that the script's newest version serves, if it has any, where Assets is nil.
	KeepAssets bool
	// CompatibilityDate is the runtime the code was written for, as "2006-01-02". Empty keeps that of the script Publish replaces, and is today's for a new one.
	CompatibilityDate string
	// CompatibilityFlags turn features of the runtime on or off, such as "nodejs_compat". Nil keeps those of the script Publish replaces.
	CompatibilityFlags []string
}

// ErrExists is Create's answer for a name that is taken.
var ErrExists = errors.New("a Worker with this name already exists")

// Create uploads a new script and deploys it. It fails with ErrExists rather than replace a script. Nothing leads to the new one yet: SetWorkersDev, AttachDomain or AddRoute do.
func (c *Client) Create(ctx context.Context, accountID string, u Upload) error {
	// An upload to a taken name would replace the script there.
	now, err := c.current(ctx, accountID, u.Name)
	if err != nil {
		return err
	}
	if now != nil {
		return ErrExists
	}
	return c.upload(ctx, accountID, u, nil)
}

// Publish uploads a script and gives it all the traffic, whether it is new, as by Create, or replaces the one of its name. The code and the assets are then u's alone, while the bindings, secrets, triggers and settings of the script stay.
func (c *Client) Publish(ctx context.Context, accountID string, u Upload) error {
	now, err := c.current(ctx, accountID, u.Name)
	if err != nil {
		return err
	}
	return c.upload(ctx, accountID, u, now)
}

// current returns the settings of script as the API has them, nil when there is no such script.
func (c *Client) current(ctx context.Context, accountID, script string) (map[string]json.RawMessage, error) {
	now := map[string]json.RawMessage{}
	err := c.session.JSON(ctx, http.MethodGet, scriptPath(accountID, script, "settings"), nil, nil, &now)
	if session.KindOf(err) == session.KindNotFound {
		return nil, nil
	}
	return now, err
}

// UploadVersion uploads u as another version of the script of its name and returns it. It takes no traffic until Deploy gives it some; what it does not say, such as the bindings, is that of the newest version. Cloudflare cuts message, which may be empty, after 1,000 bytes.
func (c *Client) UploadVersion(ctx context.Context, accountID string, u Upload, message string) (Version, error) {
	now, err := c.current(ctx, accountID, u.Name)
	if err != nil {
		return Version{}, err
	}
	metadata, err := u.metadata(now, keptByVersion)
	if err != nil {
		return Version{}, err
	}
	if err := c.keepExports(ctx, accountID, u.Name, metadata); err != nil {
		return Version{}, err
	}
	if message != "" {
		metadata["annotations"] = map[string]string{"workers/message": message}
	}
	// Without this a binding that the newest version lost meanwhile would be left out without a word.
	strict := url.Values{"bindings_inherit": {"strict"}}
	var made apiVersion
	if err := c.send(ctx, http.MethodPost, scriptPath(accountID, u.Name, "versions"), strict, accountID, u, metadata, &made); err != nil {
		return Version{}, err
	}
	return made.version(), nil
}

// upload sends u in place of the script whose settings are now, nil for none, and deploys it.
func (c *Client) upload(ctx context.Context, accountID string, u Upload, now map[string]json.RawMessage) error {
	metadata, err := u.metadata(now, kept)
	if err != nil {
		return err
	}
	if now != nil {
		if err := c.keepExports(ctx, accountID, u.Name, metadata); err != nil {
			return err
		}
	}
	return c.send(ctx, http.MethodPut, scriptPath(accountID, u.Name), nil, accountID, u, metadata, nil)
}

// send uploads u's files with metadata, and reads the answer into result unless it is nil.
func (c *Client) send(ctx context.Context, method, path string, query url.Values, accountID string, u Upload, metadata map[string]any, result any) error {
	if u.File == "" && (u.Assets == nil || len(u.Source) > 0 || len(u.Modules) > 0) {
		return errors.New("a Worker needs a main module or static assets")
	}
	if u.Assets == nil && u.KeepAssets {
		has, err := c.hasAssets(ctx, accountID, u.Name)
		if err != nil {
			return err
		}
		if has {
			metadata["keep_assets"] = true
		}
	}
	if u.Assets != nil {
		config, err := u.Assets.config()
		if err != nil {
			return err
		}
		token, err := c.uploadAssets(ctx, accountID, u.Name, u.Assets)
		if err != nil {
			return err
		}
		metadata["assets"] = map[string]any{"jwt": token, "config": config}
	}
	data, err := segjson.Marshal(metadata)
	if err != nil {
		return err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	// A buffer takes every write.
	_ = form.WriteField("metadata", string(data))
	add := func(name, contentType string, content []byte) {
		header := textproto.MIMEHeader{}
		header.Set("Content-Disposition", multipart.FileContentDisposition(name, name))
		header.Set("Content-Type", contentType)
		part, _ := form.CreatePart(header)
		_, _ = part.Write(content)
	}
	if u.File != "" {
		add(u.File, esModule, u.Source)
	}
	for _, m := range u.Modules {
		add(m.Name, cmp.Or(m.ContentType, moduleType(m.Name)), m.Content)
	}
	if err := form.Close(); err != nil {
		return err
	}
	resp, err := c.session.Do(ctx, method, path, query, form.FormDataContentType(), &body)
	if err != nil {
		return err
	}
	if result == nil {
		return session.Read(resp, nil)
	}
	return session.Read(resp, &struct {
		sdk.Status
		Result any `json:"result"`
	}{Result: result})
}

// hasAssets reports whether the script serves static assets, which only the list of scripts tells of one without a binding to them.
func (c *Client) hasAssets(ctx context.Context, accountID, script string) (bool, error) {
	var page struct {
		sdk.Status
		Result []struct {
			ID        string `json:"id"`
			HasAssets bool   `json:"has_assets"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.scripts.List(ctx, cfworkers.ScriptListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return false, err
	}
	if err := session.Read(resp, &page); err != nil {
		return false, err
	}
	for i := range page.Result {
		if page.Result[i].ID == script {
			return page.Result[i].HasAssets, nil
		}
	}
	return false, nil
}

// kept are the settings of a script's code that an upload has to repeat to keep, and keptByVersion those that a version has of its own.
var (
	kept          = []string{"cache_options", "limits", "logpush", "observability", "placement", "tags", "tail_consumers", "usage_model"}
	keptByVersion = []string{"cache_options", "limits", "placement", "usage_model"}
)

// metadata is what goes with u's files, but for the assets. now are the settings of the script it replaces, nil for none, and repeat those of them to send again.
func (u Upload) metadata(now map[string]json.RawMessage, repeat []string) (map[string]any, error) {
	metadata := map[string]any{}
	keep := func(key string) {
		if raw := now[key]; len(raw) > 0 && string(raw) != "null" {
			metadata[key] = raw
		}
	}
	keep("compatibility_date")
	keep("compatibility_flags")
	if u.CompatibilityDate != "" || metadata["compatibility_date"] == nil {
		metadata["compatibility_date"] = cmp.Or(u.CompatibilityDate, time.Now().UTC().Format(time.DateOnly))
	}
	if u.CompatibilityFlags != nil {
		metadata["compatibility_flags"] = u.CompatibilityFlags
	}

	var had []struct{ Name, Type string }
	if raw := now["bindings"]; len(raw) > 0 {
		if err := segjson.Unmarshal(raw, &had); err != nil {
			return nil, fmt.Errorf("reading the script's bindings: %w", err)
		}
	}
	bound := []map[string]string{}
	for _, b := range had {
		switch {
		case b.Type != "assets":
			// By name, as nobody can read a secret back to send it again.
			bound = append(bound, map[string]string{"type": "inherit", "name": b.Name})
		case u.Assets == nil && u.KeepAssets:
			bound = append(bound, map[string]string{"type": b.Type, "name": b.Name})
		}
	}
	if u.Assets != nil && u.Assets.Binding != "" {
		bound = append(bound, map[string]string{"type": "assets", "name": u.Assets.Binding})
	}
	// They go without code too, so that a script's secrets are never dropped without a word.
	if len(bound) > 0 {
		metadata["bindings"] = bound
	}
	if u.File == "" {
		return metadata, nil
	}

	metadata["main_module"] = u.File
	for _, key := range repeat {
		keep(key)
	}
	if raw, ok := metadata["placement"].(json.RawMessage); ok {
		placement := map[string]any{}
		if err := segjson.Unmarshal(raw, &placement); err != nil {
			return nil, fmt.Errorf("reading the script's placement: %w", err)
		}
		// These tell how it went, and are not for setting.
		delete(placement, "status")
		delete(placement, "last_analyzed_at")
		metadata["placement"] = placement
		if len(placement) == 0 {
			delete(metadata, "placement")
		}
	}
	return metadata, nil
}

// esModule is the type of a JavaScript module that imports and exports.
const esModule = "application/javascript+module"

// moduleType is the type Cloudflare takes a module of this name as.
func moduleType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".js", ".mjs":
		return esModule
	case ".cjs":
		return "application/javascript"
	case ".json":
		return "application/json"
	case ".map":
		return "application/source-map"
	case ".wasm":
		return "application/wasm"
	case ".txt", ".html", ".sql":
		return "text/plain"
	}
	return "application/octet-stream"
}

// Settings returns what the script's latest version runs with.
func (c *Client) Settings(ctx context.Context, accountID, script string) (Settings, error) {
	// The SDK's binding is a union that drops what it does not know; every field of it is wanted here.
	var got scriptSettings
	if err := c.session.JSON(ctx, http.MethodGet, scriptPath(accountID, script, "settings"), nil, nil, &got); err != nil {
		return Settings{}, err
	}
	return got.settings(), nil
}

// scriptSettings are a script's settings as the API gives them.
type scriptSettings struct {
	runtime
	Bindings  bindings  `json:"bindings"`
	Placement placement `json:"placement"`
}

func (g scriptSettings) settings() Settings {
	s := g.runtime.settings(g.Bindings)
	s.Placement = g.Placement.String()
	return s
}

// placement is where a script is to run: a mode, or places to run near, which stand on their own or in a list.
type placement struct {
	Mode string `json:"mode"`
	place
	Target []place `json:"target"`
}

type place struct{ Region, Host, Hostname string }

func (p placement) String() string {
	var near []string
	for _, at := range append([]place{p.place}, p.Target...) {
		if name := cmp.Or(at.Region, at.Host, at.Hostname); name != "" {
			near = append(near, name)
		}
	}
	return cmp.Or(strings.Join(near, ", "), p.Mode)
}

// runtime is what a script's settings and a version's have in common.
type runtime struct {
	CompatibilityDate  string   `json:"compatibility_date"`
	CompatibilityFlags []string `json:"compatibility_flags"`
	UsageModel         string   `json:"usage_model"`
	Limits             struct {
		CPUMillis int64 `json:"cpu_ms"`
	} `json:"limits"`
}

func (r runtime) settings(b bindings) Settings {
	return Settings{CompatibilityDate: r.CompatibilityDate, CompatibilityFlags: r.CompatibilityFlags, UsageModel: r.UsageModel, CPULimit: time.Duration(r.Limits.CPUMillis) * time.Millisecond, Bindings: b}
}

// bindings decodes a script's bindings, those of types newer than this package too.
type bindings []Binding

// targetKeys are the fields that name what a binding leads to, the most telling first: a binding has one or two of them.
var targetKeys = []string{"text", "json", "namespace_id", "database_id", "bucket_name", "queue_name", "service", "workflow_name", "class_name", "index_name", "instance_name", "dataset", "pipeline", "secret_name", "certificate_id",
	"dispatch_namespace", "namespace", "destination_address", "tunnel_id", "network_id", "service_id", "app_id", "stream", "id"}

// targetKeyRank maps each target key to its priority order in targetKeys.
var targetKeyRank = func() map[string]int {
	m := make(map[string]int, len(targetKeys))
	for i, k := range targetKeys {
		m[k] = i
	}
	return m
}()

func bindingText(r gjson.Result) string {
	switch r.Type {
	case gjson.String:
		return r.Str
	case gjson.Null:
		return ""
	case gjson.JSON:
		return string(pretty.UglyInPlace([]byte(r.Raw)))
	default:
		return r.Raw
	}
}

func (b *bindings) UnmarshalJSON(data []byte) error {
	if !gjson.ValidBytes(data) {
		var all []map[string]json.RawMessage
		return segjson.Unmarshal(data, &all)
	}
	root := gjson.ParseBytes(data)
	if root.Type == gjson.Null {
		// No list at all says less than an empty one.
		return nil
	}
	if !root.IsArray() {
		var all []map[string]json.RawMessage
		return segjson.Unmarshal(data, &all)
	}
	var list bindings
	var badElem bool
	root.ForEach(func(_, elem gjson.Result) bool {
		if elem.Type == gjson.Null {
			list = append(list, Binding{})
			return true
		}
		if !elem.IsObject() {
			badElem = true
			return false
		}
		var one Binding
		var jsonTarget string
		bestRank := len(targetKeys)
		bestTarget := ""
		if rt := elem.Get("type"); rt.Exists() {
			one.Type = bindingText(rt)
		}
		known := bindingFields[one.Type]
		elem.ForEach(func(k, v gjson.Result) bool {
			key := k.Str
			switch key {
			case "name":
				one.Name = bindingText(v)
			case "type":
			case "class_name":
				one.Class = bindingText(v)
			case "script_name":
				one.Script = bindingText(v)
			case "entrypoint":
				one.Entrypoint = bindingText(v)
			case "environment":
				one.Environment = bindingText(v)
			case "jurisdiction":
				one.Jurisdiction = bindingText(v)
			}
			if key == "json" && one.Type == "json" {
				jsonTarget = string(pretty.UglyInPlace([]byte(v.Raw)))
			}
			if rank, ok := targetKeyRank[key]; ok && rank < bestRank {
				if val := bindingText(v); val != "" {
					bestRank, bestTarget = rank, val
				}
			}
			if !one.more && key != "name" && key != "type" && v.Type != gjson.Null && !slices.Contains(known, key) {
				one.more = true
			}
			return true
		})
		if one.Type == "json" && jsonTarget != "" {
			one.Target = jsonTarget
		} else {
			one.Target = bestTarget
		}
		list = append(list, one)
		return true
	})
	if badElem {
		var all []map[string]json.RawMessage
		return segjson.Unmarshal(data, &all)
	}
	if list == nil {
		list = bindings{}
	}
	slices.SortStableFunc(list, func(a, b Binding) int { return strings.Compare(a.Name, b.Name) })
	*b = list
	return nil
}

// Secrets returns the names of the script's secrets.
func (c *Client) Secrets(ctx context.Context, accountID, script string) ([]Secret, error) {
	var page struct {
		sdk.Status
		Result []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.scripts.Secrets.List(ctx, script, cfworkers.ScriptSecretListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list := make([]Secret, len(page.Result))
	for i, s := range page.Result {
		list[i] = Secret{Name: s.Name, Type: s.Type}
	}
	slices.SortFunc(list, func(a, b Secret) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// ErrSecretExists is AddSecret's answer for a name that is taken.
var ErrSecretExists = errors.New("a secret with this name exists already")

// AddSecret adds the secret name and deploys the script with it. It fails with ErrSecretExists rather than replace a value, which nobody could read back.
func (c *Client) AddSecret(ctx context.Context, accountID, script, name, value string) error {
	now, err := c.Secrets(ctx, accountID, script)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(now, func(s Secret) bool { return s.Name == name }) {
		return ErrSecretExists
	}
	return c.PutSecret(ctx, accountID, script, name, value)
}

// PutSecret adds the secret name or replaces its value, and deploys the script with it.
func (c *Client) PutSecret(ctx context.Context, accountID, script, name, value string) error {
	text := cfworkers.ScriptSecretUpdateParamsBodyWorkersBindingKindSecretText{
		Name: sdk.String(name), Text: sdk.String(value)}
	text.Type.Value, text.Type.Present = cfworkers.ScriptSecretUpdateParamsBodyWorkersBindingKindSecretTextTypeSecretText, true
	_, err := c.scripts.Secrets.Update(ctx, script, cfworkers.ScriptSecretUpdateParams{AccountID: sdk.String(accountID), Body: text})
	return err
}

// errSecretName is a name the API's paths cannot carry.
var errSecretName = errors.New("a secret's name cannot be empty, \".\" or \"..\"")

// DeleteSecret removes the secret name, and deploys the script without it. One that is not there counts as deleted.
func (c *Client) DeleteSecret(ctx context.Context, accountID, script, name string) error {
	// "secrets/.." is the script, and a DELETE there would take all of it.
	if name == "" || name == "." || name == ".." {
		return errSecretName
	}
	params := cfworkers.ScriptSecretDeleteParams{AccountID: sdk.String(accountID)}
	escaped := url.PathEscape(name)
	if escaped != name {
		params.URLEncoded = sdk.Bool(true)
	}
	_, err := c.scripts.Secrets.Delete(ctx, script, escaped, params)
	return session.Gone(err)
}

// perPage is how many items a page of deployments or versions holds.
const perPage = 25

// page reads the page number n, from 1, of a list into result, and reports whether there is another. The session's JSON leaves out the page's place in the list.
func (c *Client) page(ctx context.Context, path string, n int, result any) (count func(got int) bool, err error) {
	resp, err := c.session.Do(ctx, http.MethodGet, path, url.Values{"page": {strconv.Itoa(n)}, "per_page": {strconv.Itoa(perPage)}}, "", nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		sdk.Status
		Result json.RawMessage `json:"result"`
		Info   struct {
			TotalPages *int `json:"total_pages"`
		} `json:"result_info"`
	}
	if err := session.Read(resp, &envelope); err != nil {
		return nil, err
	}
	if err := segjson.Unmarshal(envelope.Result, result); err != nil {
		return nil, fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	return func(got int) bool {
		if envelope.Info.TotalPages != nil {
			return n < *envelope.Info.TotalPages
		}
		return got == perPage
	}, nil
}
