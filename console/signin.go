package console

import (
	"context"
	"errors"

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
	// Services are those the token is for, whose Permissions Cloudflare's page is asked for: Services() when nil.
	Services []Service
	// Config sends the trial request, and stays the session's. The zero value reaches Cloudflare. With its ReadOnly only a token that reads is asked for.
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
	services := s.Services
	if services == nil {
		services = Services()
	}
	link := func(text, id string, readOnly bool) core.Node {
		return ui.Link{Text: text, Href: TokenURL(s.Name, services, readOnly), Style: core.Style{Color: ui.ColorInfo, FontSize: 13}, TestID: id}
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
						return core.VStack(core.Style{Gap: 10}, control(locales.ApiToken(cx), token, true, "token"),
							core.HStack(core.Style{Gap: 16, RowGap: 8, Wrap: core.Wrap},
								core.Show{When: func() bool { return !s.Config.ReadOnly }, Then: func(*core.Scope) core.Node { return link(locales.CreateToken(cx), "create-token", false) }},
								link(locales.CreateReadToken(cx), "create-read-token", true)))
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
