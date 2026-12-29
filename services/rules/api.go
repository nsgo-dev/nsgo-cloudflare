// Package rules shows and changes what a zone does to requests beside protecting itself: redirects, URL rewrites, header changes, and cache, origin, configuration and compression rules, custom errors and snippets, with Cloudflare's managed transforms, URL normalization and the older page rules. Client is for a program's own use, View for an app's screen. Package firewall has the WAF's rules.
package rules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/custom_pages"
	"github.com/cloudflare/cloudflare-go/v7/managed_transforms"
	"github.com/cloudflare/cloudflare-go/v7/page_rules"
	"github.com/cloudflare/cloudflare-go/v7/snippets"
	"github.com/cloudflare/cloudflare-go/v7/url_normalization"
	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Phase is a kind of rules: the point of a request where they run, as Cloudflare names it.
type Phase string

// The phases, in the order a request meets them.
const (
	Redirects       Phase = "http_request_dynamic_redirect"
	Rewrites        Phase = "http_request_transform"
	Configuration   Phase = "http_config_settings"
	Origins         Phase = "http_request_origin"
	RequestHeaders  Phase = "http_request_late_transform"
	CacheRules      Phase = "http_request_cache_settings"
	CustomErrors    Phase = "http_custom_errors"
	ResponseHeaders Phase = "http_response_headers_transform"
	Compression     Phase = "http_response_compression"
)

// Phases are all the phases of this package.
var Phases = []Phase{Redirects, Rewrites, Configuration, Origins, RequestHeaders, CacheRules, CustomErrors, ResponseHeaders, Compression}

// The actions of the phases' rules, as Cloudflare names them.
const (
	actionRedirect  = "redirect"
	actionRewrite   = "rewrite"
	actionRoute     = "route"
	actionCache     = "set_cache_settings"
	actionConfigure = "set_config"
	actionCompress  = "compress_response"
	actionAnswer    = "serve_error"
)

// Action is what the rules of p do, as Cloudflare names it.
func (p Phase) Action() string {
	switch p {
	case Redirects:
		return actionRedirect
	case Rewrites, RequestHeaders, ResponseHeaders:
		return actionRewrite
	case Configuration:
		return actionConfigure
	case Origins:
		return actionRoute
	case CacheRules:
		return actionCache
	case Compression:
		return actionCompress
	case CustomErrors:
		return actionAnswer
	}
	return ""
}

// Value is a text a rule writes: as it is, or worked out for each request by an expression in Cloudflare's rules language when Dynamic.
type Value struct {
	Text    string
	Dynamic bool
}

// Redirect is where a rule sends a visitor.
type Redirect struct {
	// Target is a whole URL.
	Target Value
	// Status is 301, 302, 303, 307 or 308.
	Status int
	// KeepQuery puts the request's query string on Target.
	KeepQuery bool
}

// The operations of a Header.
const (
	SetHeader    = "set"
	AddHeader    = "add"
	RemoveHeader = "remove"
)

// Header is a change of an HTTP header. Value means nothing to RemoveHeader.
type Header struct {
	Name, Operation string
	Value           Value
}

// Eligibility is whether what a rule matches can be cached. The empty one leaves it as it is without the rule.
type Eligibility string

// The ways a cache rule decides.
const (
	Eligible Eligibility = "eligible"
	Bypass   Eligibility = "bypass"
)

// The modes of a TTL. Cloudflare can have others, which Client keeps as they are.
const (
	// RespectOrigin follows the origin's Cache-Control header, and Cloudflare's own times without one.
	RespectOrigin = "respect_origin"
	// OverrideOrigin caches for Time whatever the origin says.
	OverrideOrigin = "override_origin"
	// BypassByDefault follows the origin's Cache-Control header, and caches nothing without one.
	BypassByDefault = "bypass_by_default"
)

// TTL is how long something stays cached. An empty Mode sets nothing.
type TTL struct {
	Mode string
	Time time.Duration
}

// NoStore is the Time of a CodeTTL that keeps nothing. Zero keeps the response, and asks the origin each time whether it still holds.
const NoStore = -time.Second

// CodeTTL is how long Cloudflare's network keeps the origin's responses of the status codes From to To. A zero From or To leaves that end open.
type CodeTTL struct {
	From, To int
	Time     time.Duration
}

// QueryKey is which of a URL's query parameters tell one cached response from another. The empty one leaves it as it is without the rule.
type QueryKey string

// The ways query parameters count.
const (
	QueryAll    QueryKey = "all"
	QueryNone   QueryKey = "none"
	QueryOnly   QueryKey = "only"
	QueryExcept QueryKey = "except"
)

// CacheKey is what of a request tells one cached response from another, beside the URL.
type CacheKey struct {
	Query QueryKey
	// Params are the parameters QueryOnly and QueryExcept name.
	Params []string
	// Headers and Cookies count with their values, those Present only by being there.
	Headers, HeadersPresent []string
	Cookies, CookiesPresent []string
}

func (k CacheKey) same(o CacheKey) bool {
	return k.Query == o.Query && sameSet(k.Params, o.Params) && sameSet(k.Headers, o.Headers) && sameSet(k.HeadersPresent, o.HeadersPresent) && sameSet(k.Cookies, o.Cookies) && sameSet(k.CookiesPresent, o.CookiesPresent)
}

// sameSet compares lists whose order means nothing.
func sameSet(a, b []string) bool {
	return slices.Equal(slices.Compact(slices.Sorted(slices.Values(a))), slices.Compact(slices.Sorted(slices.Values(b))))
}

// Cache is what a cache rule sets. A rule made to Bypass keeps nothing but Browser, as Cloudflare takes nothing else with it.
type Cache struct {
	Eligibility   Eligibility
	Edge, Browser TTL
	// Codes stand beside Edge for some status codes. Cloudflare takes them with a mode of Edge only, which is RespectOrigin when it is empty.
	Codes []CodeTTL
	Key   CacheKey
	// Options are values of CacheOptions by their names.
	Options map[string]string
}

func (c Cache) same(o Cache) bool {
	return c.Eligibility == o.Eligibility && c.Edge == o.Edge && c.Browser == o.Browser && slices.Equal(c.Codes, o.Codes) && c.Key.same(o.Key) && maps.Equal(c.Options, o.Options)
}

// Origin is where a rule sends requests instead of the zone's own server. What is empty stays as it is.
type Origin struct {
	// HostHeader is the Host header the server gets, and its SNI too unless SNI says another.
	HostHeader, SNI string
	// Host is the name whose DNS records say where the server is.
	Host string
	Port int
}

