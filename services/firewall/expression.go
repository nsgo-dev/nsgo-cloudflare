package firewall

import (
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	uieditor "github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall/locales"
)

// fields are what an expression of a custom rule usually asks about; the language has more.
var fields = []string{
	"cf.bot_management.corporate_proxy", "cf.bot_management.ja3_hash", "cf.bot_management.ja4", "cf.bot_management.js_detection.passed", "cf.bot_management.score", "cf.bot_management.static_resource", "cf.bot_management.verified_bot",
	"cf.client.bot", "cf.edge.server_ip", "cf.edge.server_port", "cf.threat_score", "cf.tls_cipher", "cf.tls_client_auth.cert_presented", "cf.tls_client_auth.cert_revoked", "cf.tls_client_auth.cert_verified", "cf.tls_version", "cf.verified_bot_category",
	"cf.waf.content_scan.has_malicious_obj", "cf.waf.content_scan.has_obj", "cf.waf.credential_check.password_leaked", "cf.waf.credential_check.username_and_password_leaked", "cf.waf.score", "cf.waf.score.class", "cf.waf.score.rce", "cf.waf.score.sqli", "cf.waf.score.xss",
	"http.cookie", "http.host", "http.referer", "http.request.accepted_languages", "http.request.body.form", "http.request.body.mime", "http.request.body.raw", "http.request.body.size", "http.request.body.truncated", "http.request.cookies",
	"http.request.full_uri", "http.request.headers", "http.request.headers.names", "http.request.headers.values", "http.request.method", "http.request.timestamp.sec", "http.request.uri", "http.request.uri.args", "http.request.uri.args.names", "http.request.uri.args.values",
	"http.request.uri.path", "http.request.uri.path.extension", "http.request.uri.query", "http.request.version", "http.user_agent", "http.x_forwarded_for",
	"ip.src", "ip.src.asnum", "ip.src.city", "ip.src.continent", "ip.src.country", "ip.src.is_in_european_union", "ip.src.region", "ip.src.region_code", "raw.http.request.full_uri", "raw.http.request.uri", "raw.http.request.uri.path", "raw.http.request.uri.query", "ssl",
}

// answered are the fields of an answer, which only the expression of what a rate limit counts can ask about.
var answered = []string{"http.response.code", "http.response.headers", "http.response.headers.names", "http.response.headers.values"}

// functions are those an expression that filters can call.
var functions = []string{"all", "any", "cidr", "cidr6", "coalesce", "concat", "decode_base64", "ends_with", "has_key", "has_value", "is_jwt_present", "is_jwt_valid", "is_timed_hmac_valid_v0", "join", "len", "lookup_json_integer", "lookup_json_string", "lower", "remove_bytes", "starts_with", "strip_prefix", "strip_suffix", "substring", "to_string", "trim", "upper", "url_decode"}

// operators are the language's words.
var operators = []string{"and", "contains", "eq", "ge", "gt", "in", "le", "lt", "matches", "ne", "not", "or", "strict", "wildcard", "xor"}

// nameByte reports whether b is part of a field's, a function's or an operator's name, or of a number or an address.
func nameByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '.' || b == ':'
}

// highlighter colours the rules language, which the editor does not know.
type highlighter struct{}

