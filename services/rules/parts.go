package rules

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules/locales"
)

// The ways a valueField takes its text.
const (
	untouched = "keep"
	static    = "static"
	dynamic   = "dynamic"
)

// valueField edits a Value, or none while its mode is untouched. What was typed for one mode waits there while another shows.
type valueField struct {
	old                    Value
	mode, text, expression *core.Signal[string]
}

func newValueField(cx *core.Scope, v *Value) *valueField {
	f := &valueField{mode: core.NewSignal(cx, untouched), text: core.NewSignal(cx, ""), expression: core.NewSignal(cx, "")}
	if v == nil {
		return f
	}
	f.old = *v
	if v.Dynamic {
		f.mode.Set(dynamic)
		f.expression.Set(v.Text)
		return f
	}
	f.mode.Set(static)
	f.text.Set(v.Text)
	return f
}

func (f *valueField) get() *Value {
	was := func(dynamic bool) string {
		if f.old.Dynamic == dynamic {
			return f.old.Text
		}
		return ""
	}
	switch f.mode.Get() {
	case static:
		return &Value{Text: typed(f.text.Get(), was(false))}
	case dynamic:
		return &Value{Text: typed(f.expression.Get(), was(true)), Dynamic: true}
	}
	return nil
}

// input is the field for the mode, called label.
func (f *valueField) input(phase Phase, label, example, exampleExpression, testID string) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		switch f.mode.Get() {
		case static:
			return ui.Input{Label: label, Value: f.text.Get, OnChange: f.text.Set, Placeholder: example, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: testID}
		case dynamic:
			return expressionEditor(cx, phase, f.expression, label, exampleExpression, 1, testID)
		}
		return core.Group{}
	})
}

// field is the whole of it: the label, the choice of modes and the input. keep adds the mode that touches nothing.
func (f *valueField) field(cx *core.Scope, phase Phase, label, example, exampleExpression, testID string, keep bool) core.Node {
	modes := []ui.Option[string]{{Value: static, Label: locales.Static(cx), TestID: testID + "-static"}, {Value: dynamic, Label: locales.Dynamic(cx), TestID: testID + "-dynamic"}}
	if keep {
		modes = append([]ui.Option[string]{{Value: untouched, Label: locales.Unchanged(cx), TestID: testID + "-keep"}}, modes...)
	}
	return kit.Field{Label: label, Control: core.VStack(core.Style{Gap: 8},
		ui.Tabs[string]{Options: modes, Value: f.mode.Get, OnChange: f.mode.Set, Size: ui.SizeSmall, Label: label, TestID: testID + "-mode"},
		f.input(phase, label, example, exampleExpression, testID))}
}

// statuses are the redirects' codes the form offers, as Cloudflare's own does.
var statuses = []int{301, 302, 307, 308}

func statusText(cx *core.Scope, status int) string {
	switch status {
	case 301:
		return locales.Permanent(cx)
	case 302:
		return locales.Temporary(cx)
	case 307:
		return locales.TemporaryMethod(cx)
	case 308:
		return locales.PermanentMethod(cx)
	}
	return strconv.Itoa(status)
}

func (f *rulePage) redirectPart() part {
	was := f.old.Redirect
	target, status, query := newValueField(f.cx, &was.Target), core.NewSignal(f.cx, was.Status), core.NewSignal(f.cx, was.KeepQuery)
	return part{
		view: func(cx *core.Scope) core.Node {
			codes := statuses
			if !slices.Contains(codes, was.Status) {
				codes = append(slices.Clone(codes), was.Status)
			}
			options := make([]ui.Option[int], len(codes))
			for i, code := range codes {
				options[i] = ui.Option[int]{Value: code, Label: statusText(cx, code)}
			}
			return core.VStack(core.Style{Gap: 20},
				target.field(cx, f.phase, locales.Target(cx), "https://"+f.zone()+"/", `concat("https://`+f.zone()+`", http.request.uri.path)`, "form-target", false),
				kit.Field{Label: locales.StatusCode(cx), Control: ui.Select[int]{Options: options, Value: status.Get, OnChange: status.Set, Label: locales.StatusCode(cx), Style: core.Style{Width: core.Pt(280)}, TestID: "form-status"}},
				toggle(locales.KeepQuery(cx), query, "form-query"))
		},
		apply: func(r *Rule) {
			r.Redirect = Redirect{Target: *target.get(), Status: status.Get(), KeepQuery: query.Get()}
		},
		valid: func() bool { return target.get().Text != "" },
	}
}

