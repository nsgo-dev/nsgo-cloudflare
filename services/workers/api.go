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
	"slices"
	"strconv"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfworkers "github.com/cloudflare/cloudflare-go/v7/workers"
	cfzones "github.com/cloudflare/cloudflare-go/v7/zones"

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
	Bindings  []Binding
}

// Binding is something a script reaches by name in its env.
type Binding struct {
	Name string
	// Type is the API's word, such as "kv_namespace", "d1", "plain_text" or "secret_text".
	Type string
	// Target is what it is bound to: a namespace's or database's ID, a bucket's or queue's name, a variable's text. It is empty for a secret, and for a binding that has nothing to name, such as "ai".
	Target string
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

	upkeep    upkeep
	session   *session.Session
	scripts   *cfworkers.ScriptService
	domains   *cfworkers.DomainService
	routes    *cfworkers.RouteService
	subdomain *cfworkers.SubdomainService
	zones     *cfzones.ZoneService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{Dial: dialer(s.HTTPClient()), upkeep: defaultUpkeep, session: s, scripts: cfworkers.NewScriptService(s.Options()...), domains: cfworkers.NewDomainService(s.Options()...),
		routes: cfworkers.NewRouteService(s.Options()...), subdomain: cfworkers.NewSubdomainService(s.Options()...), zones: cfzones.NewZoneService(s.Options()...)}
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
	found, err := session.All(ctx, c.scripts.ListAutoPaging(ctx, cfworkers.ScriptListParams{AccountID: cloudflare.F(accountID)}))
	if err != nil {
		return nil, err
	}
	list := make([]Script, 0, len(found))
	for _, s := range found {
		list = append(list, Script{Name: s.ID, Created: s.CreatedOn, Modified: s.ModifiedOn, Handlers: s.Handlers, UsageModel: string(s.UsageModel),
			CompatibilityDate: s.CompatibilityDate, DeployedFrom: s.LastDeployedFrom})
	}
	slices.SortFunc(list, func(a, b Script) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.Name, b.Name))
	})
	return list, nil
}

// Delete removes the script with its deployments, secrets and triggers. Cloudflare refuses while other Workers are bound to it unless force, which breaks their bindings and deletes the Durable Objects the script implements. A script that is not there counts as deleted.
func (c *Client) Delete(ctx context.Context, accountID, script string, force bool) error {
	params := cfworkers.ScriptDeleteParams{AccountID: cloudflare.F(accountID)}
	if force {
		params.Force = cloudflare.F(true)
	}
	_, err := c.scripts.Delete(ctx, script, params)
	return session.Gone(err)
}

// Upload is a new Worker of one JavaScript module.
type Upload struct {
	Name string
	// File is the module's name, such as "index.js", and Source its text.
	File   string
	Source []byte
	// CompatibilityDate is the runtime the module was written for, as "2006-01-02"; today's when empty.
	CompatibilityDate string
}

// ErrExists is Create's answer for a name that is taken.
var ErrExists = errors.New("a Worker with this name already exists")