// Highlight implements editor.Highlighter. A string can run over lines, so it reads from the first one.
func (highlighter) Highlight(lines []string, from, to int) [][]editor.Token {
	out := make([][]editor.Token, to-from)
	inString := false
	for n, line := range lines[:to] {
		var tokens []editor.Token
		add := func(start, end int, kind string) {
			tokens = append(tokens, editor.Token{Start: start, End: end, Kind: kind})
		}
		for i := 0; i < len(line); {
			start := i
			switch b := line[i]; {
			case inString || b == '"':
				if !inString {
					i++
				}
				inString = true
				for i < len(line) && inString {
					switch line[i] {
					case '\\':
						i++
					case '"':
						inString = false
					}
					i++
				}
				i = min(i, len(line))
				add(start, i, "string")
			case b == '$' || nameByte(b):
				for i++; i < len(line) && nameByte(line[i]); i++ {
				}
				word := line[start:i]
				switch {
				case b == '$':
					add(start, i, "title")
				case slices.Contains(operators, word):
					add(start, i, "keyword")
				case word == "true" || word == "false" || b >= '0' && b <= '9' || strings.Contains(word, ":"):
					add(start, i, "number")
				case strings.HasPrefix(strings.TrimLeft(line[i:], " "), "("):
					add(start, i, "built")
				default:
					add(start, i, "attr")
				}
			case strings.IndexByte("=!<>&|^~", b) >= 0:
				for i++; i < len(line) && strings.IndexByte("=!<>&|^~", line[i]) >= 0; i++ {
				}
				add(start, i, "keyword")
			default:
				i++
			}
		}
		if n >= from {
			out[n-from] = tokens
		}
	}
	return out
}

// completions are the names that can stand at the caret, after before on its line, whose last word they replace: fields, functions and operators. They go field by field, as "http.request." is followed by what a request has.
func completions(before, query string, fields []string) []editor.CompletionItem {
	head := strings.TrimSuffix(before, query)
	if strings.Count(head, `"`)%2 == 1 {
		return nil
	}
	start := len(head)
	for start > 0 && nameByte(head[start-1]) {
		start--
	}
	path := head[start:]
	var items []editor.CompletionItem
	add := func(kind editor.CompletionKind, names []string) {
		for _, name := range names {
			if rest, ok := strings.CutPrefix(name, path); ok && rest != "" {
				items = append(items, editor.CompletionItem{Label: name, Kind: kind, InsertText: rest, FilterText: rest})
			}
		}
	}
	add("field", fields)
	if path == "" {
		add("function", functions)
		add("operator", operators)
	}
	return items
}

// named is items with their kinds in the user's language: the editor shows them as they are.
func named(cx *core.Scope, items []editor.CompletionItem) []editor.CompletionItem {
	names := map[editor.CompletionKind]string{"field": locales.KindField(cx), "function": locales.KindFunction(cx), "operator": locales.KindOperator(cx)}
	for i := range items {
		items[i].Kind = editor.CompletionKind(names[items[i].Kind])
	}
	return items
}

// expressionEditor edits an expression, kept in value, and offers the fields that names returns.
func expressionEditor(cx *core.Scope, value *core.Signal[string], label, placeholder, testID string, names func() []string) core.Node {
	ref := &editor.Ref{}
	return core.View{Style: core.Style{BorderWidth: 1, BorderColor: ui.ColorFieldBorder, Background: ui.ColorField, CornerRadius: ui.RadiusControl, Padding: core.Symmetric(6, 4), Overflow: core.Hidden,
		FocusWithin: &core.Style{BorderColor: core.ColorAccent}},
		Children: []core.Node{uieditor.Editor{Ref: ref, Value: value.Get, OnChange: value.Set, Language: "wirefilter", Highlighter: func(string) editor.Highlighter { return highlighter{} },
			Label: label, Placeholder: placeholder, SoftWrap: true, NoLineNumbers: true, NoFolding: true, NoActiveLine: true, NoIndentGuides: true, MinRows: 4, MaxRows: 16, ScrollBeyondLastLine: -1, TestID: testID,
			Completion: true, CompletionTriggerCharacters: []string{"."},
			OnCompletionRequest: func(r editor.CompletionRequest) {
				line := utf16.Encode([]rune(ref.Line(r.Position.Line)))
				before := string(utf16.Decode(line[:min(r.Position.Column, len(line))]))
				ref.PresentCompletions(r.ID, named(cx, completions(before, r.Query, core.Untracked(cx, names))), false)
			}}}}
}
