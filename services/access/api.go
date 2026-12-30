// Package access shows and changes an account's Zero Trust Access: the applications it guards, who gets into them, the service tokens programs sign in with, and who signed in. Client is for a program's own use, View for an app's screen.
package access

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"
	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// The types of the applications CreateApp and UpdateApp take. Those of the other types list, show and delete, but are edited in Cloudflare's dashboard.
const (
	// SelfHosted is a site on the account's own domains, or a host of a private network, with Access in front.
	SelfHosted = "self_hosted"
	// SaaS is somebody else's service that has Access sign people in.
	SaaS = "saas"
	// Bookmark is a tile of the App Launcher, which guards nothing.
	Bookmark = "bookmark"
)

// The types of a Destination that a new one can have.
const (
	// Public is a hostname with an optional path.
	Public = "public"
	// Private is a hostname, IP address or range of a private network, which people reach with Cloudflare's client.
	Private = "private"
	// Worker is a Workers script with every address that leads to it, and WorkerPreviews the URLs of its versions alone. The Address is the script's ID, which stays when its name changes.
	Worker         = "worker"
	WorkerPreviews = "preview_worker"
	// AllWorkers and AllWorkerPreviews are those of every script of the account.
	AllWorkers        = "all_workers"
	AllWorkerPreviews = "all_preview_workers"
)

// Destination is a place an application guards.
type Destination struct {
	// Type is one of the types above, or another that changes keep and never add, such as "via_mcp_server_portal".
	Type string
	// Address is a Public destination's hostname and path, such as "app.example.com/admin", a Private one's hostname, IP address or range, such as "10.0.0.0/24", and what names one of another type. It is empty for a type that is one place alone, such as AllWorkers.
	Address string
	// Ports are the port of a Private destination, or a range such as "8000-8099", empty for all.
	Ports string
	// Protocol is "tcp" or "udp" for a Private destination, empty for both.
	Protocol string
	// fields are the destination as Cloudflare keeps it.
	fields fields
	raw    json.RawMessage
}

func (d Destination) rawFields() fields {
	if d.fields != nil {
		return d.fields
	}
	if len(d.raw) == 0 {
		return nil
	}
	var f fields
	_ = segjson.Unmarshal(d.raw, &f)
	return f
}

// App is an application Access guards.
type App struct {
	ID, Name string
	// Type is SelfHosted, SaaS, Bookmark or another of Cloudflare's names, such as "infrastructure".
	Type string
	// Domain is the primary address, which the App Launcher opens, and all there is of a Bookmark's. An application made from Destinations alone has none.
	Domain       string
	Destinations []Destination
	// SignOn is how a SaaS application's service has Access sign people in.
	SignOn SignOn
	// Session is how long a sign-in lasts, such as "24h", empty for Cloudflare's default.
	Session string
	// LoginMethods are the IDs of the identity providers people can use, empty for all of the account's.
	LoginMethods []string
	// AutoRedirect skips the choice of a login method, which takes exactly one of LoginMethods.
	AutoRedirect bool
	// Launcher is whether the App Launcher shows the application.
	Launcher bool
	// Logo is the address of the picture the App Launcher shows, empty for none.
	Logo string
	// Policies decide who gets in, the first one that matches; without any, nobody does, but everyone sees a Bookmark. UpdateApp can add, remove and reorder reusable ones, and reorder those that are the application's own.
	Policies []Policy
	// Audience is the "aud" claim of the tokens the application's server receives.
	Audience         string
	Created, Updated time.Time
	fields           fields
	raw              json.RawMessage
}

func (a App) rawFields() fields {
	if a.fields != nil {
		return a.fields
	}
	if len(a.raw) == 0 {
		return nil
	}
	var f fields
	_ = segjson.Unmarshal(a.raw, &f)
	return f
}

// Label is the application's name, or without one its address or ID.
func (a App) Label() string { return cmp.Or(a.Name, a.Address(), a.ID) }

// Address is the primary address, or without one the first destination's.
func (a App) Address() string {
	if a.Domain == "" && len(a.Destinations) > 0 {
		return a.Destinations[0].Label()
	}
	return a.Domain
}

// Label is the destination's address, with its ports.
func (d Destination) Label() string {
	switch {
	case d.Ports == "":
		return d.Address
	case strings.Contains(d.Address, ":"):
		return "[" + d.Address + "]:" + d.Ports
	}
	return d.Address + ":" + d.Ports
}

