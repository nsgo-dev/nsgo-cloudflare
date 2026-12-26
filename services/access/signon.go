package access

import (
	"net/url"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
)

func (s SignOn) same(o SignOn) bool {
	return s.Protocol == o.Protocol && sameSet(s.Redirects, o.Redirects) && sameSet(s.Scopes, o.Scopes) && s.PKCE == o.PKCE && s.Refresh == o.Refresh && s.Launch == o.Launch && s.EntityID == o.EntityID && s.Consumer == o.Consumer && s.NameID == o.NameID
}

// merge puts into now what a form changed from old to next, and reports false when something of it was changed elsewhere too.
func (now *SignOn) merge(old, next SignOn) bool {
	list := func(now *[]string, old, next []string) bool {
		if sameSet(next, old) || sameSet(next, *now) {
			return true
		}
		if !sameSet(*now, old) {
			return false
		}
		*now = next
		return true
	}
	return list(&now.Redirects, old.Redirects, next.Redirects) && list(&now.Scopes, old.Scopes, next.Scopes) && set(&now.PKCE, old.PKCE, next.PKCE) && set(&now.Refresh, old.Refresh, next.Refresh) && set(&now.Launch, old.Launch, next.Launch) &&
		set(&now.EntityID, old.EntityID, next.EntityID) && set(&now.Consumer, old.Consumer, next.Consumer) && set(&now.NameID, old.NameID, next.NameID)
}

// signOnFields are the fields of a SaaS application's SignOn.
type signOnFields struct {
	old SignOn
	// made is an application that is there, whose protocol stays, and tiled one that the App Launcher shows.
	made, tiled                                bool
	protocol, launch, entity, consumer, nameID *core.Signal[string]
	redirects                                  *kit.Tags
	scopes                                     *core.Signal[[]string]
	pkce, refresh                              *core.Signal[bool]
}

func newSignOnFields(cx *core.Scope, a App) *signOnFields {
	s := a.SignOn
	text := func(of string) *core.Signal[string] { return core.NewSignal(cx, of) }
	return &signOnFields{old: s, made: a.ID != "", tiled: a.Launcher, protocol: text(s.Protocol), launch: text(s.Launch), entity: text(s.EntityID), consumer: text(s.Consumer), nameID: text(s.NameID),
		redirects: kit.NewTags(cx, s.Redirects, func(tags, before []string) []string { return cleaned(tags, before, strings.TrimSpace) }), scopes: core.NewSignalFunc(cx, s.Scopes, slices.Equal[[]string]),
		pkce: core.NewSignal(cx, s.PKCE), refresh: core.NewSignal(cx, s.Refresh)}
}

// next is what the fields describe.
func (f *signOnFields) next() SignOn {
	s := f.old
	s.Protocol = f.protocol.Get()
	if s.Protocol == OIDC {
		s.Redirects, s.Scopes, s.PKCE, s.Refresh, s.Launch = f.redirects.Get(), f.scopes.Get(), f.pkce.Get(), f.refresh.Get(), typed(f.launch.Get(), s.Launch)
		return s
	}
	s.EntityID, s.Consumer, s.NameID = typed(f.entity.Get(), s.EntityID), typed(f.consumer.Get(), s.Consumer), f.nameID.Get()
	return s
}

// isRedirect reports whether text is an address to send people back to, which for a program on a device may have a scheme of its own.
func isRedirect(text string) bool {
	u, err := url.Parse(text)
	return err == nil && u.Scheme != "" && (u.Host != "" || strings.HasPrefix(u.Path, "/")) && u.Fragment == "" && !strings.ContainsAny(text, " \t")
}

// bad is the first of the redirect URLs that nobody can be sent to, but for those that were there.
func (f *signOnFields) bad(list []string) string {
	for _, u := range list {
		if !isRedirect(u) && !slices.Contains(f.old.Redirects, u) {
			return u
		}
	}
	return ""
}

func (f *signOnFields) badURL(value *core.Signal[string], was string) bool {
	v := typed(value.Get(), was)
	return v != "" && v != was && !isURL(v)
}

func (f *signOnFields) badLaunch() bool { return f.badURL(f.launch, f.old.Launch) }

// valid reports whether a, which has what the fields say, is whole.
func (f *signOnFields) valid(a App) bool {
	s := a.SignOn
	if s.Protocol == OIDC {
		// The tile of an application with OIDC leads nowhere without an address, but one that was so before may stay.
		launches := s.Launch != "" || !a.Launcher || f.made && f.tiled && f.old.Launch == ""
		return len(s.Redirects) > 0 && f.bad(s.Redirects) == "" && launches && !f.badLaunch()
	}
	return s.EntityID != "" && s.Consumer != "" && !f.badURL(f.consumer, f.old.Consumer)
}