// Answer is what a visitor gets in the place of an error, a response of the status 400 or above.
type Answer struct {
	// ContentType is "text/html", "text/plain", "application/json" or "text/xml".
	ContentType string
	// Content is the body, where Cloudflare fills in "::RAY_ID::", "::CLIENT_IP::" and "::GEO::". It is empty with Asset, the name of a page the zone keeps with Cloudflare for its rules.
	Content, Asset string
	// Status is 400 to 999, or zero for that of the error.
	Status int
}

// The values of a setting that is on or off.
const (
	On  = "true"
	Off = "false"
)

// Configurable is a setting that configuration or cache rules change, by Cloudflare's name, with the values it takes.
type Configurable struct {
	Name   string
	Values []string
}

// Configurables are the settings Rule.Config holds. A rule can have others, which Rule.Settings returns.
var Configurables = []Configurable{
	{"automatic_https_rewrites", []string{On, Off}},
	{"bic", []string{On, Off}},
	{"email_obfuscation", []string{On, Off}},
	{"fonts", []string{On, Off}},
	{"disable_google_tag_gateway", []string{On}},
	{"hotlink_protection", []string{On, Off}},
	{"content_converter", []string{On, Off}},
	{"opportunistic_encryption", []string{On, Off}},
	{"polish", []string{"off", "lossless", "lossy", "webp"}},
	{"request_body_buffering", []string{"standard", "full", "none"}},
	{"response_body_buffering", []string{"standard", "none"}},
	{"rocket_loader", []string{On, Off}},
	{"security_level", []string{"off", "essentially_off", "under_attack"}},
	{"ssl", []string{"off", "flexible", "full", "strict", "origin_pull"}},
	{"disable_rum", []string{On}},
	{"disable_zaraz", []string{On}},
}

// CacheOptions are the settings Cache.Options holds, by their paths in the parameters of a cache rule. A rule can have others, which Rule.Settings returns.
var CacheOptions = []Configurable{
	{"cache_key.ignore_query_strings_order", []string{On, Off}},
	{"cache_key.cache_deception_armor", []string{On, Off}},
	{"cache_key.cache_by_device_type", []string{On, Off}},
	{"cache_key.custom_key.user.device_type", []string{On, Off}},
	{"cache_key.custom_key.user.geo", []string{On, Off}},
	{"cache_key.custom_key.user.lang", []string{On, Off}},
	{"cache_key.custom_key.host.resolved", []string{On, Off}},
	{"cache_key.custom_key.header.exclude_origin", []string{On, Off}},
	{"serve_stale.disable_stale_while_updating", []string{On, Off}},
	{"respect_strong_etags", []string{On, Off}},
	{"origin_cache_control", []string{On, Off}},
	{"origin_error_page_passthru", []string{On, Off}},
}

// Rule is a rule of a phase. Which of Redirect to Answer mean something depends on the phase's action.
type Rule struct {
	ID          string
	Description string
	// Expression is what the rule matches, in Cloudflare's rules language.
	Expression string
	// Action is the phase's when a new rule has none.
	Action  string
	Enabled bool
	// Redirect belongs to Redirects.
	Redirect Redirect
	// Path and Query belong to Rewrites; nil leaves that part of the URL as it is, and an empty Query drops the query string.
	Path, Query *Value
	// Headers belong to RequestHeaders and ResponseHeaders, by name.
	Headers []Header
	Cache   Cache
	Origin  Origin
	// Config belongs to Configuration: values of Configurables by their names.
	Config map[string]string
	// Compression are algorithms, the preferred one first: "zstd", "brotli", "gzip", and one of "auto", "default" and "none" at the end.
	Compression []string
	// Answer belongs to CustomErrors.
	Answer   Answer
	Modified time.Time
	// fields are the rule as Cloudflare keeps it, with what Rule does not show.
	fields map[string]json.RawMessage
	raw    json.RawMessage
}

func (r Rule) rawFields() map[string]json.RawMessage {
	if r.fields != nil {
		return r.fields
	}
	if len(r.raw) == 0 {
		return nil
	}
	return object(r.raw)
}

// Same reports whether r and o match and do the same, as far as Rule shows it.
func (r Rule) Same(o Rule) bool {
	return r.Description == o.Description && r.Expression == o.Expression && r.Enabled == o.Enabled && r.sameAction(o)
}

func (r Rule) sameAction(o Rule) bool {
	return r.Action == o.Action && r.Redirect == o.Redirect && sameValue(r.Path, o.Path) && sameValue(r.Query, o.Query) && slices.Equal(r.Headers, o.Headers) && r.Cache.same(o.Cache) && r.Origin == o.Origin &&
		maps.Equal(r.Config, o.Config) && slices.Equal(r.Compression, o.Compression) && r.Answer == o.Answer
}

func sameValue(a, b *Value) bool { return a == b || a != nil && b != nil && *a == *b }

// Setting is a part of a Rule that Rule has no field for, by its path in Cloudflare's API, with its value in JSON.
type Setting struct {
	Name, Value string
}

// shown are the parts of a rule that Rule shows, or that say nothing about what it does.
var shown = []string{"id", "version", "last_updated", "ref", "description", "expression", "action", "action_parameters", "enabled", "categories"}

// known are the parameters of each action that Rule has fields for.
func (r Rule) known() []string {
	switch r.Action {
	case actionRedirect:
		return []string{"from_value.target_url", "from_value.status_code", "from_value.preserve_query_string"}
	case actionRewrite:
		return []string{"uri.path", "uri.query", "headers"}
	case actionCache:
		known := append([]string{"cache", "edge_ttl.mode", "edge_ttl.default", "browser_ttl.mode", "browser_ttl.default"}, slices.Collect(maps.Keys(r.Cache.Options))...)
		if len(r.Cache.Codes) > 0 {
			known = append(known, codesPath)
		}
		if r.Cache.Key.Query != "" {
			known = append(known, queryPath)
		}
		for _, l := range r.Cache.Key.lists() {
			if len(*l.names) > 0 {
				known = append(known, l.path)
			}
		}
		return known
	case actionRoute:
		return []string{"host_header", "sni.value", "origin.host", "origin.port"}
	case actionConfigure:
		return slices.Collect(maps.Keys(r.Config))
	case actionCompress:
		return []string{"algorithms"}
	case actionAnswer:
		return []string{"content_type", "content", "asset_name", "status_code"}
	}
	return nil
}