// Create uploads a new script and deploys it. It fails with ErrExists rather than replace a script. Nothing leads to the new one yet: SetWorkersDev, AttachDomain or AddRoute do.
func (c *Client) Create(ctx context.Context, accountID string, u Upload) error {
	// An upload to a taken name would replace the script there.
	switch err := c.session.JSON(ctx, http.MethodGet, scriptPath(accountID, u.Name, "settings"), nil, nil, nil); {
	case err == nil:
		return ErrExists
	case session.KindOf(err) != session.KindNotFound:
		return err
	}
	metadata, err := json.Marshal(map[string]any{"main_module": u.File, "compatibility_date": cmp.Or(u.CompatibilityDate, time.Now().UTC().Format(time.DateOnly))})
	if err != nil {
		return err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	// A buffer takes every write.
	_ = form.WriteField("metadata", string(metadata))
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", multipart.FileContentDisposition(u.File, u.File))
	header.Set("Content-Type", "application/javascript+module")
	part, _ := form.CreatePart(header)
	_, _ = part.Write(u.Source)
	if err := form.Close(); err != nil {
		return err
	}
	resp, err := c.session.Do(ctx, http.MethodPut, scriptPath(accountID, u.Name), nil, form.FormDataContentType(), &body)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// Settings returns what the script's latest version runs with.
func (c *Client) Settings(ctx context.Context, accountID, script string) (Settings, error) {
	// The SDK's binding is a union that drops what it does not know; every field of it is wanted here.
	var got struct {
		runtime
		Bindings  bindings  `json:"bindings"`
		Placement placement `json:"placement"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, scriptPath(accountID, script, "settings"), nil, nil, &got); err != nil {
		return Settings{}, err
	}
	s := got.settings(got.Bindings)
	s.Placement = got.Placement.String()
	return s, nil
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
}

func (r runtime) settings(b bindings) Settings {
	return Settings{CompatibilityDate: r.CompatibilityDate, CompatibilityFlags: r.CompatibilityFlags, UsageModel: r.UsageModel, Bindings: b}
}

// bindings decodes a script's bindings, those of types newer than this package too.
type bindings []Binding

// targetKeys are the fields that name what a binding leads to, the most telling first: a binding has one or two of them.
var targetKeys = []string{"text", "json", "namespace_id", "database_id", "bucket_name", "queue_name", "service", "class_name", "workflow_name", "index_name", "instance_name", "dataset", "pipeline", "secret_name", "certificate_id",
	"dispatch_namespace", "namespace", "destination_address", "tunnel_id", "network_id", "service_id", "app_id", "stream", "id"}

func (b *bindings) UnmarshalJSON(data []byte) error {
	var all []map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	text := func(raw json.RawMessage) string {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		if string(raw) == "null" {
			return ""
		}
		var compact bytes.Buffer
		if json.Compact(&compact, raw) != nil {
			return ""
		}
		return compact.String()
	}
	*b = make(bindings, len(all))
	for i, fields := range all {
		one := Binding{Name: text(fields["name"]), Type: text(fields["type"])}
		for _, key := range targetKeys {
			if raw, ok := fields[key]; ok && one.Target == "" {
				one.Target = text(raw)
			}
		}
		(*b)[i] = one
	}
	slices.SortStableFunc(*b, func(a, b Binding) int { return strings.Compare(a.Name, b.Name) })
	return nil
}

// Secrets returns the names of the script's secrets.
func (c *Client) Secrets(ctx context.Context, accountID, script string) ([]Secret, error) {
	found, err := session.All(ctx, c.scripts.Secrets.ListAutoPaging(ctx, script, cfworkers.ScriptSecretListParams{AccountID: cloudflare.F(accountID)}))
	if err != nil {
		return nil, err
	}
	list := make([]Secret, 0, len(found))
	for _, s := range found {
		list = append(list, Secret{Name: s.Name, Type: string(s.Type)})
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
	_, err := c.scripts.Secrets.Update(ctx, script, cfworkers.ScriptSecretUpdateParams{AccountID: cloudflare.F(accountID), Body: cfworkers.ScriptSecretUpdateParamsBodyWorkersBindingKindSecretText{
		Name: cloudflare.F(name), Text: cloudflare.F(value), Type: cloudflare.F(cfworkers.ScriptSecretUpdateParamsBodyWorkersBindingKindSecretTextTypeSecretText)}})
	return err
}

// DeleteSecret removes the secret name, and deploys the script without it. One that is not there counts as deleted.
func (c *Client) DeleteSecret(ctx context.Context, accountID, script, name string) error {
	params := cfworkers.ScriptSecretDeleteParams{AccountID: cloudflare.F(accountID)}
	escaped := url.PathEscape(name)
	if escaped != name {
		params.URLEncoded = cloudflare.F(true)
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
	defer resp.Body.Close()
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Info   struct {
			TotalPages *int `json:"total_pages"`
		} `json:"result_info"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	if err := json.Unmarshal(envelope.Result, result); err != nil {
		return nil, fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	return func(got int) bool {
		if envelope.Info.TotalPages != nil {
			return n < *envelope.Info.TotalPages
		}
		return got == perPage
	}, nil
}