func protocolText(protocol string) string {
	if protocol == OIDC {
		return "OpenID Connect"
	}
	return strings.ToUpper(protocol)
}

func (f *signOnFields) fields(cx *core.Scope) core.Node {
	protocol := kit.Field{Label: locales.Protocol(cx), Control: core.Text{Content: protocolText(f.old.Protocol), Style: ui.TypeBody, TestID: "saas-protocol"}}
	if !f.made {
		protocol.Control = ui.Select[string]{Options: []ui.Option[string]{{Value: OIDC, Label: protocolText(OIDC), TestID: "protocol-oidc"}, {Value: SAML, Label: protocolText(SAML), TestID: "protocol-saml"}}, Value: f.protocol.Get, OnChange: f.protocol.Set, Label: locales.Protocol(cx), Style: selectStyle, TestID: "saas-protocol"}
	}
	return core.VStack(core.Style{Gap: 20}, protocol, core.Dynamic(func(cx *core.Scope) core.Node {
		if f.protocol.Get() == OIDC {
			return f.oidc(cx)
		}
		return f.saml(cx)
	}))
}

func (f *signOnFields) oidc(cx *core.Scope) core.Node {
	// A scope that no list here has stays a choice, to untick.
	offered := slices.Clone(scopes)
	for _, s := range f.old.Scopes {
		if !slices.Contains(offered, s) {
			offered = append(offered, s)
		}
	}
	boxes := make([]core.Node, len(offered))
	for i, scope := range offered {
		boxes[i] = ui.Checkbox{Text: scope, Checked: func() bool { return slices.Contains(f.scopes.Get(), scope) }, TestID: "scope-" + scope,
			// Without the first the service does not learn who it is.
			Disabled: func() bool { return scope == scopes[0] && slices.Contains(f.scopes.Get(), scope) },
			OnChange: func(on bool) {
				now := f.scopes.GetUntracked()
				f.scopes.Set(slices.DeleteFunc(slices.Clone(offered), func(s string) bool {
					if s == scope {
						return !on
					}
					return !slices.Contains(now, s)
				}))
			}}
	}
	grants := f.old.grantsNow()
	// Cloudflare gives no refresh tokens beside these flows, which are chosen in its dashboard.
	browser := slices.Contains(grants, "hybrid") || slices.Contains(grants, "implicit")
	return core.VStack(core.Style{Gap: 20},
		kit.Field{Label: locales.RedirectUrls(cx), Control: core.VStack(core.Style{Gap: 6},
			f.redirects.Input(ui.TagInput{Placeholder: "https://app.example.com/callback", Label: locales.RedirectUrls(cx), TestID: "saas-redirects", Style: core.Style{Width: core.Pct(100)}, RemoveLabel: func(u string) string { return locales.Remove(cx, u) }}),
			core.Show{When: func() bool { return f.bad(f.redirects.Entered()) != "" }, Then: func(cx *core.Scope) core.Node {
				return complaint(func() string { return locales.BadRedirect(cx, f.bad(f.redirects.Entered())) }, "bad-redirect")
			}})},
		kit.Field{Label: locales.Scopes(cx), Control: core.HStack(core.Style{Gap: 16, Wrap: core.Wrap}, boxes...)},
		toggle(f.pkce, locales.Pkce(cx), "saas-pkce"),
		core.Show{When: func() bool { return !browser }, Then: func(cx *core.Scope) core.Node {
			return toggle(f.refresh, locales.RefreshTokens(cx), "saas-refresh")
		}})
}

// launchField is where the tile of an application with OIDC leads, since only its service can start a sign-in. It stays while what it holds keeps the form from being saved.
func (f *signOnFields) launchField(cx *core.Scope) core.Node {
	field := kit.TextField(locales.LaunchUrl(cx), f.launch, ui.Input{KeyboardType: core.KeyboardURL, Placeholder: "https://app.example.com", TestID: "saas-launch", Invalid: f.badLaunch})
	field.Rule = locales.BadUrl(cx)
	return field
}