// Settings returns what else the rule sets, such as the size of file a cache rule keeps in Cache Reserve, by name. Changing the rule keeps it.
func (r Rule) Settings() []Setting {
	var list []Setting
	known := r.known()
	var add func(path string, raw json.RawMessage)
	add = func(path string, raw json.RawMessage) {
		if slices.Contains(known, path) {
			return
		}
		if slices.ContainsFunc(known, func(k string) bool { return strings.HasPrefix(k, path+".") }) {
			parts := object(raw)
			for _, name := range slices.Sorted(maps.Keys(parts)) {
				add(path+"."+name, parts[name])
			}
			return
		}
		list = append(list, Setting{Name: path, Value: string(raw)})
	}
	fields := r.rawFields()
	params := object(fields["action_parameters"])
	for _, name := range slices.Sorted(maps.Keys(params)) {
		add(name, params[name])
	}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if !slices.Contains(shown, name) {
			list = append(list, Setting{Name: name, Value: string(fields[name])})
		}
	}
	return list
}

// Ruleset is the rules of a phase, which run in its order.
type Ruleset struct {
	// ID is empty for a zone that never had rules in the phase.
	ID    string
	Rules []Rule
}

func object(raw json.RawMessage) map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	_ = segjson.Unmarshal(raw, &m)
	if m == nil {
		return map[string]json.RawMessage{}
	}
	return m
}

func encode(v any) json.RawMessage {
	raw, _ := segjson.Marshal(v)
	return raw
}

// rawValue decodes what Cloudflare writes as {"value": …} or {"expression": …}.
type rawValue struct {
	Value      string  `json:"value"`
	Expression *string `json:"expression"`
}

func (v rawValue) value() Value {
	if v.Expression != nil {
		return Value{Text: *v.Expression, Dynamic: true}
	}
	return Value{Text: v.Value}
}

func (v Value) body() map[string]string {
	if v.Dynamic {
		return map[string]string{"expression": v.Text}
	}
	return map[string]string{"value": v.Text}
}

// lookup returns what stands at a dotted path under params, nil when nothing does.
func lookup(params map[string]json.RawMessage, path string) json.RawMessage {
	name, rest, more := strings.Cut(path, ".")
	if !more {
		return params[name]
	}
	return lookup(object(params[name]), rest)
}

// store puts raw at a dotted path under params, or takes away what is there when raw is nil, and with it the objects around that then hold nothing.
func store(params map[string]json.RawMessage, path string, raw json.RawMessage) {
	name, rest, more := strings.Cut(path, ".")
	switch {
	case more:
		child := object(params[name])
		store(child, rest, raw)
		put(params, name, child)
	case raw == nil:
		delete(params, name)
	default:
		params[name] = raw
	}
}

var configurableSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(Configurables))
	for _, c := range Configurables {
		m[c.Name] = struct{}{}
	}
	return m
}()

func configValuesOf(raw json.RawMessage) map[string]string {
	values := map[string]string{}
	if res := gjson.ParseBytes(raw); res.IsObject() {
		res.ForEach(func(k, v gjson.Result) bool {
			if _, ok := configurableSet[k.Str]; !ok {
				return true
			}
			switch v.Type {
			case gjson.True:
				values[k.Str] = On
			case gjson.False:
				values[k.Str] = Off
			case gjson.String:
				values[k.Str] = v.Str
			}
			return true
		})
	}
	return values
}

// storeValues writes to params what differs between two results of valuesOf.
func storeValues(params map[string]json.RawMessage, before, now map[string]string) {
	for name := range before {
		if _, ok := now[name]; !ok {
			store(params, name, nil)
		}
	}
	for name, value := range now {
		if was, ok := before[name]; ok && was == value {
			continue
		}
		if value == On || value == Off {
			store(params, name, encode(value == On))
			continue
		}
		store(params, name, encode(value))
	}
}

// Where a cache rule has its times for status codes and the query string of its cache key.
const (
	codesPath = "edge_ttl.status_code_ttl"
	queryPath = "cache_key.custom_key.query_string"
)

// codeTTL is a CodeTTL as Cloudflare writes it.
type codeTTL struct {
	Code  int        `json:"status_code,omitempty"`
	Range *codeRange `json:"status_code_range,omitempty"`
	Value int64      `json:"value"`
}

type codeRange struct {
	From int `json:"from,omitempty"`
	To   int `json:"to,omitempty"`
}

// strictly reads raw into to, and reports false when it holds something else too, which writing it back would lose.
func strictly(raw json.RawMessage, to any) bool {
	rem, err := segjson.Parse(raw, to, segjson.DisallowUnknownFields)
	return err == nil && len(bytes.TrimSpace(rem)) == 0
}

// codesOf reads the times for status codes, none of them when it does not know the shape of one.
func codesOf(raw json.RawMessage) []CodeTTL {
	var list []codeTTL
	if !strictly(raw, &list) {
		return nil
	}
	codes := make([]CodeTTL, 0, len(list))
	for _, c := range list {
		t := CodeTTL{From: c.Code, To: c.Code, Time: time.Duration(c.Value) * time.Second}
		if c.Range != nil {
			t.From, t.To = c.Range.From, c.Range.To
		}
		if t.From == 0 && t.To == 0 {
			return nil
		}
		codes = append(codes, t)
	}
	return codes
}

func codesBody(codes []CodeTTL) json.RawMessage {
	if len(codes) == 0 {
		return nil
	}
	list := make([]codeTTL, len(codes))
	for i, c := range codes {
		list[i] = codeTTL{Value: int64(c.Time / time.Second)}
		if c.From == c.To {
			list[i].Code = c.From
		} else {
			list[i].Range = &codeRange{From: c.From, To: c.To}
		}
	}
	return encode(list)
}

// queryOf reads which query parameters count. Cloudflare's documentation writes them as a list, with "*" for all of them, and its API reference as {"list": …} or {"all": true}.
func queryOf(raw json.RawMessage) (QueryKey, []string) {
	fields := object(raw)
	if len(fields) != 1 {
		return "", nil
	}
	for name, raw := range fields {
		some, all := QueryOnly, QueryAll
		if name == "exclude" {
			some, all = QueryExcept, QueryNone
		} else if name != "include" {
			return "", nil
		}
		var in struct {
			All  bool     `json:"all"`
			List []string `json:"list"`
		}
		var word string
		if segjson.Unmarshal(raw, &word) == nil && word != "" {
			in.List = []string{word}
		} else if segjson.Unmarshal(raw, &in.List) != nil && !strictly(raw, &in) {
			return "", nil
		}
		switch {
		case in.All || slices.Equal(in.List, []string{"*"}):
			return all, nil
		case len(in.List) > 0:
			return some, in.List
		}
	}
	return "", nil
}

