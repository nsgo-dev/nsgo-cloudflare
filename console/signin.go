package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/console/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// SignIn asks for an API token, or for the global key of accounts that still use it, and tries it before it hands it over. It fills what holds it, and keeps nothing itself: an app puts the credentials in the system's keychain, as through Scope.Secrets.
type SignIn struct {
	// Name is the app's, which the token gets on Cloudflare's page.
	Name string
	// Config sends the trial request, and stays the session's. The zero value reaches Cloudflare.
	Config session.Config
	// Done gets the session and its credentials once Cloudflare has accepted them and they reach an account; required.
	Done func(*session.Session, session.Credentials)
	// Demo, when set, has a button of its own, for showing cftest.Demo's account.
	Demo func()
	// Below stands under the form, such as the sign-ins an app has kept.
	Below core.Node
	// TokenOnly leaves out the global key, which can do everything its user can. The token's field, then the only one, has the focus from the start where there is a keyboard.
	TokenOnly bool
	TestID    string
}

type permission struct {
	Key  string `json:"key"`
	Type string `json:"type"`
}

// permissions are what the console's services use. Cloudflare's page leaves out a key it does not know without a word, and its documentation (https://developers.cloudflare.com/fundamentals/api/how-to/account-owned-token-template/) lists none for the last two lines: those were found by trying, query_cache being Hyperdrive's.
var permissions = []permission{
	{"account_settings", "read"}, {"account_analytics", "read"}, {"workers_scripts", "edit"}, {"workers_routes", "edit"}, {"workers_kv_storage", "edit"}, {"workers_r2", "edit"}, {"d1", "edit"}, {"queues", "edit"}, {"page", "edit"},
	{"zone", "edit"}, {"zone_settings", "edit"}, {"analytics", "read"}, {"dns", "edit"}, {"cache", "purge"}, {"ssl_and_certificates", "read"}, {"firewall_services", "edit"}, {"page_rules", "edit"},
	{"access", "edit"}, {"access_acct", "edit"}, {"access_audit_log", "read"}, {"account_api_tokens", "read"},
	{"ai", "edit"}, {"aig", "edit"}, {"argotunnel", "edit"}, {"challenge_widgets", "edit"}, {"vectorize", "edit"}, {"query_cache", "edit"}, {"access_service_token", "edit"}, {"email_routing_address", "edit"},
	{"zone_waf", "edit"}, {"dynamic_redirect", "edit"}, {"zone_transform_rules", "edit"}, {"managed_headers", "edit"}, {"cache_settings", "edit"}, {"config_settings", "edit"}, {"origin", "edit"}, {"response_compression", "edit"}, {"email_routing_rule", "edit"},
}

// tokenURL opens Cloudflare's token form with the app's name and the permissions filled in, for the user to trim.
func tokenURL(name string) string {
	data, err := json.Marshal(permissions)
	if err != nil {
		panic(err)
	}
	q := url.Values{"permissionGroupKeys": {string(data)}, "accountId": {"*"}, "zoneId": {"all"}, "name": {name}}
	return "https://dash.cloudflare.com/profile/api-tokens?" + q.Encode()
}

// errNoAccount is a sign-in with credentials Cloudflare takes that lead nowhere.
var errNoAccount = errors.New("no account")

// explain is why a sign-in failed.
func explain(cx *core.Scope, err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errNoAccount):
		return locales.ReachesNoAccount(cx)
	case session.KindOf(err) == session.KindSignedOut:
		return locales.NotAccepted(cx, session.Message(err))
	}
	return kit.Explain(cx, err)
}

