package workers

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// header is a line of a destination's form: what to send along. Its key stays with it as others go.
type header struct {
	key         int
	name, value string
}

// destinationForm is the dialog that adds a destination, or changes the one that is as was.
type destinationForm struct {
	page          *page
	open          *core.Signal[bool]
	was           *core.Signal[Destination]
	name, address *core.Signal[string]
	telemetry     *core.Signal[Telemetry]
	enabled       *core.Signal[bool]
	// replace sends headers in place of those it has. A new one has none.
	replace *core.Signal[bool]
	headers *core.Signal[[]header]
	last    int
}

func newDestinationForm(cx *core.Scope, p *page) *destinationForm {
	return &destinationForm{page: p, open: core.NewSignal(cx, false), was: core.NewSignalFunc(cx, Destination{}, nil), name: core.NewSignal(cx, ""), address: core.NewSignal(cx, ""), telemetry: core.NewSignal(cx, TelemetryTraces), enabled: core.NewSignal(cx, true),
		replace: core.NewSignal(cx, true), headers: core.NewSignalFunc[[]header](cx, nil, nil)}
}

// edit opens the dialog for d, a new one when it has no slug.
func (f *destinationForm) edit(d Destination) {
	f.was.Set(d)
	f.name.Set("")
	f.address.Set(d.URL)
	f.telemetry.Set(TelemetryTraces)
	f.enabled.Set(d.Enabled)
	f.replace.Set(d.Slug == "")
	f.headers.Set(nil)
	f.more("Authorization")
	f.open.Set(true)
}

// more adds a line for the header called name.
func (f *destinationForm) more(name string) {
	f.last++
	f.headers.Set(append(slices.Clone(f.headers.GetUntracked()), header{key: f.last, name: name}))
}

// typed are the headers to send, and whether each line has a name and a value. A single line without a value stands for an endpoint that needs none; for a destination that is there, only without a name too, since that takes away the credentials it has.
func (f *destinationForm) typed() (map[string]string, bool) {
	lines := f.headers.Get()
	headers := map[string]string{}
	if len(lines) == 1 && lines[0].value == "" && (f.was.Get().Slug == "" || strings.TrimSpace(lines[0].name) == "") {
		return headers, true
	}
	for _, h := range lines {
		name := strings.TrimSpace(h.name)
		if name == "" || strings.TrimSpace(h.value) == "" || strings.ContainsAny(name, " :\r\n") {
			return nil, false
		}
		headers[name] = strings.TrimSpace(h.value)
	}
	return headers, len(headers) == len(lines)
}

func validEndpoint(address string) bool {
	u, err := url.Parse(address)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != ""
}

func (f *destinationForm) valid() bool {
	was, address := f.was.Get(), strings.TrimSpace(f.address.Get())
	if _, ok := f.typed(); f.replace.Get() && !ok || !validEndpoint(address) {
		return false
	}
	if was.Slug == "" {
		return ValidDestination(strings.TrimSpace(f.name.Get()))
	}
	return address != was.URL || f.enabled.Get() != was.Enabled || f.replace.Get()
}