func (f *rulePage) rewritePart() part {
	path, query := newValueField(f.cx, f.old.Path), newValueField(f.cx, f.old.Query)
	return part{
		view: func(cx *core.Scope) core.Node {
			return core.VStack(core.Style{Gap: 20},
				path.field(cx, f.phase, locales.Path(cx), "/new/", `regex_replace(http.request.uri.path, "^/old/", "/new/")`, "form-path", true),
				query.field(cx, f.phase, locales.Query(cx), locales.NoQuery(cx), `concat("lang=en&", http.request.uri.query)`, "form-query", true))
		},
		apply: func(r *Rule) { r.Path, r.Query = path.get(), query.get() },
		valid: func() bool {
			p, q := path.get(), query.get()
			// An empty query is one to drop; an empty path is none, and an empty expression neither.
			return (p != nil || q != nil || len(f.old.Settings()) > 0) && (p == nil || p.Text != "") && (q == nil || q.Text != "" || !q.Dynamic)
		},
	}
}

// headerRow is a header in the form.
type headerRow struct {
	key   int
	op    *core.Signal[string]
	name  *core.Signal[string]
	value *valueField
}

// headerOp is what the form does to a header: an operation, and the mode of its value.
func headerOp(operation, mode string) string {
	if operation == RemoveHeader {
		return operation
	}
	return operation + " " + mode
}

