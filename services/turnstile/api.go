// Package turnstile shows and changes an account's Turnstile widgets, which tell people from bots on a web page: Client for a program's own use, View for an app's screen.
package turnstile

import (
	"cmp"
	"context"
	"net"
	"slices"
	"strings"
	"time"
	"unicode"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfturnstile "github.com/cloudflare/cloudflare-go/v7/turnstile"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Mode is how much of a widget a visitor sees.
type Mode string

const (
	// Managed asks a visitor to tick a box when Cloudflare is unsure of them, NonInteractive only shows that it checks, and Invisible shows nothing.
	Managed        Mode = "managed"
	NonInteractive Mode = "non-interactive"
	Invisible      Mode = "invisible"
)

// Clearance is which of the zone's challenges a visitor who passed a widget skips from then on.
type Clearance string

const (
	NoClearance         Clearance = "no_clearance"
	ClearNonInteractive Clearance = "jschallenge"
	ClearManaged        Clearance = "managed"
	ClearInteractive    Clearance = "interactive"
)

// China is the Region of a widget served from inside China, on hosts of its own.
const China = "china"

// Widget is a Turnstile widget.
type Widget struct {
	// Sitekey names the widget, and is public.
	Sitekey string
	Name    string
	// Domains are the hostnames whose pages, and those of their subdomains, may show the widget.
	Domains   []string
	Mode      Mode
	Clearance Clearance
	// Region is "world" or China. It is chosen as the widget is made.
	Region            string
	Created, Modified time.Time
	// Secret checks the widget's tokens on a server. List leaves it empty.
	Secret string
}

// host is where the widget's script and its check are.
func (w Widget) host() string {
	if w.Region == China {
		return "https://challenges.cloudflare-cn.com"
	}
	return "https://challenges.cloudflare.com"
}

// PageSnippet is the HTML that shows the widget. In a form it adds the field cf-turnstile-response, the token a server checks.
func (w Widget) PageSnippet() string {
	return `<script src="` + w.host() + `/turnstile/v0/api.js" async defer></script>

<div class="cf-turnstile" data-sitekey="` + w.Sitekey + `"></div>`
}

// CheckURL is where a server sends a token to learn whether it is good.
func (w Widget) CheckURL() string { return w.host() + "/turnstile/v0/siteverify" }

// Languages are what CheckSnippet writes, by the names of their files' extensions.
var Languages = []string{"js", "go", "sh"}

// CheckSnippet is the server's check of a token in one of Languages, JavaScript for any other. It reads the secret from the environment, so that it is not in the code.
func (w Widget) CheckSnippet(language string) string {
	switch language {
	case "go":
		return `resp, err := http.PostForm("` + w.CheckURL() + `", url.Values{
	"secret":   {os.Getenv("TURNSTILE_SECRET")},
	"response": {r.FormValue("cf-turnstile-response")},
})
if err != nil {
	return err
}
defer resp.Body.Close()
var result struct {
	Success bool ` + "`json:\"success\"`" + `
}
if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
	return err
}
if !result.Success {
	return errors.New("not verified")
}`
	case "sh":
		return `curl ` + w.CheckURL() + ` \
  --data-urlencode "secret=$TURNSTILE_SECRET" \
  --data-urlencode "response=$TOKEN"`
	}
	return `const form = await request.formData();
const response = await fetch("` + w.CheckURL() + `", {
  method: "POST",
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify({
    secret: process.env.TURNSTILE_SECRET,
    response: form.get("cf-turnstile-response"),
  }),
});
const { success } = await response.json();
if (!success) {
  return new Response("Not verified", { status: 403 });
}`
}

// ValidDomain reports whether name can be one of a widget's Domains: a hostname without a scheme, port, path or wildcard.
func ValidDomain(name string) bool {
	if name == "localhost" || net.ParseIP(name) != nil {
		return true
	}
	if len(name) > 253 || !strings.Contains(name, ".") {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if label == "" || len(label) > 63 || strings.ContainsFunc(label, func(r rune) bool { return r != '-' && r != '_' && !unicode.In(r, unicode.L, unicode.M, unicode.N) }) {
			return false
		}
	}
	return true
}

// Client reads and changes the widgets of accounts.
type Client struct {
	session *session.Session
	widgets *cfturnstile.WidgetService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, widgets: cfturnstile.NewWidgetService(s.Options()...)}
}

func widgetOf(w *cfturnstile.Widget) Widget {
	return Widget{Sitekey: w.Sitekey, Name: w.Name, Domains: w.Domains, Mode: Mode(w.Mode), Clearance: Clearance(w.ClearanceLevel), Region: string(w.Region), Created: w.CreatedOn, Modified: w.ModifiedOn, Secret: w.Secret}
}

