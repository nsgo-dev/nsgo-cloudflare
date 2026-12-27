// Package access shows and changes an account's Zero Trust Access: the applications it guards, who gets into them, the service tokens programs sign in with, and who signed in. Client is for a program's own use, View for an app's screen.
package access

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// SelfHosted is the type of the applications Create and Update take: sites on the account's own domains, with Access in front. Applications of the other types list, show and delete, but are edited in Cloudflare's dashboard.
const SelfHosted = "self_hosted"

// Public is the type of a Destination that is a hostname with an optional path.
const Public = "public"

// Destination is a place an application guards.
type Destination struct {
	// Type is Public, or another kind that changes keep and never add, such as "private" or "worker".
	Type string
	// Address is a Public destination's hostname and path, such as "app.example.com/admin", and what names one of another type. It is empty for a type that is one place alone, such as "all_workers".
	Address string
	// fields are the destination as Cloudflare keeps it.
	fields fields
}

// App is an application Access guards.
type App struct {
	ID, Name string
	// Type is SelfHosted or another of Cloudflare's names, such as "saas" or "infrastructure".
	Type string
	// Domain is the primary address, which the App Launcher opens. An application made from Destinations alone has none.
	Domain       string
	Destinations []Destination
	// Session is how long a sign-in lasts, such as "24h", empty for Cloudflare's default.
	Session string
	// LoginMethods are the IDs of the identity providers people can use, empty for all of the account's.
	LoginMethods []string
	// AutoRedirect skips the choice of a login method, which takes exactly one of LoginMethods.
	AutoRedirect bool
	// Launcher is whether the App Launcher shows the application.
	Launcher bool
	// Policies decide who gets in, the first one that matches; without any, nobody does. Update can add, remove and reorder reusable ones, and leaves the rest of the application's policies alone.
	Policies []Policy
	// Audience is the "aud" claim of the tokens the application's server receives.
	Audience         string
	Created, Updated time.Time
	fields           fields
}

// Label is the application's name, or without one its address or ID.
func (a App) Label() string { return cmp.Or(a.Name, a.Address(), a.ID) }

// Address is the primary address, or without one the first destination's.
func (a App) Address() string {
	if a.Domain == "" && len(a.Destinations) > 0 {
		return a.Destinations[0].Address
	}
	return a.Domain
}

// Editable reports whether Update takes the application.
func (a App) Editable() bool { return a.Type == SelfHosted }

// shownApp are the fields App holds, or that nobody has to read.
var shownApp = []string{"id", "uid", "aud", "name", "type", "domain", "destinations", "self_hosted_domains", "session_duration", "allowed_idps", "auto_redirect_to_identity", "app_launcher_visible", "policies", "created_at", "updated_at"}

// shownDestination are the fields Destination holds.
var shownDestination = []string{"type", "uri", "hostname", "cidr", "port_range", "worker_id", "mcp_server_id"}