// Editable reports whether Update takes the application.
func (a App) Editable() bool {
	return a.Type == SelfHosted || a.Type == Bookmark || a.Type == SaaS && (a.SignOn.Protocol == OIDC || a.SignOn.Protocol == SAML)
}

// shownApp are the fields App holds, or that nobody has to read.
var shownApp = []string{"id", "uid", "aud", "name", "type", "domain", "destinations", "self_hosted_domains", "session_duration", "allowed_idps", "auto_redirect_to_identity", "app_launcher_visible", "logo_url", "policies", "created_at", "updated_at"}

// shownDestination are the fields Destination holds.
var shownDestination = []string{"type", "uri", "hostname", "cidr", "port_range", "l4_protocol", "worker_id", "mcp_server_id"}

// Settings returns what App has no field for, such as the attributes of the cookie and the paths of a destination that are open to everyone, by name. Update keeps them.
func (a App) Settings() []Setting {
	hidden := shownApp
	if a.Type == SaaS && a.Editable() {
		hidden = append([]string{"saas_app"}, hidden...)
	}
	list := a.rawFields().settings(hidden...)
	if a.Type == SaaS && a.Editable() {
		for _, s := range a.SignOn.fields.settings(shownSignOn...) {
			list = append(list, Setting{"saas_app." + s.Name, s.Value})
		}
	}
	for i, d := range a.Destinations {
		for _, s := range d.rawFields().settings(shownDestination...) {
			list = append(list, Setting{"destinations[" + strconv.Itoa(i) + "]." + s.Name, s.Value})
		}
	}
	return list
}

// Setting is something Cloudflare keeps that no field here holds, with its value as JSON unless it is a string.
type Setting struct {
	Name, Value string
}

// fields are an object of the API as it came, so that writing it back loses nothing.
type fields map[string]json.RawMessage

// get decodes the field name into v, and leaves v alone when it is absent, null or of another type.
func (f fields) get(name string, v any) {
	if raw, ok := f[name]; ok {
		_ = segjson.Unmarshal(raw, v)
	}
}

func (f fields) text(name string) string {
	if raw, ok := f[name]; ok {
		var s string
		if segjson.Unmarshal(raw, &s) == nil {
			return s
		}
	}
	return ""
}

func (f fields) flag(name string, def bool) bool {
	if raw, ok := f[name]; ok {
		b := def
		if segjson.Unmarshal(raw, &b) == nil {
			return b
		}
	}
	return def
}

func (f fields) integer(name string) int {
	if raw, ok := f[name]; ok {
		var n int
		if segjson.Unmarshal(raw, &n) == nil {
			return n
		}
	}
	return 0
}

func (f fields) set(name string, v any) { f[name], _ = segjson.Marshal(v) }

// setOrDrop is set for text whose absence means the default.
func (f fields) setOrDrop(name, v string) {
	if v == "" {
		delete(f, name)
		return
	}
	f.set(name, v)
}

// time decodes a date, zero when there is none.
func (f fields) time(name string) time.Time {
	var t time.Time
	f.get(name, &t)
	return t
}

// writable is a copy of f to send back: without the names given, which are Cloudflare's own to set, and without nulls, which it answers for what is not set and does not take.
func (f fields) writable(but ...string) fields {
	c := fields{}
	for k, v := range f {
		if string(v) != "null" && !slices.Contains(but, k) {
			c[k] = v
		}
	}
	return c
}

func (f fields) settings(but ...string) []Setting {
	var list []Setting
	for _, name := range slices.Sorted(maps.Keys(f)) {
		if !slices.Contains(but, name) {
			list = settingsOf(list, name, f[name])
		}
	}
	return list
}