func (f *destinationForm) dialog(cx *core.Scope, reload func()) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		was := f.was.Get()
		added := was.Slug == ""
		title, done := locales.AddDestination(cx), locales.DestinationAdded(f.page.cx)
		address := kit.TextField(locales.Endpoint(cx), f.address, ui.Input{Placeholder: "https://otel.example.com/v1/traces", KeyboardType: core.KeyboardURL, TestID: "destination-url", Invalid: func() bool { a := strings.TrimSpace(f.address.Get()); return a != "" && !validEndpoint(a) }})
		address.Rule = locales.EndpointRule(cx)
		var fields []core.Node
		if added {
			name := kit.TextField(locales.Name(cx), f.name, ui.Input{Placeholder: "grafana-traces", AutoFocus: true, TestID: "destination-name", Invalid: func() bool { n := strings.TrimSpace(f.name.Get()); return n != "" && !ValidDestination(n) }})
			name.Rule = locales.DestinationRule(cx)
			fields = append(fields, name,
				ui.Tabs[Telemetry]{Label: locales.Telemetry(cx), Value: f.telemetry.Get, OnChange: f.telemetry.Set, TestID: "destination-kind", Options: []ui.Option[Telemetry]{{Value: TelemetryTraces, Label: locales.Traces(cx), TestID: "kind-traces"}, {Value: TelemetryLogs, Label: locales.Logs(cx), TestID: "kind-logs"}}}, address)
		} else {
			title, done = was.Name, locales.DestinationSaved(f.page.cx)
			if was.Failing() && was.Problem != "" {
				fields = append(fields, ui.FormSection{Children: []core.Node{ui.FormRow{Title: locales.Failed(cx), Detail: was.Problem, TestID: "destination-problem"}}})
			}
			fields = append(fields, address, ui.FormSection{Children: []core.Node{
				ui.FormRow{Title: locales.DestinationOn(cx), Control: ui.Switch{Label: locales.DestinationOn(cx), Checked: f.enabled.Get, OnChange: f.enabled.Set, TestID: "destination-on"}},
				ui.FormRow{Title: locales.ReplaceHeaders(cx), Detail: strings.Join(was.Headers, ", "), Control: ui.Switch{Label: locales.ReplaceHeaders(cx), Checked: f.replace.Get, OnChange: f.replace.Set, TestID: "replace-headers"}},
			}})
		}
		fields = append(fields, core.Show{When: f.replace.Get, Then: f.lines})
		clash, lost := errors.New(locales.DestinationChanged(cx)), errors.New(locales.HeadersLost(cx))
		form := kit.Form{Open: f.open, Title: title, TestID: "destination-form", Fields: fields, Valid: f.valid, Reload: reload,
			Submit: func() func(ctx context.Context) error {
				name, address, telemetry, enabled := strings.TrimSpace(f.name.GetUntracked()), strings.TrimSpace(f.address.GetUntracked()), f.telemetry.GetUntracked(), f.enabled.GetUntracked()
				var headers map[string]string
				if f.replace.GetUntracked() {
					headers = core.Untracked(cx, func() map[string]string { h, _ := f.typed(); return h })
				}
				p, before := f.page, was
				return func(ctx context.Context) error {
					if added {
						return p.client.AddDestination(ctx, p.AccountID, name, telemetry, address, headers)
					}
					err := p.client.ChangeDestination(ctx, p.AccountID, before, address, enabled, headers)
					switch {
					case errors.Is(err, ErrDestinationChanged):
						return clash
					case errors.Is(err, ErrHeadersLost):
						// The rest was saved, so sending the headers again starts from there.
						cx.Post(func() { was.URL, was.Enabled, was.Headers = address, enabled, nil })
						return lost
					}
					return err
				}
			},
			Done: func() {
				kit.Notify(f.page.cx, done)
				reload()
			}}
		if added {
			form.Action = locales.Create(cx)
		}
		return form
	})
}

// lines are the headers to type.
func (f *destinationForm) lines(cx *core.Scope) core.Node {
	return core.VStack(core.Style{Gap: 8},
		core.Text{Content: locales.Headers(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})},
		core.VStack(core.Style{Gap: 8}, core.Each(f.headers.Get, func(h header) int { return h.key }, func(cx *core.Scope, item func() header, index func() int) core.Node {
			key := core.Untracked(cx, item).key
			set := func(change func(h *header)) {
				lines := slices.Clone(f.headers.GetUntracked())
				if i := slices.IndexFunc(lines, func(h header) bool { return h.key == key }); i >= 0 {
					change(&lines[i])
					f.headers.Set(lines)
				}
			}
			share := func(points core.Points) core.Style {
				return core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(points), MinWidth: core.Pt(0)}
			}
			id := strconv.Itoa(key)
			return core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter},
				core.View{Style: share(110), Children: []core.Node{kit.Entry{Input: ui.Input{LabelFunc: func() string { return locales.HeaderName(cx, index()+1) }, Value: func() string { return item().name }, OnChange: func(s string) { set(func(h *header) { h.name = s }) }, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "header-name-" + id}}}},
				core.View{Style: share(150), Children: []core.Node{kit.Entry{Input: ui.Input{LabelFunc: func() string { return locales.HeaderValue(cx, index()+1) }, Value: func() string { return item().value }, OnChange: func(s string) { set(func(h *header) { h.value = s }) }, Masked: true, AutoComplete: core.AutoCompleteOff, TestID: "header-value-" + id}}}},
				ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.RemoveHeader(cx, index()+1) }, Disabled: func() bool { return len(f.headers.Get()) == 1 }, TestID: "remove-header-" + id, OnPress: func() {
					f.headers.Set(slices.DeleteFunc(slices.Clone(f.headers.GetUntracked()), func(h header) bool { return h.key == key }))
				}})
		})),
		ui.Button{Text: locales.AddHeader(cx), Icon: lucide.Plus, Variant: ui.ButtonGhost, Size: ui.SizeSmall, Style: core.Style{AlignSelf: core.AlignStart}, TestID: "add-header", OnPress: func() { f.more("") }})
}