func (f *rulePage) headersPart() part {
	made := 0
	row := func(h Header) *headerRow {
		made++
		value := newValueField(f.cx, &h.Value)
		return &headerRow{key: made, op: core.NewSignal(f.cx, headerOp(h.Operation, value.mode.GetUntracked())), name: core.NewSignal(f.cx, h.Name), value: value}
	}
	var first []*headerRow
	for _, h := range f.old.Headers {
		first = append(first, row(h))
	}
	if len(first) == 0 {
		first = append(first, row(Header{Operation: SetHeader}))
	}
	rows := core.NewSignalFunc(f.cx, first, nil)
	read := func(r *headerRow) Header {
		operation, _, _ := strings.Cut(r.op.Get(), " ")
		h := Header{Name: strings.TrimSpace(r.name.Get()), Operation: operation}
		if operation != RemoveHeader {
			h.Value = *r.value.get()
		}
		return h
	}
	// Names are the same whatever their case.
	twice := func() string {
		seen := map[string]bool{}
		for _, r := range rows.Get() {
			name := strings.TrimSpace(r.name.Get())
			key := strings.ToLower(name)
			if name != "" && seen[key] {
				return name
			}
			seen[key] = true
		}
		return ""
	}
	return part{
		view: func(cx *core.Scope) core.Node {
			remove := func(key int) {
				rows.Set(slices.DeleteFunc(slices.Clone(rows.GetUntracked()), func(r *headerRow) bool { return r.key == key }))
			}
			return kit.Field{Label: locales.Headers(cx), Control: core.VStack(core.Style{Gap: 12},
				core.Each(rows.Get, func(r *headerRow) int { return r.key }, func(cx *core.Scope, item func() *headerRow, index func() int) core.Node {
					return f.headerCard(cx, core.Untracked(cx, item), index, remove)
				}),
				core.Show{When: func() bool { return twice() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{ContentFunc: func() string { return locales.Twice(cx, twice()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "header-twice"}
				}},
				core.HStack(core.Style{}, ui.Button{Text: locales.AddAnother(cx), Icon: lucide.Plus, Variant: ui.ButtonSecondary, TestID: "header-add", OnPress: func() {
					var added *headerRow
					f.cx.Run(func() { added = row(Header{Operation: SetHeader}) })
					rows.Set(append(slices.Clone(rows.GetUntracked()), added))
				}}))}
		},
		apply: func(r *Rule) {
			r.Headers = nil
			for _, row := range rows.Get() {
				if h := read(row); h != (Header{Operation: SetHeader}) {
					r.Headers = append(r.Headers, h)
				}
			}
			slices.SortStableFunc(r.Headers, func(a, b Header) int { return strings.Compare(a.Name, b.Name) })
		},
		valid: func() bool {
			list := rows.Get()
			return len(list) > 0 && twice() == "" && !slices.ContainsFunc(list, func(r *headerRow) bool {
				h := read(r)
				return !headerName(h.Name) || h.Operation != RemoveHeader && h.Value.Text == ""
			})
		},
	}
}

// headerName reports whether Cloudflare takes name for a header: letters, digits, "-" and "_".
func headerName(name string) bool {
	return name != "" && !strings.ContainsFunc(name, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_'
	})
}

// headerCard is the fields of a header.
func (f *rulePage) headerCard(cx *core.Scope, r *headerRow, index func() int, remove func(key int)) core.Node {
	type choice struct {
		operation, mode, label string
	}
	choices := []choice{{SetHeader, static, locales.SetStatic(cx)}, {SetHeader, dynamic, locales.SetDynamic(cx)}}
	// Cloudflare adds a second header of a name to responses alone; a request's rule made with one elsewhere keeps the choice.
	if f.phase == ResponseHeaders || slices.ContainsFunc(f.old.Headers, func(h Header) bool { return h.Operation == AddHeader }) {
		choices = append(choices, choice{AddHeader, static, locales.AddStatic(cx)}, choice{AddHeader, dynamic, locales.AddDynamic(cx)})
	}
	choices = append(choices, choice{RemoveHeader, "", locales.RemoveIt(cx)})
	options := make([]ui.Option[string], len(choices))
	for i, c := range choices {
		options[i] = ui.Option[string]{Value: headerOp(c.operation, c.mode), Label: c.label}
	}
	choose := func(op string) {
		r.op.Set(op)
		if _, mode, ok := strings.Cut(op, " "); ok {
			r.value.mode.Set(mode)
		}
	}
	number := func() string { return strconv.Itoa(index() + 1) }
	width := core.NewSignal(cx, core.Points(0))
	narrow := core.NewMemo(cx, func() bool {
		w := width.Get()
		if w == 0 {
			w = cx.Env().Window().Width
		}
		return w < 420
	})
	return core.View{Style: core.Style{Gap: 8, Padding: core.All(10), CornerRadius: ui.RadiusControl, BorderWidth: 1, BorderColor: ui.ColorLine}, TestIDFunc: func() string { return "header-" + number() }, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			operation := ui.Select[string]{Options: options, Value: r.op.Get, OnChange: choose, Label: locales.Change(cx), Style: core.Style{Width: core.Pt(130)}, TestID: "header-op"}
			name := ui.Input{Label: locales.HeaderName(cx), Placeholder: locales.HeaderName(cx), Value: r.name.Get, OnChange: r.name.Set, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "header-name"}
			leave := ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.LeaveOut(cx, number()) }, OnPress: func() { remove(r.key) }, TestID: "header-remove"}
			if narrow.Get() {
				// Beside the operation a name such as Content-Security-Policy would be cut.
				return core.VStack(core.Style{Gap: 8}, core.HStack(core.Style{Gap: 8, JustifyContent: core.JustifySpaceBetween}, operation, leave), name)
			}
			name.Style = core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}
			return core.HStack(core.Style{Gap: 8}, operation, name, leave)
		}),
		core.Show{When: func() bool { return r.op.Get() != RemoveHeader }, Then: func(cx *core.Scope) core.Node {
			return r.value.input(f.phase, locales.HeaderValue(cx), locales.HeaderValue(cx), "ip.src.country", "header-value")
		}},
	}}
}