// Settings returns what App has no field for, such as the attributes of the cookie and the paths of a destination that are open to everyone, by name. Update keeps them.
func (a App) Settings() []Setting {
	list := a.fields.settings(shownApp...)
	for i, d := range a.Destinations {
		for _, s := range d.fields.settings(shownDestination...) {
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
		_ = json.Unmarshal(raw, v)
	}
}

func (f fields) set(name string, v any) { f[name], _ = json.Marshal(v) }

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
	var object fields
	if json.Unmarshal(raw, &object) == nil && object != nil {
		for _, k := range slices.Sorted(maps.Keys(object)) {
			list = settingsOf(list, name+"."+k, object[k])
		}
		return list
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) == nil && items != nil {
		var words []string
		if json.Unmarshal(raw, &words) == nil {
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
	value := string(raw)
	var text string
	if json.Unmarshal(raw, &text) == nil {
		value = text
	}
	if value == "" || value == "null" {
		return list
	}
	return append(list, Setting{name, value})
}

func destinationOf(f fields) Destination {
	d := Destination{Type: Public, fields: f}
	f.get("type", &d.Type)
	for _, name := range []string{"uri", "hostname", "cidr", "worker_id", "mcp_server_id"} {
		if d.Address == "" {
			f.get(name, &d.Address)
		}
	}
	port := ""
	if f.get("port_range", &port); port != "" {
		d.Address += ":" + port
	}
	return d
}

// body is d as Cloudflare takes it.
func (d Destination) body() fields {
	f := d.fields.writable()
	if d.Type == Public {
		f.set("type", Public)
		f.set("uri", d.Address)
	}
	return f
}

func appOf(f fields) App {
	// Being in the App Launcher is the default.
	a := App{Launcher: true, fields: f, Created: f.time("created_at"), Updated: f.time("updated_at")}
	f.get("id", &a.ID)
	f.get("name", &a.Name)
	f.get("type", &a.Type)
	f.get("domain", &a.Domain)
	f.get("aud", &a.Audience)
	f.get("session_duration", &a.Session)
	f.get("allowed_idps", &a.LoginMethods)
	f.get("auto_redirect_to_identity", &a.AutoRedirect)
	f.get("app_launcher_visible", &a.Launcher)
	var destinations, policies []fields
	f.get("destinations", &destinations)
	for _, d := range destinations {
		a.Destinations = append(a.Destinations, destinationOf(d))
	}
	if a.Type == SelfHosted && len(a.Destinations) == 0 {
		// Applications from before destinations have only their domains.
		var domains []string
		if f.get("self_hosted_domains", &domains); len(domains) == 0 && a.Domain != "" {
			domains = []string{a.Domain}
		}
		for _, d := range domains {
			a.Destinations = append(a.Destinations, Destination{Type: Public, Address: d})
		}
	}
	f.get("policies", &policies)
	for _, p := range policies {
		a.Policies = append(a.Policies, policyOf(p))
	}
	slices.SortStableFunc(a.Policies, func(a, b Policy) int { return cmp.Compare(a.Precedence, b.Precedence) })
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
	f := a.fields.writable("id", "uid", "aud", "created_at", "updated_at", "policies", "self_hosted_domains")
	f.set("name", a.Name)
	f.set("type", cmp.Or(a.Type, SelfHosted))
	f.setOrDrop("session_duration", a.Session)
	f.set("allowed_idps", append([]string{}, a.LoginMethods...))
	f.set("auto_redirect_to_identity", a.AutoRedirect)
	f.set("app_launcher_visible", a.Launcher)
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

func (a App) links() []link {
	list := make([]link, len(a.Policies))
	for i, p := range a.Policies {
		list[i] = link{p.ID, i + 1}
	}
	return list
}

// LoginMethod is an identity provider of the account.
type LoginMethod struct {
	ID, Name string
	// Type is Cloudflare's name of it, such as "google-apps" or OneTimePIN.
	Type string
}

// OneTimePIN is the type of the login method that emails a code.
const OneTimePIN = "onetimepin"

// Client reads and changes the Access settings of accounts.
type Client struct {
	session   *session.Session
	apps      *zero_trust.AccessApplicationService
	policies  *zero_trust.AccessPolicyService
	groups    *zero_trust.AccessGroupService
	tokens    *zero_trust.AccessServiceTokenService
	providers *zero_trust.IdentityProviderService
	logs      *zero_trust.AccessLogAccessRequestService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	o := s.Options()
	return &Client{session: s, apps: zero_trust.NewAccessApplicationService(o...), policies: zero_trust.NewAccessPolicyService(o...), groups: zero_trust.NewAccessGroupService(o...),
		tokens: zero_trust.NewAccessServiceTokenService(o...), providers: zero_trust.NewIdentityProviderService(o...), logs: zero_trust.NewAccessLogAccessRequestService(o...)}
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
func allFields(ctx context.Context, fetch func(page int64, dst any) error) ([]fields, error) {
	var list []fields
	var seen map[string]struct{}
	for pageNum := int64(1); ; pageNum++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var page struct {
			Result []fields `json:"result"`
			Info   struct {
				TotalCount int   `json:"total_count"`
				TotalPages int64 `json:"total_pages"`
			} `json:"result_info"`
		}
		if err := fetch(pageNum, &page); err != nil {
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
	slices.SortStableFunc(list, func(a, b T) int { return strings.Compare(strings.ToLower(name(a)), strings.ToLower(name(b))) })
	return list
}

func path(accountID, kind string, id ...string) string {
	p := "accounts/" + url.PathEscape(accountID) + "/access/" + kind
	for _, part := range id {
		p += "/" + url.PathEscape(part)
	}
	return p
}

// Apps returns the account's applications by name.
func (c *Client) Apps(ctx context.Context, accountID string) ([]App, error) {
	found, err := allFields(ctx, func(page int64, dst any) error {
		_, err := c.apps.List(ctx, zero_trust.AccessApplicationListParams{AccountID: cloudflare.F(accountID), Page: cloudflare.F(page), PerPage: cloudflare.F(int64(pageSize))}, option.WithResponseBodyInto(dst))
		return err
	})
	if err != nil {
		return nil, err
	}
	list := make([]App, len(found))
	for i, f := range found {
		list[i] = appOf(f)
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

// CreateApp adds a self-hosted application with a's public destinations, the first of which is its primary address, and the reusable policies a names.
func (c *Client) CreateApp(ctx context.Context, accountID string, a App) (App, error) {
	a.Type, a.fields = SelfHosted, nil
	if a.Domain == "" && len(a.Destinations) > 0 {
		a.Domain = a.Destinations[0].Address
	}
	body := a.body()
	body.set("policies", a.links())
	var f fields
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, "apps"), nil, body, &f); err != nil {
		return App{}, err
	}
	return appOf(f), nil
}

// UpdateApp reads the application id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does every setting App does not hold. An error of change saves nothing, and neither does an application that is not Editable.
func (c *Client) UpdateApp(ctx context.Context, accountID, id string, change func(*App) error) (App, error) {
	a, err := c.App(ctx, accountID, id)
	if err != nil {
		return App{}, err
	}
	if !a.Editable() {
		return App{}, fmt.Errorf("access: %s is an application of the type %s, not %s", a.Label(), a.Type, SelfHosted)
	}
	before := policyIDs(a.Policies)
	if err := change(&a); err != nil {
		return App{}, err
	}
	body := a.body()
	// Without policies in the request the application keeps those it has, which may be its own rather than reusable ones.
	if !slices.Equal(before, policyIDs(a.Policies)) {
		body.set("policies", a.links())
	}
	var f fields
	if err := c.session.JSON(ctx, http.MethodPut, path(accountID, "apps", id), nil, body, &f); err != nil {
		return App{}, err
	}
	return appOf(f), nil
}

// DeleteApp removes the application id and the policies that are its own. What it guarded is open to everyone who can reach it.
func (c *Client) DeleteApp(ctx context.Context, accountID, id string) error {
	_, err := c.apps.Delete(ctx, id, zero_trust.AccessApplicationDeleteParams{AccountID: cloudflare.F(accountID)})
	return session.Gone(err)
}

// RevokeSessions signs everyone out of the application id.
func (c *Client) RevokeSessions(ctx context.Context, accountID, id string) error {
	_, err := c.apps.RevokeTokens(ctx, id, zero_trust.AccessApplicationRevokeTokensParams{AccountID: cloudflare.F(accountID)}, session.Once())
	return err
}

// LoginMethods returns the account's identity providers by name.
func (c *Client) LoginMethods(ctx context.Context, accountID string) ([]LoginMethod, error) {
	var list []LoginMethod
	var seen map[string]struct{}
	for pageNum := int64(1); ; pageNum++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var page struct {
			Result []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"result"`
			Info struct {
				TotalCount int   `json:"total_count"`
				TotalPages int64 `json:"total_pages"`
			} `json:"result_info"`
		}
		if _, err := c.providers.List(ctx, zero_trust.IdentityProviderListParams{AccountID: cloudflare.F(accountID), Page: cloudflare.F(pageNum), PerPage: cloudflare.F(int64(pageSize))}, option.WithResponseBodyInto(&page)); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]LoginMethod, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		added := 0
		for _, p := range page.Result {
			if seen != nil {
				if _, dup := seen[p.ID]; dup {
					continue
				}
				seen[p.ID] = struct{}{}
			}
			list = append(list, LoginMethod{ID: p.ID, Name: p.Name, Type: p.Type})
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []LoginMethod{}
	}
	return byName(list, func(m LoginMethod) string { return cmp.Or(m.Name, m.Type) }), nil
}