// settingsOf adds what raw holds to list, one line for each value. Secrets, such as the password Access provisions users with, are left out.
func settingsOf(list []Setting, name string, raw json.RawMessage) []Setting {
	last := name[strings.LastIndexByte(name, '.')+1:]
	if last == "authentication" || last == "private_key" || slices.ContainsFunc([]string{"secret", "password", "token"}, func(s string) bool { return strings.HasSuffix(last, s) }) {
		return list
	}
	switch r := gjson.ParseBytes(raw); {
	case r.Type == gjson.Null:
		return list
	case r.IsObject():
		var object fields
		if segjson.Unmarshal(raw, &object) == nil && object != nil {
			for _, k := range slices.Sorted(maps.Keys(object)) {
				list = settingsOf(list, name+"."+k, object[k])
			}
			return list
		}
	case r.IsArray():
		var items []json.RawMessage
		if segjson.Unmarshal(raw, &items) == nil && items != nil {
			var words []string
			if segjson.Unmarshal(raw, &words) == nil {
				if len(words) > 0 {
					list = append(list, Setting{name, strings.Join(words, ", ")})
				}
				return list
			}
			for i, item := range items {
				list = settingsOf(list, name+"["+strconv.Itoa(i)+"]", item)
			}
			return list
		}
	case r.Type == gjson.String:
		if r.Str == "" || r.Str == "null" {
			return list
		}
		return append(list, Setting{name, r.Str})
	}
	value := string(raw)
	if value == "" || value == "null" {
		return list
	}
	return append(list, Setting{name, value})
}

func destinationOf(f fields) Destination {
	d := Destination{Type: cmp.Or(f.text("type"), Public), fields: f, Ports: f.text("port_range"), Protocol: f.text("l4_protocol")}
	for _, name := range []string{"uri", "hostname", "cidr", "worker_id", "mcp_server_id"} {
		if d.Address = f.text(name); d.Address != "" {
			break
		}
	}
	return d
}

// isRange reports whether text is an IP address or a range of them.
func isRange(text string) bool {
	if _, err := netip.ParseAddr(text); err == nil {
		return true
	}
	_, err := netip.ParsePrefix(text)
	return err == nil
}

// body is d as Cloudflare takes it.
func (d Destination) body() fields {
	orig := d.rawFields()
	f := orig.writable()
	switch d.Type {
	case Public:
		f.set("type", d.Type)
		f.set("uri", d.Address)
	case Worker, WorkerPreviews:
		f.set("type", d.Type)
		f.set("worker_id", d.Address)
	case AllWorkers, AllWorkerPreviews:
		f.set("type", d.Type)
	case Private:
		f.set("type", Private)
		if d.Address != destinationOf(orig).Address {
			delete(f, "hostname")
			delete(f, "cidr")
			name := "hostname"
			if isRange(d.Address) {
				name = "cidr"
			}
			f.set(name, d.Address)
		}
		f.setOrDrop("port_range", d.Ports)
		f.setOrDrop("l4_protocol", d.Protocol)
	}
	return f
}

func appOf(f fields) App {
	// Being in the App Launcher is the default.
	a := App{
		ID:           f.text("id"),
		Name:         f.text("name"),
		Type:         f.text("type"),
		Domain:       f.text("domain"),
		Audience:     f.text("aud"),
		Session:      f.text("session_duration"),
		AutoRedirect: f.flag("auto_redirect_to_identity", false),
		Launcher:     f.flag("app_launcher_visible", true),
		Logo:         f.text("logo_url"),
		Created:      f.time("created_at"),
		Updated:      f.time("updated_at"),
		fields:       f,
	}
	f.get("allowed_idps", &a.LoginMethods)
	if a.Type == SaaS {
		var on fields
		f.get("saas_app", &on)
		a.SignOn = signOnOf(on)
	}
	var destinations, policies []fields
	f.get("destinations", &destinations)
	if len(destinations) > 0 {
		a.Destinations = make([]Destination, len(destinations))
		for i, d := range destinations {
			a.Destinations[i] = destinationOf(d)
		}
	}
	if a.Type == SelfHosted && len(a.Destinations) == 0 {
		// Applications from before destinations have only their domains.
		var domains []string
		if f.get("self_hosted_domains", &domains); len(domains) == 0 && a.Domain != "" {
			domains = []string{a.Domain}
		}
		if len(domains) > 0 {
			a.Destinations = make([]Destination, len(domains))
			for i, d := range domains {
				a.Destinations[i] = Destination{Type: Public, Address: d}
			}
		}
	}
	f.get("policies", &policies)
	if len(policies) > 0 {
		a.Policies = make([]Policy, len(policies))
		for i, p := range policies {
			a.Policies[i] = policyOf(p)
		}
		slices.SortStableFunc(a.Policies, func(a, b Policy) int { return cmp.Compare(a.Precedence, b.Precedence) })
	}
	return a
}

// link is how an application names a reusable policy.
type link struct {
	ID         string `json:"id"`
	Precedence int    `json:"precedence"`
}