// ttlField edits a TTL.
type ttlField struct {
	mode *core.Signal[string]
	time *core.Signal[time.Duration]
}

func newTTLField(cx *core.Scope, t TTL) ttlField {
	f := ttlField{mode: core.NewSignal(cx, t.Mode), time: core.NewSignal(cx, t.Time)}
	if t.Time == 0 && t.Mode != OverrideOrigin {
		f.time.Set(4 * time.Hour)
	}
	return f
}

func (f ttlField) get() TTL {
	if f.mode.Get() != OverrideOrigin {
		return TTL{Mode: f.mode.Get()}
	}
	return TTL{Mode: OverrideOrigin, Time: f.time.Get()}
}

// field shows the modes that options name, and was's own when that is another.
func (f ttlField) field(cx *core.Scope, label string, was TTL, options []ui.Option[string], testID string) core.Node {
	if !slices.ContainsFunc(options, func(o ui.Option[string]) bool { return o.Value == was.Mode }) {
		options = append(options, ui.Option[string]{Value: was.Mode, Label: was.Mode})
	}
	lengths := []ui.Option[time.Duration]{}
	list := timesWith(was.Time)
	if was.Mode == OverrideOrigin && was.Time <= 0 {
		list = append([]time.Duration{was.Time}, list...)
	}
	for _, t := range list {
		lengths = append(lengths, ui.Option[time.Duration]{Value: t, Label: kit.Length(cx, t)})
	}
	return kit.Field{Label: label, Control: core.HStack(core.Style{Gap: 8, Wrap: core.Wrap},
		ui.Select[string]{Options: options, Value: f.mode.Get, OnChange: f.mode.Set, Label: label, Style: core.Style{Width: core.Pt(280)}, TestID: testID},
		core.Show{When: func() bool { return f.mode.Get() == OverrideOrigin }, Then: func(cx *core.Scope) core.Node {
			return ui.Select[time.Duration]{Options: lengths, Value: f.time.Get, OnChange: f.time.Set, Label: locales.Duration(cx), Style: core.Style{Width: core.Pt(140)}, TestID: testID + "-time"}
		}})}
}

