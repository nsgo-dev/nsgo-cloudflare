package firewall

import (
	"context"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall/locales"
)

// template is a rule to start from, whose Description says what it is for.
type template struct {
	id   string
	rule Rule
}

// templatesOf are the rules to start from, about the website zone: custom ones, or rate limiting ones when limits. What each user has to fill in stands there as nobody's: the country ZZ, since XX is Cloudflare's own for visitors it cannot place, and an address of the documentation.
func templatesOf(cx *core.Scope, limits bool, zone string) []template {
	var list []template
	if limits {
		limit := func(id, name, expression string, requests int) {
			r := newLimit()
			r.Description, r.Expression, r.Limit.Requests = name, expression, requests
			list = append(list, template{id, r})
		}
		limit("login", locales.LimitLogin(cx), `http.request.uri.path eq "/login"`, 5)
		limit("api", locales.LimitApi(cx), `starts_with(http.request.uri.path, "/api/")`, 100)
		return list
	}
	add := func(id, name, action, expression string) {
		list = append(list, template{id, Rule{Description: name, Action: action, Expression: expression, Enabled: true}})
	}
	add("country", locales.BlockCountry(cx), Block, `ip.src.country in {"ZZ"}`)
	add("login", locales.ChallengeLogin(cx), ManagedChallenge, `http.host eq "`+zone+`" and http.request.uri.path eq "/login"`)
	add("leaked", locales.LeakedPasswords(cx), ManagedChallenge, "cf.waf.credential_check.password_leaked")
	add("admin", locales.AdminAddresses(cx), Block, `http.host eq "`+zone+`" and starts_with(http.request.uri.path, "/admin") and not ip.src in {192.0.2.1}`)
	add("agent", locales.NoAgent(cx), ManagedChallenge, `http.user_agent eq ""`)
	add("hotlink", locales.OtherSites(cx), Block, `http.request.uri.path.extension in {"jpg" "jpeg" "png" "gif" "webp" "avif"} and http.referer ne "" and not http.referer contains "`+zone+`"`)
	add("xmlrpc", locales.BlockXmlrpc(cx), Block, `http.request.uri.path eq "/xmlrpc.php"`)
	add("tor", locales.BlockTor(cx), Block, `ip.src.continent eq "T1"`)
	return list
}

// templates is the menu of the rules to start from.
func (f *rulePage) templates(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	var items []core.Node
	for _, t := range templatesOf(cx, f.limit != nil, f.zone()) {
		items = append(items, ui.MenuItem{Text: t.rule.Description, TestID: "template-" + t.id, OnSelect: func() { f.start(t.rule) }})
	}
	return core.HStack(core.Style{}, ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: locales.Templates(cx), TestID: "templates", MaxHeight: 320,
		Trigger: ui.Button{Text: locales.Templates(cx), Icon: lucide.LayoutTemplate, Variant: ui.ButtonSecondary}, Placement: core.PlaceBottom, Align: core.AlignStart, Children: items})
}

// start puts a form that starts with r in the place of this one, and asks first when that loses what was typed.
func (f *rulePage) start(r Rule) {
	replace := func() { f.nav.Replace(route{phase: f.phase, rule: r}) }
	if !core.Untracked(f.cx, f.changed) {
		replace()
		return
	}
	f.confirm.Ask(locales.DiscardTitle(f.page.cx), "", locales.Discard(f.page.cx), func(context.Context) error { return nil }, replace)
}