func policyIDs(list []Policy) []string {
	ids := make([]string, len(list))
	for i, p := range list {
		ids[i] = p.ID
	}
	return ids
}

// body is a as Cloudflare takes it, without its policies.
func (a App) body() fields {
	f := a.rawFields().writable("id", "uid", "aud", "created_at", "updated_at", "policies", "self_hosted_domains")
	f.set("name", a.Name)
	f.set("type", cmp.Or(a.Type, SelfHosted))
	f.set("app_launcher_visible", a.Launcher)
	f.setOrDrop("logo_url", a.Logo)
	if a.Type == Bookmark {
		f.set("domain", a.Domain)
		return f
	}
	f.setOrDrop("session_duration", a.Session)
	f.set("allowed_idps", append([]string{}, a.LoginMethods...))
	f.set("auto_redirect_to_identity", a.AutoRedirect)
	if a.Type == SaaS {
		f.set("saas_app", a.SignOn.body())
		return f
	}
	destinations := make([]fields, len(a.Destinations))
	for i, d := range a.Destinations {
		destinations[i] = d.body()
	}
	f.set("destinations", destinations)
	// The primary address is one of the destinations.
	public := make([]string, 0, len(a.Destinations))
	for _, d := range a.Destinations {
		if d.Type == Public {
			public = append(public, d.Address)
		}
	}
	domain := a.Domain
	if domain != "" && !slices.Contains(public, domain) {
		domain = ""
		if len(public) > 0 {
			domain = public[0]
		}
	}
	f.setOrDrop("domain", domain)
	return f
}

// links are the application's policies for a request: a reusable one by its ID, and one without an ID as a whole.
func (a App) links() []any {
	list := make([]any, len(a.Policies))
	for i, p := range a.Policies {
		if p.ID != "" {
			list[i] = link{p.ID, i + 1}
			continue
		}
		own := p.body()
		own.set("precedence", i+1)
		list[i] = own
	}
	return list
}

// Client reads and changes the Access settings of accounts.
type Client struct {
	session   *session.Session
	apps      *zero_trust.AccessApplicationService
	policies  *zero_trust.AccessPolicyService
	groups    *zero_trust.AccessGroupService
	tokens    *zero_trust.AccessServiceTokenService
	providers *zero_trust.IdentityProviderService
	logs      *zero_trust.AccessLogAccessRequestService
	users     *zero_trust.AccessUserService
	lists     *zero_trust.GatewayListService
	postures  *zero_trust.DevicePostureService
	tested    *zero_trust.AccessApplicationPolicyTestUserService
	own       *zero_trust.AccessApplicationPolicyService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	o := s.Options()
	return &Client{session: s, apps: zero_trust.NewAccessApplicationService(o...), policies: zero_trust.NewAccessPolicyService(o...), groups: zero_trust.NewAccessGroupService(o...),
		tokens: zero_trust.NewAccessServiceTokenService(o...), providers: zero_trust.NewIdentityProviderService(o...), logs: zero_trust.NewAccessLogAccessRequestService(o...),
		users: zero_trust.NewAccessUserService(o...), lists: zero_trust.NewGatewayListService(o...), postures: zero_trust.NewDevicePostureService(o...), tested: zero_trust.NewAccessApplicationPolicyTestUserService(o...), own: zero_trust.NewAccessApplicationPolicyService(o...)}
}

// NotEnabled reports whether err is an account without a Zero Trust organization, which every request here answers with. Someone sets it up in Cloudflare's dashboard.
func NotEnabled(err error) bool { return refusedAs(err, "access.api.error.not_enabled") }

// InUse reports whether err is a service token that a policy still names, which Cloudflare does not delete.
func InUse(err error) bool { return refusedAs(err, "access.api.error.service_token_in_use") }

func refusedAs(err error, reason string) bool {
	e, ok := session.AsAPIError(err)
	return ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return strings.HasPrefix(p.Message, reason) })
}

// pageSize is how many items a request for a list asks for.
const pageSize = 100