func (k CacheKey) queryBody() json.RawMessage {
	switch k.Query {
	case QueryAll:
		return encode(map[string]any{"include": map[string]bool{"all": true}})
	case QueryNone:
		return encode(map[string]any{"exclude": map[string]bool{"all": true}})
	case QueryOnly:
		return encode(map[string]any{"include": map[string][]string{"list": k.Params}})
	case QueryExcept:
		return encode(map[string]any{"exclude": map[string][]string{"list": k.Params}})
	}
	return nil
}

// keyList is a list of names in the cache key, with its place in the parameters.
type keyList struct {
	path  string
	names *[]string
}

func (k *CacheKey) lists() []keyList {
	return []keyList{{"cache_key.custom_key.header.include", &k.Headers}, {"cache_key.custom_key.header.check_presence", &k.HeadersPresent}, {"cache_key.custom_key.cookie.include", &k.Cookies}, {"cache_key.custom_key.cookie.check_presence", &k.CookiesPresent}}
}

func ttlOf(raw json.RawMessage) TTL {
	var t rawTTL
	_ = segjson.Unmarshal(raw, &t)
	return t.ttl()
}

type rawTTL struct {
	Mode    string `json:"mode"`
	Default int    `json:"default"`
}

func (t rawTTL) ttl() TTL {
	if t.Mode != OverrideOrigin {
		return TTL{Mode: t.Mode}
	}
	return TTL{Mode: t.Mode, Time: time.Duration(t.Default) * time.Second}
}

type wireRule struct {
	ID          string          `json:"id"`
	Description string          `json:"description"`
	Expression  string          `json:"expression"`
	Action      string          `json:"action"`
	Enabled     *bool           `json:"enabled"`
	Modified    time.Time       `json:"last_updated"`
	Params      json.RawMessage `json:"action_parameters"`
}

func ruleOfRaw(raw json.RawMessage) Rule {
	var w wireRule
	_, _ = segjson.Parse(raw, &w, segjson.DontCopyRawMessage)
	r := Rule{
		ID:          w.ID,
		Description: w.Description,
		Expression:  w.Expression,
		Action:      w.Action,
		Enabled:     w.Enabled == nil || *w.Enabled,
		Modified:    w.Modified,
		raw:         raw,
	}
	decodeRuleAction(&r, w.Params)
	return r
}

