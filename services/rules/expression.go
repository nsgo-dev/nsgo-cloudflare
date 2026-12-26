package rules

import (
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	uieditor "github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/services/rules/locales"
)

// requestFields are what an expression usually asks about a request, and responseFields what the phases after the answer can ask too; the language has more of both.
var (
	requestFields = []string{
		"cf.bot_management.score", "cf.bot_management.verified_bot", "cf.client.bot", "cf.edge.server_port", "cf.random_seed", "cf.ray_id", "cf.tls_cipher", "cf.tls_client_auth.cert_verified", "cf.tls_version",
		"http.cookie", "http.host", "http.referer", "http.request.accepted_languages", "http.request.cookies", "http.request.full_uri", "http.request.headers", "http.request.headers.names", "http.request.headers.values", "http.request.method", "http.request.timestamp.sec",
		"http.request.uri", "http.request.uri.args", "http.request.uri.args.names", "http.request.uri.args.values", "http.request.uri.path", "http.request.uri.path.extension", "http.request.uri.query", "http.request.version", "http.user_agent", "http.x_forwarded_for",
		"ip.src", "ip.src.asnum", "ip.src.city", "ip.src.continent", "ip.src.country", "ip.src.is_in_european_union", "ip.src.lat", "ip.src.lon", "ip.src.region", "ip.src.region_code", "ip.src.timezone.name",
		"raw.http.request.full_uri", "raw.http.request.uri", "raw.http.request.uri.path", "raw.http.request.uri.query", "ssl",
	}
	responseFields = []string{"cf.response.1xxx_code", "cf.response.error_type", "http.response.code", "http.response.content_type.media_type", "http.response.headers", "http.response.headers.names", "http.response.headers.values"}
)

// functions are those an expression can call, to filter or to make a value.
var functions = []string{"all", "any", "cidr", "cidr6", "coalesce", "concat", "decode_base64", "encode_base64", "ends_with", "has_key", "has_value", "join", "len", "lookup_json_integer", "lookup_json_string", "lower", "md5", "regex_replace", "remove_bytes", "remove_query_args", "sha256", "split", "starts_with", "strip_prefix", "strip_suffix", "substring", "to_string", "trim", "upper", "url_decode", "uuidv4", "wildcard_replace"}

// operators are the language's words.
var operators = []string{"and", "contains", "eq", "ge", "gt", "in", "le", "lt", "matches", "ne", "not", "or", "strict", "wildcard", "xor"}

// fieldsOf are the fields the expressions of a phase can read.
func fieldsOf(phase Phase) []string {
	if phase == ResponseHeaders || phase == Compression || phase == CustomErrors {
		return slices.Concat(requestFields, responseFields)
	}
	return requestFields
}

// nameByte reports whether b is part of a field's, a function's or an operator's name.
func nameByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '.'
}

// completions are the names that can stand at the caret, after before on its line, whose last word they replace. They go field by field, as "http.request." is followed by what a request has.
func completions(phase Phase, before, query string) []editor.CompletionItem {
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
	add("field", fieldsOf(phase))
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

// expressionEditor edits an expression of a phase, kept in value, at least rows lines high.
func expressionEditor(cx *core.Scope, phase Phase, value *core.Signal[string], label, placeholder string, rows int, testID string) core.Node {
	ref := &editor.Ref{}
	return core.View{Style: core.Style{BorderWidth: 1, BorderColor: ui.ColorFieldBorder, Background: ui.ColorField, CornerRadius: ui.RadiusControl, Padding: core.Symmetric(4, 6), Overflow: core.Hidden,
		FocusWithin: &core.Style{BorderColor: core.ColorAccent}},
		Children: []core.Node{uieditor.Editor{Ref: ref, Value: value.Get, OnChange: value.Set, Language: "wirefilter",
			Label: label, Placeholder: placeholder, SoftWrap: true, NoLineNumbers: true, NoFolding: true, NoActiveLine: true, NoIndentGuides: true, MinRows: rows, MaxRows: 16, ScrollBeyondLastLine: -1, TestID: testID,
			Completion: true, CompletionTriggerCharacters: []string{"."}, Styles: editor.Styles{CompletionKind: core.Style{Width: core.Pt(58)}},
			OnCompletionRequest: func(r editor.CompletionRequest) {
				line := utf16.Encode([]rune(ref.Line(r.Position.Line)))
				before := string(utf16.Decode(line[:min(r.Position.Column, len(line))]))
				ref.PresentCompletions(r.ID, named(cx, completions(phase, before, r.Query)), false)
			}}}}
}