// allFields reads every page as the API wrote it, since the SDK's union types know only some settings and rules and use heavy reflection. A page that starts over is the end too.
func allFields(ctx context.Context, fetch func(page int64) (*http.Response, error)) ([]fields, error) {
	var list []fields
	var seen map[string]struct{}
	for pageNum := int64(1); ; pageNum++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resp, err := fetch(pageNum)
		if err != nil {
			return nil, err
		}
		if resp == nil {
			break
		}
		var page struct {
			sdk.Status
			Result []fields `json:"result"`
			Info   struct {
				TotalCount int   `json:"total_count"`
				TotalPages int64 `json:"total_pages"`
			} `json:"result_info"`
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]fields, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		added := 0
		for _, f := range page.Result {
			if seen != nil {
				id := string(f["id"])
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
			}
			list = append(list, f)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	return list, nil
}

func byName[T any](list []T, name func(T) string) []T {
	slices.SortStableFunc(list, func(a, b T) int { return input.CompareFold(name(a), name(b)) })
	return list
}

func path(accountID, kind string, id ...string) string {
	p := "accounts/" + url.PathEscape(accountID) + "/access/" + kind
	for _, part := range id {
		p += "/" + url.PathEscape(part)
	}
	return p
}

type wireDestination struct {
	Type        string `json:"type"`
	URI         string `json:"uri"`
	Hostname    string `json:"hostname"`
	CIDR        string `json:"cidr"`
	WorkerID    string `json:"worker_id"`
	MCPServerID string `json:"mcp_server_id"`
	PortRange   string `json:"port_range"`
	L4Protocol  string `json:"l4_protocol"`
}

func destinationOfRaw(raw json.RawMessage) Destination {
	var w wireDestination
	_ = segjson.Unmarshal(raw, &w)
	return Destination{
		Type:     cmp.Or(w.Type, Public),
		Address:  cmp.Or(w.URI, w.Hostname, w.CIDR, w.WorkerID, w.MCPServerID),
		Ports:    w.PortRange,
		Protocol: w.L4Protocol,
		raw:      raw,
	}
}

type wireApp struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Type              string            `json:"type"`
	Domain            string            `json:"domain"`
	Aud               string            `json:"aud"`
	SessionDuration   string            `json:"session_duration"`
	AllowedIdps       []string          `json:"allowed_idps"`
	AutoRedirect      bool              `json:"auto_redirect_to_identity"`
	LauncherVisible   *bool             `json:"app_launcher_visible"`
	LogoURL           string            `json:"logo_url"`
	SaaSApp           json.RawMessage   `json:"saas_app"`
	Destinations      []json.RawMessage `json:"destinations"`
	SelfHostedDomains []string          `json:"self_hosted_domains"`
	Policies          []json.RawMessage `json:"policies"`
	CreatedAt         time.Time         `json:"created_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
}

func appOfRaw(raw json.RawMessage) App {
	var w wireApp
	_, _ = segjson.Parse(raw, &w, segjson.DontCopyRawMessage)
	a := App{
		ID:           w.ID,
		Name:         w.Name,
		Type:         w.Type,
		Domain:       w.Domain,
		Audience:     w.Aud,
		Session:      w.SessionDuration,
		LoginMethods: w.AllowedIdps,
		AutoRedirect: w.AutoRedirect,
		Launcher:     w.LauncherVisible == nil || *w.LauncherVisible,
		Logo:         w.LogoURL,
		Created:      w.CreatedAt,
		Updated:      w.UpdatedAt,
		raw:          raw,
	}
	if a.Type == SaaS && len(w.SaaSApp) > 0 {
		var on fields
		_ = segjson.Unmarshal(w.SaaSApp, &on)
		a.SignOn = signOnOf(on)
	}
	if len(w.Destinations) > 0 {
		a.Destinations = make([]Destination, len(w.Destinations))
		for i, d := range w.Destinations {
			a.Destinations[i] = destinationOfRaw(d)
		}
	}
	if a.Type == SelfHosted && len(a.Destinations) == 0 {
		domains := w.SelfHostedDomains
		if len(domains) == 0 && a.Domain != "" {
			domains = []string{a.Domain}
		}
		if len(domains) > 0 {
			a.Destinations = make([]Destination, len(domains))
			for i, d := range domains {
				a.Destinations[i] = Destination{Type: Public, Address: d}
			}
		}
	}
	if len(w.Policies) > 0 {
		a.Policies = make([]Policy, len(w.Policies))
		for i, p := range w.Policies {
			a.Policies[i] = policyOfRaw(p)
		}
		slices.SortStableFunc(a.Policies, func(a, b Policy) int { return cmp.Compare(a.Precedence, b.Precedence) })
	}
	return a
}

// Apps returns the account's applications by name.
func (c *Client) Apps(ctx context.Context, accountID string) ([]App, error) {
	var list []App
	var seen map[string]struct{}
	for pageNum := int64(1); ; pageNum++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var resp *http.Response
		if _, err := c.apps.List(ctx, zero_trust.AccessApplicationListParams{AccountID: sdk.String(accountID), Page: sdk.Int(pageNum), PerPage: sdk.Int(int64(pageSize))}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		var page struct {
			sdk.Status
			Result []json.RawMessage `json:"result"`
			Info   struct {
				TotalCount int   `json:"total_count"`
				TotalPages int64 `json:"total_pages"`
			} `json:"result_info"`
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]App, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		added := 0
		for _, raw := range page.Result {
			a := appOfRaw(raw)
			if seen != nil {
				if _, dup := seen[a.ID]; dup {
					continue
				}
				seen[a.ID] = struct{}{}
			}
			list = append(list, a)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []App{}
	}
	return byName(list, App.Label), nil
}

// App returns the application id.
func (c *Client) App(ctx context.Context, accountID, id string) (App, error) {
	var f fields
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, "apps", id), nil, nil, &f); err != nil {
		return App{}, err
	}
	return appOf(f), nil
}

// CreateApp adds an application of a's type, SelfHosted when it names none, and its policies: reusable ones by their IDs, and those without an ID as the application's own. The first public destination of a self-hosted one is its primary address. The answer for a SaaS application with OIDC has the client secret, which Cloudflare never gives again.
func (c *Client) CreateApp(ctx context.Context, accountID string, a App) (App, error) {
	a.Type, a.fields, a.raw, a.SignOn.fields = cmp.Or(a.Type, SelfHosted), nil, nil, nil
	if !a.Editable() {
		return App{}, notEditable(a)
	}
	if i := slices.IndexFunc(a.Destinations, func(d Destination) bool { return d.Type == Public }); a.Type == SelfHosted && a.Domain == "" && i >= 0 {
		a.Domain = a.Destinations[i].Address
	}
	body := a.body()
	body.set("policies", a.links())
	var f fields
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, "apps"), nil, body, &f); err != nil {
		return App{}, err
	}
	made := appOf(f)
	if made.Type == SaaS {
		made.SignOn.takeSecret()
		made.fields.set("saas_app", made.SignOn.fields)
	}
	return made, nil
}

func notEditable(a App) error {
	return fmt.Errorf("access: %s is an application of the type %s, which is edited in Cloudflare's dashboard", a.Label(), a.Type)
}

// UpdateApp reads the application id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does every setting App does not hold. An error of change saves nothing, and neither does an application that is not Editable.
func (c *Client) UpdateApp(ctx context.Context, accountID, id string, change func(*App) error) (App, error) {
	a, err := c.App(ctx, accountID, id)
	if err != nil {
		return App{}, err
	}
	if !a.Editable() {
		return App{}, notEditable(a)
	}
	before := policyIDs(a.Policies)
	if err := change(&a); err != nil {
		return App{}, err
	}
	body := a.body()
	// Without policies in the request the application keeps those it has.
	if !slices.Equal(before, policyIDs(a.Policies)) {
		reusable, err := c.Policies(ctx, accountID)
		if err != nil {
			return App{}, err
		}
		list := make([]any, len(a.Policies))
		for i, l := range a.links() {
			list[i] = l
			if known, ok := l.(link); ok && !slices.ContainsFunc(reusable, func(p Policy) bool { return p.ID == known.ID }) {
				list[i] = a.Policies[i].own(known)
			}
		}
		body.set("policies", list)
	}
	var f fields
	if err := c.session.JSON(ctx, http.MethodPut, path(accountID, "apps", id), nil, body, &f); err != nil {
		return App{}, err
	}
	return appOf(f), nil
}

// DeleteApp removes the application id and the policies that are its own. What it guarded is open to everyone who can reach it.
func (c *Client) DeleteApp(ctx context.Context, accountID, id string) error {
	_, err := c.apps.Delete(ctx, id, zero_trust.AccessApplicationDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// RevokeSessions signs everyone out of the application id.
func (c *Client) RevokeSessions(ctx context.Context, accountID, id string) error {
	_, err := c.apps.RevokeTokens(ctx, id, zero_trust.AccessApplicationRevokeTokensParams{AccountID: sdk.String(accountID)}, session.Once())
	return err
}