func (f *rulePage) cachePart() part {
	was := f.old.Cache
	eligible, edge, browser := core.NewSignal(f.cx, was.Eligibility), newTTLField(f.cx, was.Edge), newTTLField(f.cx, was.Browser)
	// Times for single status codes stand in the edge's settings, which go when those are not set at all.
	codes := slices.ContainsFunc(f.old.Settings(), func(s Setting) bool { return strings.HasPrefix(s.Name, "edge_ttl.") })
	drops := func() bool { return eligible.Get() == Bypass && was.Eligibility != Bypass }
	return part{
		drops: drops,
		view: func(cx *core.Scope) core.Node {
			choices := []ui.Option[Eligibility]{{Value: Eligible, Label: locales.EligibleLong(cx)}, {Value: Bypass, Label: locales.BypassCache(cx)}}
			if was.Eligibility == "" {
				choices = append(choices, ui.Option[Eligibility]{Label: locales.Unchanged(cx)})
			}
			edges := []ui.Option[string]{{Value: RespectOrigin, Label: locales.EdgeRespect(cx)}, {Value: BypassByDefault, Label: locales.EdgeBypass(cx)}, {Value: OverrideOrigin, Label: locales.EdgeOverride(cx)}}
			if !codes {
				edges = append([]ui.Option[string]{{Label: locales.Unchanged(cx)}}, edges...)
			}
			browsers := []ui.Option[string]{{Label: locales.Unchanged(cx)}, {Value: RespectOrigin, Label: locales.BrowserRespect(cx)}, {Value: BypassByDefault, Label: locales.BypassCache(cx)}, {Value: OverrideOrigin, Label: locales.BrowserOverride(cx)}}
			return core.VStack(core.Style{Gap: 20},
				kit.Field{Label: locales.Eligibility(cx), Control: ui.Select[Eligibility]{Options: choices, Value: eligible.Get, OnChange: eligible.Set, Label: locales.Eligibility(cx), Style: core.Style{Width: core.Pt(280)}, TestID: "form-eligible"}},
				core.Show{When: func() bool { return eligible.Get() != Bypass }, Then: func(cx *core.Scope) core.Node {
					return edge.field(cx, locales.EdgeTtl(cx), was.Edge, edges, "form-edge")
				}},
				browser.field(cx, locales.BrowserTtl(cx), was.Browser, browsers, "form-browser"))
		},
		apply: func(r *Rule) {
			r.Cache = Cache{Eligibility: eligible.Get(), Edge: edge.get(), Browser: browser.get()}
			if drops() {
				r.Cache.Edge = TTL{}
			}
		},
		valid: func() bool {
			return eligible.Get() != "" || edge.get().Mode != "" || browser.get().Mode != "" || len(f.old.Settings()) > 0
		},
	}
}

func (f *rulePage) originPart() part {
	was := f.old.Origin
	port := ""
	if was.Port != 0 {
		port = strconv.Itoa(was.Port)
	}
	host, sni, record, number := core.NewSignal(f.cx, was.HostHeader), core.NewSignal(f.cx, was.SNI), core.NewSignal(f.cx, was.Host), core.NewSignal(f.cx, port)
	get := func() Origin {
		o := Origin{HostHeader: strings.TrimSpace(host.Get()), SNI: strings.TrimSpace(sni.Get()), Host: strings.TrimSpace(record.Get())}
		o.Port, _ = input.Number(number.Get())
		return o
	}
	return part{
		view: func(cx *core.Scope) core.Node {
			field := func(label string, value *core.Signal[string], in ui.Input) core.Node {
				in.Placeholder = locales.Unchanged(cx)
				return kit.TextField(label, value, in)
			}
			return core.VStack(core.Style{Gap: 20},
				field(locales.HostHeader(cx), host, ui.Input{TestID: "form-host"}),
				field("SNI", sni, ui.Input{TestID: "form-sni"}),
				field(locales.DnsRecord(cx), record, ui.Input{TestID: "form-record"}),
				field(locales.Port(cx), number, ui.Input{KeyboardType: core.KeyboardNumber, Style: core.Style{Width: core.Pt(140)}, TestID: "form-port"}))
		},
		apply: func(r *Rule) { r.Origin = get() },
		valid: func() bool {
			o := get()
			return (strings.TrimSpace(number.Get()) == "" || o.Port >= 1 && o.Port <= 65535) && (o != Origin{} || len(f.old.Settings()) > 0)
		},
	}
}

