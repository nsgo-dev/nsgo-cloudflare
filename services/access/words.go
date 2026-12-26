package access

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
)

// typeText is what a type of application is called.
func typeText(cx *core.Scope, kind string) string {
	switch kind {
	case SelfHosted:
		return locales.SelfHosted(cx)
	case "saas":
		return "SaaS"
	case "ssh", "vnc", "rdp":
		return strings.ToUpper(kind)
	case "app_launcher":
		return locales.AppLauncher(cx)
	case "warp":
		return "WARP"
	case "biso":
		return locales.Isolation(cx)
	case "bookmark":
		return locales.Bookmark(cx)
	case "dash_sso":
		return locales.DashSso(cx)
	case "infrastructure":
		return locales.Infrastructure(cx)
	case "mcp":
		return locales.Mcp(cx)
	case "mcp_portal":
		return locales.McpPortal(cx)
	case "proxy_endpoint":
		return locales.ProxyEndpoint(cx)
	case "end_user":
		return locales.EndUser(cx)
	}
	return kind
}

// destinationText is what a type of destination is called.
func destinationText(cx *core.Scope, kind string) string {
	switch kind {
	case Public:
		return locales.PublicHost(cx)
	case "private":
		return locales.PrivateHost(cx)
	case "worker":
		return "Worker"
	case "preview_worker":
		return locales.WorkerPreviews(cx)
	case "all_workers":
		return locales.AllWorkers(cx)
	case "all_preview_workers":
		return locales.AllPreviews(cx)
	case "via_mcp_server_portal":
		return locales.Mcp(cx)
	}
	return strings.ReplaceAll(kind, "_", " ")
}

func actionText(cx *core.Scope, action string) string {
	switch action {
	case Allow:
		return locales.Allow(cx)
	case Block:
		return locales.Block(cx)
	case Bypass:
		return locales.Bypass(cx)
	case ServiceAuth:
		return locales.ServiceAuth(cx)
	}
	return action
}

// actionBadge is a policy's action in the colour of what it does to a visitor.
func actionBadge(cx *core.Scope, action func() string) core.Node {
	// In a view of its own the badge stands in the middle of its row, which it does not by itself.
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TextFunc: func() string { return actionText(cx, action()) }, VariantFunc: func() ui.BadgeVariant {
		switch action() {
		case Allow:
			return ui.BadgeSuccess
		case Block:
			return ui.BadgeDanger
		case Bypass:
			return ui.BadgeWarn
		}
		return ui.BadgeNeutral
	}}}}
}

// month is the one Cloudflare counts in: a twelfth of 365 days.
const month = 730 * time.Hour

// durationText writes one of Cloudflare's durations, such as "24h" or "forever", as a person would.
func durationText(cx *core.Scope, text string) string {
	if text == Forever {
		return locales.Never(cx)
	}
	d, err := time.ParseDuration(text)
	switch {
	case err != nil:
		return text
	case d == 0:
		return locales.NoSession(cx)
	case d%month == 0 && d%(12*month) != 0:
		return i18n.FormatUnit(cx.Env().Language(), float64(d/month), "month", i18n.LongWidth)
	}
	return kit.Length(cx, d)
}

// durations are the options for a duration of list, with now among them where it belongs whatever it is.
func durations(cx *core.Scope, list []string, now string) []ui.Option[string] {
	length := func(s string) time.Duration { d, _ := time.ParseDuration(s); return d }
	same := func(a, b string) bool {
		return a == b || a != "" && b != "" && a != Forever && b != Forever && length(a) == length(b)
	}
	options := make([]ui.Option[string], 0, len(list)+1)
	placed := now == "" || slices.ContainsFunc(list, func(s string) bool { return same(s, now) })
	for _, s := range list {
		if !placed && (s == Forever || length(s) > length(now)) {
			options, placed = append(options, ui.Option[string]{Value: now, Label: durationText(cx, now)}), true
		}
		if same(s, now) {
			s = now
		}
		options = append(options, ui.Option[string]{Value: s, Label: durationText(cx, s)})
	}
	if !placed {
		options = append(options, ui.Option[string]{Value: now, Label: durationText(cx, now)})
	}
	return options
}

// sessions are the lengths of a sign-in the forms offer.
var sessions = []string{"0s", "15m", "30m", "6h", "12h", "24h", "168h", "730h"}

// methodType is what a type of login method is called.
func methodType(cx *core.Scope, kind string) string {
	switch kind {
	case OneTimePIN:
		return locales.OneTimePin(cx)
	case "azureAD":
		return "Microsoft Entra ID"
	case "google":
		return "Google"
	case GoogleWorkspace:
		return "Google Workspace"
	case "github":
		return "GitHub"
	case "facebook":
		return "Facebook"
	case "linkedin":
		return "LinkedIn"
	case "duo":
		return "Duo"
	case "okta":
		return "Okta"
	case "onelogin":
		return "OneLogin"
	case "pingone":
		return "PingOne"
	case "centrify":
		return "Centrify"
	case "yandex":
		return "Yandex"
	case "cloudflare":
		return "Cloudflare"
	case "passkeys":
		return locales.Passkeys(cx)
	case "saml":
		return "SAML"
	case "oidc":
		return "OpenID Connect"
	}
	return kind
}

func methodName(cx *core.Scope, m LoginMethod) string { return cmp.Or(m.Name, methodType(cx, m.Type)) }

// methodsText names the login methods an application offers.
func (p *page) methodsText(cx *core.Scope, ids []string) string {
	if len(ids) == 0 {
		return locales.AllMethods(cx)
	}
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = p.nameOf(cx, LoggedInWith, id)
	}
	return strings.Join(names, ", ")
}

