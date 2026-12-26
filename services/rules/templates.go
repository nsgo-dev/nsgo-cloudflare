package rules

import (
	"context"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/services/rules/locales"
)

// template is a rule to start from, whose Description says what it is for.
type template struct {
	id   string
	rule Rule
}

// staticFiles are the extensions of what a website serves the same to everyone.
const staticFiles = `http.request.uri.path.extension in {"css" "js" "png" "jpg" "jpeg" "gif" "webp" "avif" "svg" "ico" "woff2"}`

// templatesOf are the rules to start from in phase, about the website zone.
func templatesOf(cx *core.Scope, phase Phase, zone string) []template {
	var list []template
	add := func(id, name, expression string, set func(r *Rule)) {
		r := newRule(phase)
		r.Description, r.Expression = name, expression
		set(&r)
		list = append(list, template{id, r})
	}
	redirect := func(target Value) func(r *Rule) {
		return func(r *Rule) { r.Redirect = Redirect{Target: target, Status: 301, KeepQuery: true} }
	}
	// at is the same address on another host or scheme.
	at := func(base string) Value {
		return Value{Text: `concat(` + base + `, http.request.uri.path)`, Dynamic: true}
	}
	host := `http.host eq "` + zone + `"`
	switch phase {
	case Redirects:
		add("no-www", locales.Redirected(cx, "www."+zone, zone), `http.host eq "www.`+zone+`"`, redirect(at(`"https://`+zone+`"`)))
		add("www", locales.Redirected(cx, zone, "www."+zone), host, redirect(at(`"https://www.`+zone+`"`)))
		add("https", locales.Redirected(cx, "HTTP", "HTTPS"), "not ssl", redirect(at(`"https://", http.host`)))
		add("moved", locales.MovedPage(cx), host+` and http.request.uri.path eq "/old"`, redirect(Value{Text: "https://" + zone + "/new"}))
	case Rewrites:
		add("section", locales.MovedSection(cx), host+` and starts_with(http.request.uri.path, "/blog/")`, func(r *Rule) {
			r.Path = &Value{Text: `wildcard_replace(http.request.uri.path, "/blog/*", "/articles/${1}")`, Dynamic: true}
		})
		add("no-query", locales.StaticNoQuery(cx), staticFiles, func(r *Rule) { r.Path, r.Query = nil, &Value{} })
	case RequestHeaders:
		add("country", locales.CountryHeader(cx), "true", func(r *Rule) {
			r.Headers = []Header{{Name: "X-Visitor-Country", Operation: SetHeader, Value: Value{Text: "ip.src.country", Dynamic: true}}}
		})
	case ResponseHeaders:
		static := func(name, value string) Header {
			return Header{Name: name, Operation: SetHeader, Value: Value{Text: value}}
		}
		add("cors", locales.CorsHeaders(cx), host+` and starts_with(http.request.uri.path, "/api/")`, func(r *Rule) {
			r.Headers = []Header{static("Access-Control-Allow-Headers", "Content-Type"), static("Access-Control-Allow-Methods", "GET, HEAD, POST, OPTIONS"), static("Access-Control-Allow-Origin", "*")}
		})
		add("security", locales.SecureHeaders(cx), "true", func(r *Rule) {
			r.Headers = []Header{static("Permissions-Policy", "camera=(), geolocation=(), microphone=()"), static("Referrer-Policy", "strict-origin-when-cross-origin"), static("X-Content-Type-Options", "nosniff"), static("X-Frame-Options", "SAMEORIGIN")}
		})
		add("software", locales.HideSoftware(cx), "true", func(r *Rule) {
			r.Headers = []Header{{Name: "Server", Operation: RemoveHeader}, {Name: "X-Powered-By", Operation: RemoveHeader}}
		})
	case CacheRules:
		add("static", locales.StaticMonth(cx), staticFiles, func(r *Rule) {
			r.Cache.Edge, r.Cache.Browser = TTL{Mode: OverrideOrigin, Time: 30 * 24 * time.Hour}, TTL{Mode: OverrideOrigin, Time: 24 * time.Hour}
		})
		add("query", locales.SameQuery(cx), host+` and starts_with(http.request.uri.path, "/images/")`, func(r *Rule) { r.Cache.Key.Query = QueryNone })
		add("admin", locales.NoAdminCache(cx), `starts_with(http.request.uri.path, "/admin")`, func(r *Rule) { r.Cache.Eligibility = Bypass })
		add("signed-in", locales.NoSessionCache(cx), `http.cookie contains "session="`, func(r *Rule) { r.Cache.Eligibility = Bypass })
	case Origins:
		add("port", locales.OtherPort(cx), `http.host eq "app.`+zone+`"`, func(r *Rule) { r.Origin.Port = 8443 })
	case Configuration:
		add("attack", locales.AttackLogin(cx), `http.request.uri.path eq "/login"`, func(r *Rule) { r.Config = map[string]string{"security_level": "under_attack"} })
		add("rocket", locales.PlainAdmin(cx), `starts_with(http.request.uri.path, "/admin")`, func(r *Rule) { r.Config = map[string]string{"rocket_loader": Off, "email_obfuscation": Off} })
	case CustomErrors:
		html := func(title string) func(r *Rule) {
			return func(r *Rule) {
				r.Answer.Content = "<!doctype html>\n<html>\n<head>\n\t<meta charset=\"utf-8\">\n\t<meta name=\"viewport\" content=\"width=device-width\">\n\t<title>" + title + "</title>\n</head>\n<body>\n\t<h1>" + title + "</h1>\n\t<p>::RAY_ID::</p>\n</body>\n</html>\n"
			}
		}
		add("server", locales.ServerErrorPage(cx), "http.response.code in {500 502 503 504}", html(locales.WentWrong(cx)))
		add("missing", locales.MissingPage(cx), "http.response.code eq 404", html(locales.NotFound(cx)))
		add("api", locales.ApiErrors(cx), host+` and starts_with(http.request.uri.path, "/api/") and http.response.code ge 500`, func(r *Rule) {
			r.Answer = Answer{ContentType: "application/json", Content: "{\"error\": \"server_error\", \"ray\": \"::RAY_ID::\"}\n"}
		})
	}
	return list
}

// templates is the menu of the rules to start from, nothing for a phase without any.
func (f *rulePage) templates(cx *core.Scope) core.Node {
	list := templatesOf(cx, f.phase, f.zone())
	if len(list) == 0 {
		return core.Group{}
	}
	open := core.NewSignal(cx, false)
	items := make([]core.Node, len(list))
	for i, t := range list {
		items[i] = ui.MenuItem{Text: t.rule.Description, TestID: "template-" + t.id, OnSelect: func() { f.start(t.rule) }}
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
	f.discard.Ask(locales.DiscardTitle(f.page.cx), "", locales.Discard(f.page.cx), func(context.Context) error { return nil }, replace)
}