func (f *rulePage) configPart() part {
	was := f.old.Config
	config := core.NewSignalFunc(f.cx, was, nil)
	change := func(name, value string) {
		next := map[string]string{}
		for k, v := range config.GetUntracked() {
			next[k] = v
		}
		next[name] = value
		if value == "" {
			delete(next, name)
		}
		config.Set(next)
	}
	values := func(c Configurable) []string {
		if v, ok := was[c.Name]; ok && !slices.Contains(c.Values, v) {
			return append(slices.Clone(c.Values), v)
		}
		return c.Values
	}
	chosen := func(on bool) []string {
		var names []string
		for _, c := range Configurables {
			if _, ok := config.Get()[c.Name]; ok == on {
				names = append(names, c.Name)
			}
		}
		return names
	}
	same := func(name string) string { return name }
	one := func(name string) Configurable {
		return Configurables[slices.IndexFunc(Configurables, func(c Configurable) bool { return c.Name == name })]
	}
	return part{
		view: func(cx *core.Scope) core.Node {
			open := core.NewSignal(cx, false)
			return kit.Field{Label: locales.Settings(cx), Control: core.VStack(core.Style{Gap: 12},
				core.Show{When: func() bool { return len(chosen(true)) > 0 }, Then: func(cx *core.Scope) core.Node {
					return ui.FormSection{Children: []core.Node{core.Each(func() []string { return chosen(true) }, same, func(cx *core.Scope, item func() string, _ func() int) core.Node {
						c := one(core.Untracked(cx, item))
						label := configName(cx, c.Name)
						var options []ui.Option[string]
						for _, v := range values(c) {
							options = append(options, ui.Option[string]{Value: v, Label: configValue(cx, c.Name, v)})
						}
						return ui.FormRow{Title: label, TestID: "config-" + c.Name, Control: core.HStack(core.Style{Gap: 4},
							ui.Select[string]{Options: options, Value: func() string { return config.Get()[c.Name] }, OnChange: func(v string) { change(c.Name, v) }, Label: label, Style: core.Style{Width: core.Pt(140)}, TestID: "value-" + c.Name},
							ui.IconButton{Icon: lucide.X, Label: locales.LeaveOut(cx, label), OnPress: func() { change(c.Name, "") }, TestID: "remove-" + c.Name})}
					})}}
				}},
				core.HStack(core.Style{}, core.Show{When: func() bool { return len(chosen(false)) > 0 }, Then: func(cx *core.Scope) core.Node {
					return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: locales.AddSetting(cx), TestID: "config-add", MaxHeight: 320,
						Trigger: ui.Button{Text: locales.AddSetting(cx), Icon: lucide.Plus, Variant: ui.ButtonSecondary}, Placement: core.PlaceBottom, Align: core.AlignStart,
						Children: []core.Node{core.Each(func() []string { return chosen(false) }, same, func(cx *core.Scope, item func() string, _ func() int) core.Node {
							c := one(core.Untracked(cx, item))
							return ui.MenuItem{Text: configName(cx, c.Name), TestID: "add-" + c.Name, OnSelect: func() { change(c.Name, c.Values[0]) }}
						})}}
				}}))}
		},
		apply: func(r *Rule) { r.Config = config.Get() },
		valid: func() bool { return len(config.Get()) > 0 || len(f.old.Settings()) > 0 },
	}
}

// compressions are the orders of algorithms the form offers.
var compressions = [][]string{{"zstd", "brotli", "gzip"}, {"brotli", "gzip"}, {"gzip"}, {"auto"}, {"default"}, {"none"}}

func (f *rulePage) compressionPart() part {
	const separator = " "
	chosen := core.NewSignal(f.cx, strings.Join(f.old.Compression, separator))
	return part{
		view: func(cx *core.Scope) core.Node {
			lists := compressions
			if !slices.ContainsFunc(lists, func(l []string) bool { return slices.Equal(l, f.old.Compression) }) {
				lists = append(slices.Clone(lists), f.old.Compression)
			}
			options := make([]ui.Option[string], len(lists))
			for i, l := range lists {
				options[i] = ui.Option[string]{Value: strings.Join(l, separator), Label: algorithmsText(cx, l)}
			}
			return kit.Field{Label: locales.Algorithms(cx), Control: ui.Select[string]{Options: options, Value: chosen.Get, OnChange: chosen.Set, Label: locales.Algorithms(cx), Style: core.Style{Width: core.Pt(280)}, TestID: "form-compression"}}
		},
		apply: func(r *Rule) { r.Compression = strings.Fields(chosen.Get()) },
		valid: func() bool { return chosen.Get() != "" },
	}
}