func decodeRuleAction(r *Rule, rawParams json.RawMessage) {
	if len(rawParams) == 0 {
		if r.Action == actionRedirect {
			r.Redirect.Status = http.StatusMovedPermanently
		} else if r.Action == actionConfigure {
			r.Config = map[string]string{}
		} else if r.Action == actionCache {
			r.Cache.Options = map[string]string{}
		}
		return
	}
	switch r.Action {
	case actionRedirect:
		// The status a rule has that names none.
		r.Redirect.Status = http.StatusMovedPermanently
		var params struct {
			FromValue struct {
				Status    *int      `json:"status_code"`
				KeepQuery bool      `json:"preserve_query_string"`
				Target    *rawValue `json:"target_url"`
			} `json:"from_value"`
		}
		_ = segjson.Unmarshal(rawParams, &params)
		if params.FromValue.Status != nil {
			r.Redirect.Status = *params.FromValue.Status
		}
		r.Redirect.KeepQuery = params.FromValue.KeepQuery
		if params.FromValue.Target != nil {
			r.Redirect.Target = params.FromValue.Target.value()
		}
	case actionRewrite:
		var params struct {
			URI struct {
				Path  *rawValue `json:"path"`
				Query *rawValue `json:"query"`
			} `json:"uri"`
			Headers json.RawMessage `json:"headers"`
		}
		_, _ = segjson.Parse(rawParams, &params, segjson.DontCopyRawMessage)
		if params.URI.Path != nil && params.URI.Query != nil {
			pair := [2]Value{params.URI.Path.value(), params.URI.Query.value()}
			r.Path, r.Query = &pair[0], &pair[1]
		} else {
			if params.URI.Path != nil {
				v := params.URI.Path.value()
				r.Path = &v
			}
			if params.URI.Query != nil {
				v := params.URI.Query.value()
				r.Query = &v
			}
		}
		if len(params.Headers) > 0 {
			if hr := gjson.ParseBytes(params.Headers); hr.IsObject() {
				var hdrs []Header
				hr.ForEach(func(name, hv gjson.Result) bool {
					h := Header{Name: name.Str}
					if hv.IsObject() {
						var expr string
						var hasExpr bool
						hv.ForEach(func(k, v gjson.Result) bool {
							switch k.Str {
							case "operation":
								if v.Type == gjson.String {
									h.Operation = v.Str
								}
							case "value":
								if v.Type == gjson.String {
									h.Value.Text = v.Str
								}
							case "expression":
								if v.Type == gjson.String {
									expr, hasExpr = v.Str, true
								}
							}
							return true
						})
						if hasExpr {
							h.Value = Value{Text: expr, Dynamic: true}
						}
					}
					hdrs = append(hdrs, h)
					return true
				})
				if len(hdrs) > 1 {
					slices.SortFunc(hdrs, func(a, b Header) int { return strings.Compare(a.Name, b.Name) })
				}
				r.Headers = hdrs
			}
		}
	case actionCache:
		var params struct {
			Cache   *bool `json:"cache"`
			EdgeTTL *struct {
				rawTTL
				StatusCodeTTL json.RawMessage `json:"status_code_ttl"`
			} `json:"edge_ttl"`
			BrowserTTL *rawTTL `json:"browser_ttl"`
			CacheKey   *struct {
				IgnoreQueryStringsOrder *bool `json:"ignore_query_strings_order"`
				CacheDeceptionArmor     *bool `json:"cache_deception_armor"`
				CacheByDeviceType       *bool `json:"cache_by_device_type"`
				CustomKey               *struct {
					QueryString json.RawMessage `json:"query_string"`
					User        *struct {
						DeviceType *bool `json:"device_type"`
						Geo        *bool `json:"geo"`
						Lang       *bool `json:"lang"`
					} `json:"user"`
					Host *struct {
						Resolved *bool `json:"resolved"`
					} `json:"host"`
					Header *struct {
						ExcludeOrigin *bool    `json:"exclude_origin"`
						Include       []string `json:"include"`
						CheckPresence []string `json:"check_presence"`
					} `json:"header"`
					Cookie *struct {
						Include       []string `json:"include"`
						CheckPresence []string `json:"check_presence"`
					} `json:"cookie"`
				} `json:"custom_key"`
			} `json:"cache_key"`
			ServeStale *struct {
				DisableStaleWhileUpdating *bool `json:"disable_stale_while_updating"`
			} `json:"serve_stale"`
			RespectStrongETags      *bool `json:"respect_strong_etags"`
			OriginCacheControl      *bool `json:"origin_cache_control"`
			OriginErrorPagePassthru *bool `json:"origin_error_page_passthru"`
		}
		_, _ = segjson.Parse(rawParams, &params, segjson.DontCopyRawMessage)
		if params.Cache != nil {
			r.Cache.Eligibility = Bypass
			if *params.Cache {
				r.Cache.Eligibility = Eligible
			}
		}
		if params.EdgeTTL != nil {
			r.Cache.Edge = params.EdgeTTL.ttl()
			if len(params.EdgeTTL.StatusCodeTTL) > 0 {
				r.Cache.Codes = codesOf(params.EdgeTTL.StatusCodeTTL)
			}
		}
		if params.BrowserTTL != nil {
			r.Cache.Browser = params.BrowserTTL.ttl()
		}
		opts := map[string]string{}
		setBool := func(k string, b *bool) {
			if b != nil {
				if *b {
					opts[k] = On
				} else {
					opts[k] = Off
				}
			}
		}
		if ck := params.CacheKey; ck != nil {
			setBool("cache_key.ignore_query_strings_order", ck.IgnoreQueryStringsOrder)
			setBool("cache_key.cache_deception_armor", ck.CacheDeceptionArmor)
			setBool("cache_key.cache_by_device_type", ck.CacheByDeviceType)
			if custom := ck.CustomKey; custom != nil {
				if len(custom.QueryString) > 0 {
					r.Cache.Key.Query, r.Cache.Key.Params = queryOf(custom.QueryString)
				}
				if u := custom.User; u != nil {
					setBool("cache_key.custom_key.user.device_type", u.DeviceType)
					setBool("cache_key.custom_key.user.geo", u.Geo)
					setBool("cache_key.custom_key.user.lang", u.Lang)
				}
				if h := custom.Host; h != nil {
					setBool("cache_key.custom_key.host.resolved", h.Resolved)
				}
				if h := custom.Header; h != nil {
					setBool("cache_key.custom_key.header.exclude_origin", h.ExcludeOrigin)
					r.Cache.Key.Headers = h.Include
					r.Cache.Key.HeadersPresent = h.CheckPresence
				}
				if c := custom.Cookie; c != nil {
					r.Cache.Key.Cookies = c.Include
					r.Cache.Key.CookiesPresent = c.CheckPresence
				}
			}
		}
		if ss := params.ServeStale; ss != nil {
			setBool("serve_stale.disable_stale_while_updating", ss.DisableStaleWhileUpdating)
		}
		setBool("respect_strong_etags", params.RespectStrongETags)
		setBool("origin_cache_control", params.OriginCacheControl)
		setBool("origin_error_page_passthru", params.OriginErrorPagePassthru)
		r.Cache.Options = opts
	case actionRoute:
		var params struct {
			HostHeader string `json:"host_header"`
			SNI        struct {
				Value string `json:"value"`
			} `json:"sni"`
			Origin struct {
				Host string `json:"host"`
				Port int    `json:"port"`
			} `json:"origin"`
		}
		_ = segjson.Unmarshal(rawParams, &params)
		r.Origin = Origin{HostHeader: params.HostHeader, SNI: params.SNI.Value, Host: params.Origin.Host, Port: params.Origin.Port}
	case actionConfigure:
		r.Config = configValuesOf(rawParams)
	case actionCompress:
		var params struct {
			Algorithms []struct {
				Name string `json:"name"`
			} `json:"algorithms"`
		}
		_ = segjson.Unmarshal(rawParams, &params)
		if len(params.Algorithms) > 0 {
			r.Compression = make([]string, len(params.Algorithms))
			for i, a := range params.Algorithms {
				r.Compression[i] = a.Name
			}
		}
	case actionAnswer:
		var params struct {
			ContentType string `json:"content_type"`
			Content     string `json:"content"`
			Asset       string `json:"asset_name"`
			Status      int    `json:"status_code"`
		}
		_ = segjson.Unmarshal(rawParams, &params)
		r.Answer = Answer{ContentType: params.ContentType, Content: params.Content, Asset: params.Asset, Status: params.Status}
	}
}

// put sets name of parent to child, or takes it away when nothing is left in child.
func put(parent map[string]json.RawMessage, name string, child map[string]json.RawMessage) {
	if len(child) == 0 {
		delete(parent, name)
		return
	}
	parent[name] = encode(child)
}

// text sets name of params to value, or takes it away when that is empty.
func text(params map[string]json.RawMessage, name, value string) {
	if value == "" {
		delete(params, name)
		return
	}
	params[name] = encode(value)
}