func (f *signOnFields) saml(cx *core.Scope) core.Node {
	consumer := kit.TextField(locales.ConsumerUrl(cx), f.consumer, ui.Input{KeyboardType: core.KeyboardURL, Placeholder: "https://app.example.com/sso/saml", TestID: "saas-consumer", Invalid: func() bool { return f.badURL(f.consumer, f.old.Consumer) }})
	consumer.Rule = locales.BadUrl(cx)
	names := []ui.Option[string]{{Value: "email", Label: locales.Email(cx), TestID: "name-email"}, {Value: "id", Label: locales.UserId(cx), TestID: "name-id"}}
	return core.VStack(core.Style{Gap: 20},
		kit.TextField(locales.EntityId(cx), f.entity, ui.Input{Placeholder: "https://app.example.com", TestID: "saas-entity"}),
		consumer,
		kit.Field{Label: locales.NameId(cx), Control: ui.Select[string]{Options: names, Value: f.nameID.Get, OnChange: f.nameID.Set, Placeholder: locales.Standard(cx), Label: locales.NameId(cx), Style: selectStyle, TestID: "saas-name-id"}})
}

// keyShown is how much of a public key shows; its button copies all of it.
const keyShown = 48

// signOn is what a SaaS application's service has to know of Access, and what it told Cloudflare.
func (d *appPage) signOn(cx *core.Scope, s SignOn) core.Node {
	list := []core.Node{ui.FormRow{Title: locales.Protocol(cx), Value: func() string { return protocolText(s.Protocol) }}}
	copied := func(title, value, testID string) {
		if value == "" {
			return
		}
		row := long(cx, title, value).(ui.FormRow)
		row.TestID = testID
		list = append(list, row)
	}
	told := func(title, value string) {
		if value != "" {
			list = append(list, ui.FormRow{Title: title, Detail: value})
		}
	}
	if s.Protocol == OIDC {
		copied(locales.ClientId(cx), s.ClientID, "saas-client-id")
		if at := func() string { o, _ := d.org.Get(); return o.provider(s.ClientID) }(); at != "" {
			copied(locales.ConfigUrl(cx), at+"/.well-known/openid-configuration", "saas-config")
			copied(locales.Issuer(cx), at, "saas-issuer")
			copied(locales.AuthUrl(cx), at+"/authorization", "saas-authorization")
			copied(locales.TokenUrl(cx), at+"/token", "saas-token")
			copied(locales.KeysUrl(cx), at+"/jwks", "saas-keys")
			copied(locales.UserInfoUrl(cx), at+"/userinfo", "saas-userinfo")
		}
		told(locales.RedirectUrls(cx), strings.Join(s.Redirects, "\n"))
		told(locales.Scopes(cx), strings.Join(s.Scopes, ", "))
		var flows []string
		for _, grant := range s.grantsNow() {
			flows = append(flows, grantText(cx, grant))
		}
		told(locales.Flows(cx), strings.Join(flows, ", "))
		told(locales.LaunchUrl(cx), s.Launch)
	} else {
		copied(locales.SsoEndpoint(cx), s.Endpoint, "saas-endpoint")
		copied(locales.Issuer(cx), s.Issuer, "saas-issuer")
		if s.Endpoint != "" {
			copied(locales.Metadata(cx), s.Endpoint+"/saml-metadata", "saas-metadata")
		}
		if s.PublicKey != "" {
			shown := s.PublicKey
			if len(shown) > keyShown {
				shown = shown[:keyShown] + "…"
			}
			list = append(list, ui.FormRow{Title: locales.PublicKey(cx), Detail: shown, DetailStyle: core.Style{FontFamily: ui.Mono}, Control: kit.CopyButton(cx, locales.PublicKey(cx), func() string { return s.PublicKey }), TestID: "saas-key"})
		}
		told(locales.EntityId(cx), s.EntityID)
		told(locales.ConsumerUrl(cx), s.Consumer)
		switch s.NameID {
		case "email":
			told(locales.NameId(cx), locales.Email(cx))
		case "id":
			told(locales.NameId(cx), locales.UserId(cx))
		default:
			told(locales.NameId(cx), s.NameID)
		}
	}
	return ui.FormSection{Title: locales.SingleSignOn(cx), Children: list, TestID: "sign-on"}
}

// grantText is what a flow of OIDC is called.
func grantText(cx *core.Scope, grant string) string {
	switch grant {
	case withCode:
		return locales.WithCode(cx)
	case withPKCE:
		return locales.Pkce(cx)
	case withRefresh:
		return locales.RefreshTokens(cx)
	case "hybrid":
		return locales.WithHybrid(cx)
	case "implicit":
		return locales.WithImplicit(cx)
	}
	return strings.ReplaceAll(grant, "_", " ")
}