// List returns the account's widgets by name, without their secrets.
func (c *Client) List(ctx context.Context, accountID string) ([]Widget, error) {
	found, err := session.All(ctx, c.widgets.ListAutoPaging(ctx, cfturnstile.WidgetListParams{AccountID: cloudflare.F(accountID), PerPage: cloudflare.F(100.0)}))
	if err != nil {
		return nil, err
	}
	list := make([]Widget, 0, len(found))
	for _, w := range found {
		list = append(list, Widget{Sitekey: w.Sitekey, Name: w.Name, Domains: w.Domains, Mode: Mode(w.Mode), Clearance: Clearance(w.ClearanceLevel), Region: string(w.Region), Created: w.CreatedOn, Modified: w.ModifiedOn})
	}
	slices.SortStableFunc(list, func(a, b Widget) int { return input.CompareFold(a.Name, b.Name) })
	return list, nil
}

// Get returns the widget sitekey with its secret.
func (c *Client) Get(ctx context.Context, accountID, sitekey string) (Widget, error) {
	w, err := c.widgets.Get(ctx, sitekey, cfturnstile.WidgetGetParams{AccountID: cloudflare.F(accountID)})
	if err != nil {
		return Widget{}, err
	}
	return widgetOf(w), nil
}

// Create adds w by its name, domains, mode, clearance and region, and returns it with its sitekey and secret.
func (c *Client) Create(ctx context.Context, accountID string, w Widget) (Widget, error) {
	params := cfturnstile.WidgetNewParams{AccountID: cloudflare.F(accountID), Name: cloudflare.F(w.Name), Domains: cloudflare.F(w.Domains), Mode: cloudflare.F(cfturnstile.WidgetNewParamsMode(cmp.Or(w.Mode, Managed))),
		ClearanceLevel: cloudflare.F(cfturnstile.WidgetNewParamsClearanceLevel(cmp.Or(w.Clearance, NoClearance)))}
	if w.Region != "" {
		params.Region = cloudflare.F(cfturnstile.WidgetNewParamsRegion(w.Region))
	}
	made, err := c.widgets.New(ctx, params, session.Once())
	if err != nil {
		return Widget{}, err
	}
	return widgetOf(made), nil
}

// Update reads the widget again, has change edit its name, domains, mode and clearance and saves the result, so what was changed elsewhere in the meantime stays, as do the settings Widget does not hold, such as hiding Cloudflare's name. An error of change saves nothing.
func (c *Client) Update(ctx context.Context, accountID, sitekey string, change func(*Widget) error) (Widget, error) {
	// The request replaces the whole widget, so what it does not name would fall back to its default.
	now, err := c.widgets.Get(ctx, sitekey, cfturnstile.WidgetGetParams{AccountID: cloudflare.F(accountID)})
	if err != nil {
		return Widget{}, err
	}
	w := widgetOf(now)
	if err := change(&w); err != nil {
		return Widget{}, err
	}
	changed, err := c.widgets.Update(ctx, sitekey, cfturnstile.WidgetUpdateParams{AccountID: cloudflare.F(accountID), Name: cloudflare.F(w.Name), Domains: cloudflare.F(w.Domains),
		Mode: cloudflare.F(cfturnstile.WidgetUpdateParamsMode(w.Mode)), ClearanceLevel: cloudflare.F(cfturnstile.WidgetUpdateParamsClearanceLevel(cmp.Or(w.Clearance, NoClearance))),
		BotFightMode: cloudflare.F(now.BotFightMode), EphemeralID: cloudflare.F(now.EphemeralID), Offlabel: cloudflare.F(now.Offlabel)})
	if err != nil {
		return Widget{}, err
	}
	return widgetOf(changed), nil
}

// RotateSecret gives the widget a new secret and returns the widget with it. The old one keeps working for two hours, or stops at once with now.
func (c *Client) RotateSecret(ctx context.Context, accountID, sitekey string, now bool) (Widget, error) {
	w, err := c.widgets.RotateSecret(ctx, sitekey, cfturnstile.WidgetRotateSecretParams{AccountID: cloudflare.F(accountID), InvalidateImmediately: cloudflare.F(now)}, session.Once())
	if err != nil {
		return Widget{}, err
	}
	return widgetOf(w), nil
}

// Delete removes the widget. Pages that still show it no longer get tokens.
func (c *Client) Delete(ctx context.Context, accountID, sitekey string) error {
	_, err := c.widgets.Delete(ctx, sitekey, cfturnstile.WidgetDeleteParams{AccountID: cloudflare.F(accountID)})
	return session.Gone(err)
}