// body is r as Cloudflare takes it, from before, the rule as it was. Only what differs between the two is written anew: every other parameter goes back as it came, and those of an action that changed go, as they mean nothing to another.
func (r Rule) body(before Rule) map[string]json.RawMessage {
	fields := maps.Clone(before.rawFields())
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	for _, name := range []string{"id", "version", "last_updated", "categories"} {
		delete(fields, name)
	}
	if r.Description != before.Description || fields["description"] != nil {
		fields["description"] = encode(r.Description)
	}
	fields["expression"], fields["action"], fields["enabled"] = encode(r.Expression), encode(r.Action), encode(r.Enabled)
	if r.Action != before.Action {
		delete(fields, "action_parameters")
		before = Rule{}
	}
	if r.sameAction(before) {
		return fields
	}
	params := object(fields["action_parameters"])
	if r.Redirect != before.Redirect {
		from := object(params["from_value"])
		if r.Redirect.Target != before.Redirect.Target {
			from["target_url"] = encode(r.Redirect.Target.body())
		}
		if r.Redirect.Status != before.Redirect.Status {
			from["status_code"] = encode(r.Redirect.Status)
		}
		if r.Redirect.KeepQuery != before.Redirect.KeepQuery {
			from["preserve_query_string"] = encode(r.Redirect.KeepQuery)
		}
		put(params, "from_value", from)
	}
	uri := object(params["uri"])
	for name, v := range map[string][2]*Value{"path": {before.Path, r.Path}, "query": {before.Query, r.Query}} {
		switch {
		case sameValue(v[0], v[1]):
		case v[1] == nil:
			delete(uri, name)
		default:
			uri[name] = encode(v[1].body())
		}
	}
	put(params, "uri", uri)
	if !slices.Equal(r.Headers, before.Headers) {
		was, headers := object(params["headers"]), map[string]json.RawMessage{}
		for _, h := range r.Headers {
			if raw, ok := was[h.Name]; ok && slices.Contains(before.Headers, h) {
				headers[h.Name] = raw
				continue
			}
			body := map[string]string{}
			if h.Operation != RemoveHeader {
				body = h.Value.body()
			}
			body["operation"] = h.Operation
			headers[h.Name] = encode(body)
		}
		put(params, "headers", headers)
	}
	if e := r.Cache.Eligibility; e != before.Cache.Eligibility {
		delete(params, "cache")
		if e == Bypass {
			// Cloudflare refuses every other setting beside it, but for the browser's time.
			maps.DeleteFunc(params, func(name string, _ json.RawMessage) bool { return name != "browser_ttl" })
			r.Cache, before.Cache = Cache{Browser: r.Cache.Browser}, Cache{Browser: before.Cache.Browser}
		}
		if e != "" {
			params["cache"] = encode(e == Eligible)
		}
	}
	for name, t := range map[string][2]TTL{"edge_ttl": {before.Cache.Edge, r.Cache.Edge}, "browser_ttl": {before.Cache.Browser, r.Cache.Browser}} {
		switch now := t[1]; {
		case now == t[0]:
		case now.Mode == "":
			store(params, name+".mode", nil)
			store(params, name+".default", nil)
		default:
			ttl := object(params[name])
			ttl["mode"] = encode(now.Mode)
			delete(ttl, "default")
			if now.Mode == OverrideOrigin {
				ttl["default"] = encode(int(now.Time / time.Second))
			}
			params[name] = encode(ttl)
		}
	}
	codes := !slices.Equal(r.Cache.Codes, before.Cache.Codes)
	if codes {
		store(params, codesPath, codesBody(r.Cache.Codes))
	}
	// Times for status codes, also those of a shape Rule does not know, stay when the mode goes, and need one.
	if (codes || r.Cache.Edge != before.Cache.Edge) && r.Cache.Edge.Mode == "" && len(object(params["edge_ttl"])) > 0 {
		store(params, "edge_ttl.mode", encode(RespectOrigin))
	}
	if key, was := r.Cache.Key, before.Cache.Key; !key.same(was) {
		if key.Query != was.Query || !sameSet(key.Params, was.Params) {
			store(params, queryPath, key.queryBody())
		}
		old := was.lists()
		for i, l := range key.lists() {
			switch {
			case sameSet(*l.names, *old[i].names):
			case len(*l.names) == 0:
				store(params, l.path, nil)
			default:
				store(params, l.path, encode(*l.names))
			}
		}
	}
	storeValues(params, before.Cache.Options, r.Cache.Options)
	if o, was := r.Origin, before.Origin; o != was {
		if o.HostHeader != was.HostHeader {
			text(params, "host_header", o.HostHeader)
		}
		if o.SNI != was.SNI {
			sni := object(params["sni"])
			text(sni, "value", o.SNI)
			put(params, "sni", sni)
		}
		origin := object(params["origin"])
		if o.Host != was.Host {
			text(origin, "host", o.Host)
		}
		if o.Port != was.Port {
			delete(origin, "port")
			if o.Port != 0 {
				origin["port"] = encode(o.Port)
			}
		}
		put(params, "origin", origin)
	}
	storeValues(params, before.Config, r.Config)
	if !slices.Equal(r.Compression, before.Compression) {
		algorithms := make([]map[string]string, len(r.Compression))
		for i, name := range r.Compression {
			algorithms[i] = map[string]string{"name": name}
		}
		params["algorithms"] = encode(algorithms)
	}
	for name, v := range map[string][2]string{"content_type": {before.Answer.ContentType, r.Answer.ContentType}, "content": {before.Answer.Content, r.Answer.Content}, "asset_name": {before.Answer.Asset, r.Answer.Asset}} {
		if v[0] != v[1] {
			text(params, name, v[1])
		}
	}
	if status := r.Answer.Status; status != before.Answer.Status {
		delete(params, "status_code")
		if status != 0 {
			params["status_code"] = encode(status)
		}
	}
	fields["action_parameters"] = encode(params)
	return fields
}

// Client reads and changes the rules of zones.
type Client struct {
	session       *session.Session
	transforms    *managed_transforms.ManagedTransformService
	normalization *url_normalization.URLNormalizationService
	pageRules     *page_rules.PageRuleService
	snippets      *snippets.SnippetService
	errorPages    *custom_pages.CustomPageService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	o := s.Options()
	return &Client{session: s, transforms: managed_transforms.NewManagedTransformService(o...), normalization: url_normalization.NewURLNormalizationService(o...), pageRules: page_rules.NewPageRuleService(o...), snippets: snippets.NewSnippetService(o...), errorPages: custom_pages.NewCustomPageService(o...)}
}

// rulesets sends a request about a zone's rulesets, path under them, and reads the ruleset it answers. The SDK's types know only some of a rule's parts and would drop the others from what is written back, so rules travel as they are.
func (c *Client) rulesets(ctx context.Context, method, zoneID, path string, in any) (Ruleset, error) {
	var out struct {
		ID    string            `json:"id"`
		Rules []json.RawMessage `json:"rules"`
	}
	if err := c.session.JSON(ctx, method, "zones/"+url.PathEscape(zoneID)+"/rulesets"+path, nil, in, &out); err != nil {
		return Ruleset{}, err
	}
	set := Ruleset{ID: out.ID, Rules: make([]Rule, len(out.Rules))}
	for i, raw := range out.Rules {
		set.Rules[i] = ruleOfRaw(raw)
	}
	return set, nil
}

// noneYet reports whether err says that the zone has no rules of a phase yet, and not that the request led nowhere, as with a zone's ID that is empty or malformed.
func noneYet(err error) bool {
	e, ok := session.AsAPIError(err)
	return ok && e.Status == http.StatusNotFound && !slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == 7000 || p.Code == 7003 })
}