// destinationList is the page of the account's OpenTelemetry destinations.
func (p *page) destinationList(cx *core.Scope) base.NavPage {
	locked := locales.DestinationsLocked(cx)
	list := kit.NewResource(cx, p.Session, p.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Destination, error) {
		all, err := p.client.Destinations(ctx, p.AccountID)
		if session.KindOf(err) == session.KindForbidden {
			err = errors.New(locked)
		}
		return all, err
	})
	form, confirm := newDestinationForm(cx, p), kit.NewConfirm(cx)
	remove := func(d Destination) {
		text := locales.DeleteDestinationText(cx)
		if len(d.Scripts) > 0 {
			text = locales.DeleteDestinationUsed(cx, strings.Join(d.Scripts, ", "))
		}
		confirm.Ask(locales.DeleteTitle(cx, d.Name), text, kit.DeleteLabel(cx), func(ctx context.Context) error { return p.client.DeleteDestination(ctx, p.AccountID, d.Slug) }, func() {
			kit.Notify(p.cx, locales.DestinationDeleted(p.cx))
			list.Refetch()
		})
	}
	return kit.Page{Title: locales.Destinations(cx), Back: func() { p.nav.Pop(1) }, TestID: "destinations",
		Actions: []core.Node{kit.Refresh(cx, list.Loading, list.Refetch), kit.DashboardMenu(cx, kit.DashWorkers.In(p.AccountID)), kit.New(ui.Button{Text: locales.AddShort(cx), Label: locales.AddDestination(cx), Icon: lucide.Plus, TestID: "add-destination", OnPress: func() { form.edit(Destination{Enabled: true}) }})},
		Body: core.Group{kit.Async[[]Destination]{Resource: list, IsEmpty: func(l []Destination) bool { return len(l) == 0 },
			Empty: kit.Blank{Icon: lucide.Send, Title: locales.NoDestinations(cx), TestID: "no-destinations"}, Then: func(cx *core.Scope, get func() []Destination) core.Node {
				return kit.Table[Destination]{TestID: "destination", Label: locales.Destinations(cx), Rows: get, Key: func(d Destination) string { return d.Slug }, OnOpen: form.edit,
					Acts: func(d Destination) []kit.Act {
						return []kit.Act{{Label: locales.DeleteNamed(cx, d.Name), Do: func() { remove(d) }}}
					},
					Columns: []kit.Column[Destination]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(d Destination) string { return d.Name }), Text: func(d Destination) string { return d.Name }},
						{Title: locales.Telemetry(cx), Width: 80, Text: func(d Destination) string { return telemetryName(cx, d.Telemetry) }},
						{Title: locales.Endpoint(cx), Flex: 3, Wide: true, Text: func(d Destination) string { return d.URL }},
						{Title: locales.Status(cx), Width: 130, Text: func(d Destination) string { return deliveryText(cx, d) }},
						{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() Destination) core.Node {
							return ui.IconButton{Icon: lucide.Trash, LabelFunc: func() string { return locales.DeleteNamed(cx, row().Name) }, TestID: "delete-destination", OnPress: func() { remove(core.Untracked(cx, row)) }}
						}},
					}}
			}}, form.dialog(cx, list.Refetch), confirm},
	}.Screen(cx)
}

func telemetryName(cx *core.Scope, t Telemetry) string {
	switch t {
	case TelemetryTraces:
		return locales.Traces(cx)
	case TelemetryLogs:
		return locales.Logs(cx)
	case TelemetryMetrics:
		return locales.Metrics(cx)
	}
	return string(t)
}

// deliveryText is how d's last delivery went.
func deliveryText(cx *core.Scope, d Destination) string {
	switch {
	case !d.Enabled:
		return locales.DestinationOff(cx)
	case d.Failing():
		return locales.Failed(cx)
	case d.Delivered.IsZero():
		return locales.NeverDelivered(cx)
	}
	return locales.Delivered(cx, kit.Ago(cx, d.Delivered))
}
