package rules

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules/locales"
)

// dot stands between the things one rule does.
const dot = " · "

func phaseName(cx *core.Scope, p Phase) string {
	switch p {
	case Redirects:
		return locales.Redirects(cx)
	case Rewrites:
		return locales.Rewrites(cx)
	case RequestHeaders:
		return locales.RequestHeaders(cx)
	case ResponseHeaders:
		return locales.ResponseHeaders(cx)
	case CacheRules:
		return locales.Cache(cx)
	case Origins:
		return locales.Origin(cx)
	case Configuration:
		return locales.Configuration(cx)
	case Compression:
		return locales.Compression(cx)
	case CustomErrors:
		return locales.CustomErrors(cx)
	}
	return string(p)
}

// actionText is what a rule that ran does, in Cloudflare's own word for an action this package does not know.
func actionText(cx *core.Scope, action string) string {
	switch action {
	case actionRedirect:
		return locales.ActionRedirect(cx)
	case actionRewrite:
		return locales.ActionRewrite(cx)
	case actionRoute:
		return locales.Origin(cx)
	case actionCache:
		return locales.Cache(cx)
	case actionConfigure:
		return locales.Configuration(cx)
	case actionCompress:
		return locales.Compression(cx)
	case actionAnswer:
		return locales.CustomErrors(cx)
	case "block":
		return locales.ActionBlock(cx)
	case "managed_challenge":
		return locales.PageManaged(cx)
	case "js_challenge":
		return locales.PageNonInteractive(cx)
	case "challenge":
		return locales.PageInteractive(cx)
	case "log":
		return locales.ActionLog(cx)
	case "skip":
		return locales.ActionSkip(cx)
	case "execute":
		return locales.ActionExecute(cx)
	}
	return strings.ReplaceAll(action, "_", " ")
}

// configName is what a setting of configuration rules is called.
func configName(cx *core.Scope, name string) string {
	switch name {
	case "automatic_https_rewrites":
		return locales.AutomaticHttps(cx)
	case "bic":
		return locales.Bic(cx)
	case "email_obfuscation":
		return locales.EmailObfuscation(cx)
	case "fonts":
		return locales.Fonts(cx)
	case "disable_google_tag_gateway":
		return locales.GoogleTag(cx)
	case "hotlink_protection":
		return locales.Hotlink(cx)
	case "content_converter":
		return locales.Markdown(cx)
	case "opportunistic_encryption":
		return locales.Opportunistic(cx)
	case "polish":
		return locales.Polish(cx)
	case "request_body_buffering":
		return locales.RequestBuffering(cx)
	case "response_body_buffering":
		return locales.ResponseBuffering(cx)
	case "rocket_loader":
		return locales.RocketLoader(cx)
	case "security_level":
		return locales.UnderAttack(cx)
	case "ssl":
		return locales.Ssl(cx)
	case "disable_rum":
		return locales.WebAnalytics(cx)
	case "disable_zaraz":
		return locales.Zaraz(cx)
	case "cache_key.ignore_query_strings_order":
		return locales.SortQuery(cx)
	case "cache_key.cache_deception_armor":
		return locales.DeceptionArmor(cx)
	case "cache_key.cache_by_device_type":
		return locales.ByDevice(cx)
	case "cache_key.custom_key.user.device_type":
		return locales.KeyDevice(cx)
	case "cache_key.custom_key.user.geo":
		return locales.KeyCountry(cx)
	case "cache_key.custom_key.user.lang":
		return locales.KeyLanguage(cx)
	case "cache_key.custom_key.host.resolved":
		return locales.KeyResolved(cx)
	case "cache_key.custom_key.header.exclude_origin":
		return locales.KeyOrigin(cx)
	case "serve_stale.disable_stale_while_updating":
		return locales.ServeStale(cx)
	case "respect_strong_etags":
		return locales.StrongEtags(cx)
	case "origin_cache_control":
		return locales.OriginCacheControl(cx)
	case "origin_error_page_passthru":
		return locales.OriginErrors(cx)
	}
	return name
}

// configValue is what a value of a setting is called. The settings Cloudflare names by what they disable or exclude read as what they leave: off.
func configValue(cx *core.Scope, name, value string) string {
	last := name[strings.LastIndex(name, ".")+1:]
	if (strings.HasPrefix(last, "disable_") || strings.HasPrefix(last, "exclude_")) && (value == On || value == Off) {
		if value == On {
			value = Off
		} else {
			value = On
		}
	}
	switch value {
	case On, "under_attack":
		return locales.On(cx)
	case Off, "off":
		return locales.Off(cx)
	case "essentially_off":
		return locales.EssentiallyOff(cx)
	case "lossless":
		return locales.Lossless(cx)
	case "lossy":
		return locales.Lossy(cx)
	case "webp":
		return "WebP"
	case "standard":
		return locales.Standard(cx)
	case "none":
		return locales.Unbuffered(cx)
	case "full":
		return locales.Full(cx)
	case "flexible":
		return locales.Flexible(cx)
	case "strict":
		return locales.FullStrict(cx)
	case "origin_pull":
		return locales.OriginPull(cx)
	}
	return value
}

func algorithmsText(cx *core.Scope, list []string) string {
	names := make([]string, len(list))
	for i, a := range list {
		switch a {
		case "zstd":
			names[i] = "Zstandard"
		case "brotli":
			names[i] = "Brotli"
		case "gzip":
			names[i] = "Gzip"
		case "auto":
			names[i] = locales.Automatic(cx)
		case "default":
			names[i] = locales.ByDefault(cx)
		case "none":
			names[i] = locales.Uncompressed(cx)
		default:
			names[i] = a
		}
	}
	return strings.Join(names, ", ")
}