// Rules returns the zone's own rules of a phase in the order they run, none when it never had any.
func (c *Client) Rules(ctx context.Context, zoneID string, phase Phase) (Ruleset, error) {
	set, err := c.rulesets(ctx, http.MethodGet, zoneID, "/phases/"+url.PathEscape(string(phase))+"/entrypoint", nil)
	if noneYet(err) {
		return Ruleset{}, nil
	}
	return set, err
}

// AddRule puts r after the zone's rules of a phase, making their ruleset when it is the first, and returns them all.
func (c *Client) AddRule(ctx context.Context, zoneID string, phase Phase, r Rule) (Ruleset, error) {
	set, err := c.Rules(ctx, zoneID, phase)
	if err != nil {
		return Ruleset{}, err
	}
	if r.Action == "" {
		r.Action = phase.Action()
	}
	body := r.body(Rule{})
	if set.ID == "" {
		return c.rulesets(ctx, http.MethodPost, zoneID, "", map[string]any{"name": "default", "kind": "zone", "phase": phase, "rules": []any{body}})
	}
	return c.rulesets(ctx, http.MethodPost, zoneID, "/"+url.PathEscape(set.ID)+"/rules", body)
}

// ErrGone is a change of a rule that the zone no longer has.
var ErrGone = errors.New("the rule no longer exists")

// EditRule reads the rule id of a phase again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does every part Rule does not show. It returns all the phase's rules. An error of change saves nothing.
func (c *Client) EditRule(ctx context.Context, zoneID string, phase Phase, id string, change func(*Rule) error) (Ruleset, error) {
	set, err := c.Rules(ctx, zoneID, phase)
	if err != nil {
		return Ruleset{}, err
	}
	i := slices.IndexFunc(set.Rules, func(r Rule) bool { return r.ID == id })
	if i < 0 {
		return Ruleset{}, ErrGone
	}
	// Read anew, so that change cannot reach into the rule it is compared with.
	next := ruleOfRaw(set.Rules[i].raw)
	if err := change(&next); err != nil {
		return Ruleset{}, err
	}
	return c.rulesets(ctx, http.MethodPatch, zoneID, rulePath(set.ID, id), next.body(set.Rules[i]))
}

func rulePath(ruleset, id string) string {
	return "/" + url.PathEscape(ruleset) + "/rules/" + url.PathEscape(id)
}

// MoveRule puts the rule id of a ruleset before the rule called before, or last when that is empty, and returns all its rules.
func (c *Client) MoveRule(ctx context.Context, zoneID, rulesetID, id, before string) (Ruleset, error) {
	position := map[string]string{"before": before}
	if before == "" {
		position = map[string]string{"after": ""}
	}
	return c.rulesets(ctx, http.MethodPatch, zoneID, rulePath(rulesetID, id), map[string]any{"position": position})
}

// DeleteRule removes the rule id of a phase's ruleset and returns the others. A rule that is gone already is no failure.
func (c *Client) DeleteRule(ctx context.Context, zoneID string, phase Phase, rulesetID, id string) (Ruleset, error) {
	set, err := c.rulesets(ctx, http.MethodDelete, zoneID, rulePath(rulesetID, id), nil)
	if session.KindOf(err) == session.KindNotFound {
		return c.Rules(ctx, zoneID, phase)
	}
	return set, err
}

// ManagedTransform is a change of headers that Cloudflare wrote and a zone turns on.
type ManagedTransform struct {
	// ID is Cloudflare's name of it, such as "add_security_headers".
	ID string
	// Response is one that changes responses rather than requests.
	Response bool
	Enabled  bool
	// Blocked is one that cannot be turned on while one of Conflicts is.
	Blocked   bool
	Conflicts []string
}

// ManagedTransforms returns the managed transforms the zone's plan has.
func (c *Client) ManagedTransforms(ctx context.Context, zoneID string) ([]ManagedTransform, error) {
	found, err := c.transforms.List(ctx, managed_transforms.ManagedTransformListParams{ZoneID: sdk.String(zoneID)})
	if err != nil {
		return nil, err
	}
	return transformsOf(found.JSON.RawJSON())
}

// SetManagedTransform turns t on or off, and returns all the zone's managed transforms as they then are.
func (c *Client) SetManagedTransform(ctx context.Context, zoneID string, t ManagedTransform, on bool) ([]ManagedTransform, error) {
	params := managed_transforms.ManagedTransformEditParams{ZoneID: sdk.String(zoneID)}
	params.ManagedRequestHeaders.Value, params.ManagedRequestHeaders.Present = []managed_transforms.ManagedTransformEditParamsManagedRequestHeader{}, true
	params.ManagedResponseHeaders.Value, params.ManagedResponseHeaders.Present = []managed_transforms.ManagedTransformEditParamsManagedResponseHeader{}, true
	if t.Response {
		params.ManagedResponseHeaders.Value, params.ManagedResponseHeaders.Present = []managed_transforms.ManagedTransformEditParamsManagedResponseHeader{{ID: sdk.String(t.ID), Enabled: sdk.Bool(on)}}, true
	} else {
		params.ManagedRequestHeaders.Value, params.ManagedRequestHeaders.Present = []managed_transforms.ManagedTransformEditParamsManagedRequestHeader{{ID: sdk.String(t.ID), Enabled: sdk.Bool(on)}}, true
	}
	now, err := c.transforms.Edit(ctx, params)
	if err != nil {
		return nil, err
	}
	return transformsOf(now.JSON.RawJSON())
}

// transformsOf reads the answer itself, whose lists the SDK leaves untyped.
func transformsOf(raw string) ([]ManagedTransform, error) {
	type transform struct {
		ID        string   `json:"id"`
		Enabled   bool     `json:"enabled"`
		Conflict  bool     `json:"has_conflict"`
		Conflicts []string `json:"conflicts_with"`
	}
	var out struct {
		Request  []transform `json:"managed_request_headers"`
		Response []transform `json:"managed_response_headers"`
	}
	if err := segjson.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	list := make([]ManagedTransform, 0, len(out.Request)+len(out.Response))
	for i, t := range append(out.Request, out.Response...) {
		list = append(list, ManagedTransform{ID: t.ID, Response: i >= len(out.Request), Enabled: t.Enabled, Blocked: t.Conflict, Conflicts: t.Conflicts})
	}
	return list, nil
}

// Normalization is how a zone writes the URLs of requests in one form before its rules read them.
type Normalization struct {
	// Type is "rfc3986", or "cloudflare" for more changes than that.
	Type string
	// Scope is "none", "incoming", or "both" when the origin gets the changed URLs too.
	Scope string
}