// Render implements core.Node.
func (s SignIn) Render(cx *core.Scope) core.Node {
	global := core.NewSignal(cx, false)
	token, email, key := core.NewSignal(cx, ""), core.NewSignal(cx, ""), core.NewSignal(cx, "")
	busy := core.NewSignal(cx, false)
	problem := core.NewSignal[error](cx, nil)
	credentials := func() session.Credentials {
		if global.Get() {
			return session.Credentials{Email: email.Get(), Key: key.Get()}.Trimmed()
		}
		return session.Credentials{Token: token.Get()}.Trimmed()
	}
	connect := func() {
		c := core.Untracked(cx, credentials)
		if !c.Valid() || busy.GetUntracked() {
			return
		}
		busy.Set(true)
		problem.Set(nil)
		ses := session.New(c, s.Config)
		var ctx context.Context
		cx.Run(func() { ctx = cx.Context() })
		go func() {
			accounts, err := ses.Accounts(ctx)
			if err == nil && len(accounts) == 0 {
				err = errNoAccount
			}
			cx.Post(func() {
				busy.Set(false)
				if err != nil {
					problem.Set(err)
					return
				}
				s.Done(ses, c)
			})
		}()
	}
	// A phone would cover half the page with its keyboard.
	keyboard := core.Untracked(cx, cx.Env().HardwareKeyboard)
	input := func(label string, value *core.Signal[string], masked bool, id string) core.Node {
		return ui.Input{AutoFocus: s.TokenOnly && keyboard, Label: label, Value: value.Get, OnChange: value.Set, OnSubmit: func(string) { connect() }, SubmitBehavior: core.SubmitBehaviorSubmit, Masked: masked, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: id}
	}
	field := func(label string, value *core.Signal[string], masked bool, id string) core.Node {
		return core.VStack(core.Style{Gap: 6}, core.Text{Content: label, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})}, input(label, value, masked, id))
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		cx.Env().Language()
		var method, demo core.Node
		if !s.TokenOnly {
			method = ui.Tabs[bool]{Variant: ui.TabsSegmented, Equal: true, Label: locales.SignInTitle(cx), Value: global.Get, OnChange: global.Set, TestID: "method",
				Options: []ui.Option[bool]{{Value: false, Label: locales.ApiToken(cx), TestID: "use-token"}, {Value: true, Label: locales.GlobalKey(cx), TestID: "use-key"}}}
		}
		if s.Demo != nil {
			demo = ui.Button{Text: locales.Demo(cx), Variant: ui.ButtonGhost, OnPress: s.Demo, Style: core.Style{Width: core.Pct(100)}, TestID: "demo"}
		}
		return core.Scroll{Style: ui.FillRest, TestID: s.TestID, Children: []core.Node{core.View{Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Padding: core.All(24), PaddingEnv: core.EnvAll(core.EnvSafeArea), MinHeight: core.Pct(100)}, Children: []core.Node{
			core.VStack(core.Style{Width: core.Pct(100), MaxWidth: core.Pt(360), Gap: 16},
				core.Text{Content: locales.SignInTitle(cx), Role: core.RoleHeader, Style: core.Style{FontSize: 24, LineHeight: 32, FontWeight: ui.Semibold, LetterSpacing: -0.6}},
				method,
				core.Show{When: global.Get,
					Then: func(cx *core.Scope) core.Node {
						return core.VStack(core.Style{Gap: 12}, field(locales.EmailAddress(cx), email, false, "email"), field(locales.GlobalKey(cx), key, true, "key"))
					},
					Else: func(cx *core.Scope) core.Node {
						// The tabs above name the field where they stand.
						control := input
						if s.TokenOnly {
							control = field
						}
						return core.VStack(core.Style{Gap: 10}, control(locales.ApiToken(cx), token, true, "token"), ui.Link{Text: locales.CreateToken(cx), Href: tokenURL(s.Name), Style: core.Style{Color: ui.ColorInfo, FontSize: 13}})
					}},
				core.Show{When: func() bool { return problem.Get() != nil }, Then: func(cx *core.Scope) core.Node {
					return core.Text{ContentFunc: func() string { return explain(cx, problem.Get()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "problem"}
				}},
				ui.Button{Text: locales.Connect(cx), Busy: busy.Get, Disabled: func() bool { return !credentials().Valid() }, OnPress: connect, Style: core.Style{Width: core.Pct(100)}, TestID: "connect"},
				demo,
				s.Below,
			),
		}}}}
	})
}