// ttlText is a time to live in a rule's summary, empty when the rule sets none.
func ttlText(cx *core.Scope, t TTL) string {
	switch t.Mode {
	case OverrideOrigin:
		return kit.Length(cx, t.Time)
	case RespectOrigin:
		return locales.FromOrigin(cx)
	case BypassByDefault, "bypass":
		return locales.Bypassed(cx)
	}
	return t.Mode
}

// summary is what a rule does, on one line.
func summary(cx *core.Scope, r Rule) string {
	var parts []string
	add := func(s string) {
		if s != "" {
			parts = append(parts, s)
		}
	}
	switch r.Action {
	case actionRedirect:
		if r.Redirect.Target.Text != "" {
			add(strconv.Itoa(r.Redirect.Status) + " " + oneLine(r.Redirect.Target.Text))
		}
	case actionRewrite:
		if r.Path != nil {
			add(locales.PathTo(cx, oneLine(r.Path.Text)))
		}
		if r.Query != nil && r.Query.Text == "" {
			add(locales.QueryDropped(cx))
		} else if r.Query != nil {
			add(locales.QueryTo(cx, oneLine(r.Query.Text)))
		}
		for _, h := range r.Headers {
			switch h.Operation {
			case RemoveHeader:
				add(locales.RemovesHeader(cx, h.Name))
			case AddHeader:
				add(locales.AddsHeader(cx, h.Name))
			default:
				add(locales.SetsHeader(cx, h.Name))
			}
		}
	case actionCache:
		switch r.Cache.Eligibility {
		case Eligible:
			add(locales.Eligible(cx))
		case Bypass:
			add(locales.BypassCache(cx))
		}
		if t := ttlText(cx, r.Cache.Edge); t != "" {
			add(locales.EdgeFor(cx, t))
		}
		if t := ttlText(cx, r.Cache.Browser); t != "" {
			add(locales.BrowserFor(cx, t))
		}
		if len(r.Cache.Codes) > 0 {
			add(locales.CodeTtl(cx))
		}
		switch key := r.Cache.Key; {
		case key.same(CacheKey{Query: QueryNone}):
			add(locales.KeyNoQuery(cx))
		case !key.same(CacheKey{}):
			add(locales.CustomKey(cx))
		}
		for _, c := range CacheOptions {
			if v, ok := r.Cache.Options[c.Name]; ok {
				add(locales.Named(cx, configName(cx, c.Name), configValue(cx, c.Name, v)))
			}
		}
	case actionRoute:
		for _, p := range []struct{ name, value string }{{locales.HostHeader(cx), r.Origin.HostHeader}, {"SNI", r.Origin.SNI}, {locales.DnsRecord(cx), r.Origin.Host}} {
			if p.value != "" {
				add(locales.Named(cx, p.name, p.value))
			}
		}
		if r.Origin.Port != 0 {
			add(locales.Named(cx, locales.Port(cx), strconv.Itoa(r.Origin.Port)))
		}
	case actionConfigure:
		for _, c := range Configurables {
			if v, ok := r.Config[c.Name]; ok {
				add(locales.Named(cx, configName(cx, c.Name), configValue(cx, c.Name, v)))
			}
		}
	case actionCompress:
		add(algorithmsText(cx, r.Compression))
	case actionAnswer:
		if r.Answer.Status != 0 {
			add(strconv.Itoa(r.Answer.Status))
		}
		switch {
		case r.Answer.Asset != "":
			add(locales.Named(cx, locales.ErrorAsset(cx), r.Answer.Asset))
		case r.Answer.Content != "":
			add(answerType(cx, r.Answer.ContentType))
		}
	default:
		add(r.Action)
	}
	if len(parts) == 0 {
		// A rule can do only what this package has no words for.
		for _, s := range r.Settings() {
			add(s.Name)
		}
	}
	return strings.Join(parts, dot)
}

// answerType is what a content type is called.
func answerType(cx *core.Scope, contentType string) string {
	switch contentType {
	case "text/html":
		return "HTML"
	case "application/json":
		return "JSON"
	case "text/xml":
		return "XML"
	case "text/plain":
		return locales.PlainText(cx)
	}
	return contentType
}

// oneLine is an expression as a table shows it.
func oneLine(expression string) string { return strings.Join(strings.Fields(expression), " ") }

// times are how long the cache form offers to keep something.
var times = []time.Duration{30 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 12 * time.Hour,
	24 * time.Hour, 2 * 24 * time.Hour, 7 * 24 * time.Hour, 14 * 24 * time.Hour, 30 * 24 * time.Hour, 365 * 24 * time.Hour}

// timesWith are times with t among them.
func timesWith(t time.Duration) []time.Duration {
	if t <= 0 || slices.Contains(times, t) {
		return times
	}
	list := append(slices.Clone(times), t)
	slices.Sort(list)
	return list
}

// transformName is what Cloudflare's dashboard calls a managed transform; one newer than this package goes by its ID.
func transformName(cx *core.Scope, id string) string {
	switch id {
	case "add_bot_protection_headers":
		return locales.BotHeaders(cx)
	case "add_client_certificate_headers":
		return locales.TlsHeaders(cx)
	case "add_visitor_location_headers":
		return locales.LocationHeaders(cx)
	case "add_true_client_ip_headers":
		return locales.TrueClientIp(cx)
	case "remove_visitor_ip_headers":
		return locales.NoVisitorIp(cx)
	case "add_waf_credential_check_status_header":
		return locales.LeakedHeader(cx)
	case "add_waf_content_scan_status_header":
		return locales.UploadHeader(cx)
	case "remove_x-powered-by_header":
		return locales.NoPoweredBy(cx)
	case "add_security_headers":
		return locales.SecurityHeaders(cx)
	}
	return id
}