// Normalization returns the zone's URL normalization.
func (c *Client) Normalization(ctx context.Context, zoneID string) (Normalization, error) {
	n, err := c.normalization.Get(ctx, url_normalization.URLNormalizationGetParams{ZoneID: sdk.String(zoneID)})
	if err != nil {
		return Normalization{}, err
	}
	return Normalization{Type: string(n.Type), Scope: string(n.Scope)}, nil
}

// SetNormalization changes the zone's URL normalization to n, and returns it as it then is.
func (c *Client) SetNormalization(ctx context.Context, zoneID string, n Normalization) (Normalization, error) {
	params := url_normalization.URLNormalizationUpdateParams{ZoneID: sdk.String(zoneID)}
	params.Type.Value, params.Type.Present = url_normalization.URLNormalizationUpdateParamsType(n.Type), true
	params.Scope.Value, params.Scope.Present = url_normalization.URLNormalizationUpdateParamsScope(n.Scope), true
	now, err := c.normalization.Update(ctx, params)
	if err != nil {
		return Normalization{}, err
	}
	return Normalization{Type: string(now.Type), Scope: string(now.Scope)}, nil
}

// PageRule is a rule of the older kind, which newer ones replace: this package adds none and changes nothing of what they do, but turns them on and off, orders and deletes them.
type PageRule struct {
	ID string
	// Target is the pattern of the URLs it matches, with * for anything.
	Target string
	// Actions are what it sets, by Cloudflare's names. An action that takes no value has an empty one.
	Actions  []Setting
	Enabled  bool
	Priority int
	Modified time.Time
}

// noPageRule is the code of a request about a page rule that is not there, which is no 404.
const noPageRule = 1002

// PageRules returns the zone's page rules, the one that wins first.
func (c *Client) PageRules(ctx context.Context, zoneID string) ([]PageRule, error) {
	var found []page_rules.PageRule
	// Cloudflare's reference says that a list without a status has the disabled ones alone.
	for _, status := range []page_rules.PageRuleListParamsStatus{page_rules.PageRuleListParamsStatusActive, page_rules.PageRuleListParamsStatusDisabled} {
		params := page_rules.PageRuleListParams{ZoneID: sdk.String(zoneID)}
		params.Status.Value, params.Status.Present = status, true
		some, err := c.pageRules.List(ctx, params)
		if err != nil {
			return nil, err
		}
		if some == nil {
			continue
		}
		for _, r := range *some {
			// One switched between the two requests is in both answers.
			found = append(slices.DeleteFunc(found, func(o page_rules.PageRule) bool { return o.ID == r.ID }), r)
		}
	}
	list := make([]PageRule, 0, len(found))
	for _, f := range found {
		r := PageRule{ID: f.ID, Enabled: f.Status == page_rules.PageRuleStatusActive, Priority: int(f.Priority), Modified: f.ModifiedOn}
		if len(f.Targets) > 0 {
			r.Target = f.Targets[0].Constraint.Value
		}
		// The values are of many shapes, which the SDK merges into one; they are shown as Cloudflare writes them.
		var raw struct {
			Actions []struct {
				ID    string          `json:"id"`
				Value json.RawMessage `json:"value"`
			} `json:"actions"`
		}
		_ = segjson.Unmarshal([]byte(f.JSON.RawJSON()), &raw)
		for _, a := range raw.Actions {
			s := Setting{Name: a.ID, Value: string(a.Value)}
			var word string
			var forward struct {
				URL    string `json:"url"`
				Status int    `json:"status_code"`
			}
			if segjson.Unmarshal(a.Value, &word) == nil {
				s.Value = word
			} else if segjson.Unmarshal(a.Value, &forward) == nil && forward.URL != "" {
				s.Value = strings.TrimSpace(strconv.Itoa(forward.Status) + " " + forward.URL)
			}
			r.Actions = append(r.Actions, s)
		}
		list = append(list, r)
	}
	slices.SortStableFunc(list, func(a, b PageRule) int { return b.Priority - a.Priority })
	return list, nil
}

// DeletePageRule removes the page rule id. One that is gone already is no failure.
func (c *Client) DeletePageRule(ctx context.Context, zoneID, id string) error {
	_, err := c.pageRules.Delete(ctx, id, page_rules.PageRuleDeleteParams{ZoneID: sdk.String(zoneID)})
	if err = pageRuleGone(err); errors.Is(err, ErrGone) {
		return nil
	}
	return err
}

// pageRuleGone is ErrGone for err when that says that there is no such page rule.
func pageRuleGone(err error) error {
	e, ok := session.AsAPIError(err)
	if session.KindOf(err) == session.KindNotFound || ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == noPageRule }) {
		return ErrGone
	}
	return err
}

// EnablePageRule turns the page rule id on or off.
func (c *Client) EnablePageRule(ctx context.Context, zoneID, id string, on bool) error {
	status := page_rules.PageRuleEditParamsStatusDisabled
	if on {
		status = page_rules.PageRuleEditParamsStatusActive
	}
	params := page_rules.PageRuleEditParams{ZoneID: sdk.String(zoneID)}
	params.Status.Value, params.Status.Present = status, true
	_, err := c.pageRules.Edit(ctx, id, params)
	return pageRuleGone(err)
}

// MovePageRule puts the page rule id before the one called before, or last when that is empty. Only the first that matches a request counts.
func (c *Client) MovePageRule(ctx context.Context, zoneID, id, before string) error {
	list, err := c.PageRules(ctx, zoneID)
	if err != nil {
		return err
	}
	at := func(id string) int { return slices.IndexFunc(list, func(r PageRule) bool { return r.ID == id }) }
	from := at(id)
	if from < 0 || before != "" && at(before) < 0 {
		return ErrGone
	}
	if id == before {
		return nil
	}
	moved := list[from]
	list = slices.Delete(list, from, from+1)
	to := len(list)
	if before != "" {
		to = at(before)
	}
	list = slices.Insert(list, to, moved)
	// A rule's place is its priority, the highest first. From the last one up, only those that are not above the next one get another, so that most stay as they are.
	for i := len(list) - 2; i >= 0; i-- {
		if list[i].Priority > list[i+1].Priority {
			continue
		}
		list[i].Priority = list[i+1].Priority + 1
		if _, err := c.pageRules.Edit(ctx, list[i].ID, page_rules.PageRuleEditParams{ZoneID: sdk.String(zoneID), Priority: sdk.Int(int64(list[i].Priority))}); err != nil {
			return pageRuleGone(err)
		}
	}
	return nil
}