// kindText is what a kind of rule is called.
func kindText(cx *core.Scope, kind string) string {
	switch kind {
	case Email:
		return locales.Email(cx)
	case EmailDomain:
		return locales.EmailDomain(cx)
	case Everyone:
		return locales.Everyone(cx)
	case IP:
		return locales.IpRange(cx)
	case Country:
		return locales.Country(cx)
	case InGroup:
		return locales.Group(cx)
	case WithToken:
		return locales.Token(cx)
	case AnyToken:
		return locales.AnyToken(cx)
	case LoggedInWith:
		return locales.Method(cx)
	case "auth_method":
		return locales.AuthMethod(cx)
	case "auth_context":
		return locales.AuthContext(cx)
	case "azureAD":
		return locales.GroupOf(cx, "Microsoft Entra")
	case InWorkspace:
		return locales.GroupOf(cx, "Google Workspace")
	case "okta":
		return locales.GroupOf(cx, "Okta")
	case "saml":
		return locales.GroupOf(cx, "SAML")
	case InGitHub:
		return locales.GithubOrganization(cx)
	case "oidc":
		return locales.OidcClaim(cx)
	case "certificate":
		return locales.Certificate(cx)
	case "common_name":
		return locales.CommonName(cx)
	case WithPosture:
		return locales.DevicePosture(cx)
	case OnEmailList:
		return locales.EmailList(cx)
	case OnIPList:
		return locales.IpList(cx)
	case "external_evaluation":
		return locales.ExternalEvaluation(cx)
	case "service_token_tag":
		return locales.TokenTag(cx)
	case "linked_app_token":
		return locales.LinkedAppToken(cx)
	case "user_risk_score":
		return locales.RiskScore(cx)
	case "cloudflare_account_member":
		return locales.AccountMember(cx)
	}
	return kind
}

// nameOf is the name behind an ID in a rule, the ID itself while nothing says it.
func (p *page) nameOf(cx *core.Scope, kind, id string) string {
	name := ""
	switch kind {
	case InGroup:
		name = named(p.groups, func(g Group) (string, string) { return g.ID, g.Name }, id)
	case WithToken:
		name = named(p.tokens, func(t ServiceToken) (string, string) { return t.ID, t.Name }, id)
	case LoggedInWith:
		name = named(p.methods, func(m LoginMethod) (string, string) { return m.ID, methodName(cx, m) }, id)
	case OnEmailList, OnIPList:
		name = named(p.lists, func(l List) (string, string) { return l.ID, l.Name }, id)
	case WithPosture:
		name = named(p.postures, func(o Posture) (string, string) { return o.ID, o.Name }, id)
	}
	return cmp.Or(name, id)
}

// methodsFor are the IDs of the login methods a kind of rule can be about.
func (p *page) methodsFor(kind string) []string {
	want := methodOf[kind]
	if want == "" {
		return nil
	}
	return ids(p.methods, func(m LoginMethod) string {
		if m.Type != want {
			return ""
		}
		return m.ID
	}, "")
}

func named[T any](r *core.Resource[[]T], of func(T) (id, name string), id string) string {
	list, _ := r.Get()
	for _, item := range list {
		if i, name := of(item); i == id {
			return name
		}
	}
	return ""
}

// valueText is the value of a rule, with the names of what its IDs stand for.
func (p *page) valueText(cx *core.Scope, r Rule) string {
	if r.Known() {
		name := p.nameOf(cx, r.Kind, r.Value)
		// Which method goes without saying while it is the only one.
		if list := p.methodsFor(r.Kind); r.Method != "" && (len(list) != 1 || list[0] != r.Method) {
			name += " (" + p.nameOf(cx, LoggedInWith, r.Method) + ")"
		}
		return name
	}
	var inner fields
	if json.Unmarshal([]byte(r.Value), &inner) != nil {
		return r.Value
	}
	var parts []string
	from := ""
	for _, s := range inner.settings() {
		if s.Name == "identity_provider_id" {
			from = p.nameOf(cx, LoggedInWith, s.Value)
			continue
		}
		parts = append(parts, s.Name+": "+s.Value)
	}
	if from != "" {
		parts = append(parts, from)
	}
	return strings.Join(parts, ", ")
}

// ruleText is a rule in a few words.
func (p *page) ruleText(cx *core.Scope, r Rule) string {
	value := p.valueText(cx, r)
	switch r.Kind {
	case Email, IP:
		return value
	case EmailDomain:
		return "@" + value
	}
	return strings.TrimSpace(kindText(cx, r.Kind) + " " + value)
}

func (p *page) rulesText(cx *core.Scope, list []Rule) string {
	parts := make([]string, len(list))
	for i, r := range list {
		// The kind goes without saying for the second in a row.
		if i > 0 && r.Known() && r.Value != "" && r.Kind == list[i-1].Kind && r.Kind != EmailDomain {
			parts[i] = p.valueText(cx, r)
			continue
		}
		parts[i] = p.ruleText(cx, r)
	}
	return strings.Join(parts, ", ")
}

// summary is rules on one line.
func (p *page) summary(cx *core.Scope, r Rules) string {
	text := p.rulesText(cx, r.Include)
	if len(r.Require) > 0 {
		text += " · " + locales.RequireShort(cx, p.rulesText(cx, r.Require))
	}
	if len(r.Exclude) > 0 {
		text += " · " + locales.ExcludeShort(cx, p.rulesText(cx, r.Exclude))
	}
	return text
}
