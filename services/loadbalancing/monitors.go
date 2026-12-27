package loadbalancing

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/loadbalancing/locales"
)

// asks is what the monitor asks of a server, such as "HTTPS /healthz".
func (m Monitor) asks() string {
	text := strings.ToUpper(strings.ReplaceAll(m.Type, "_", " "))
	if m.Port > 0 && m.Port != usualPort(m.Type) {
		text += ":" + strconv.Itoa(m.Port)
	}
	if m.HTTP.Path != "" {
		text += " " + m.HTTP.Path
	}
	return text
}

func (m Monitor) name() string { return cmp.Or(m.Description, m.asks()) }

func (p *page) monitorTable(cx *core.Scope) core.Node {
	return kit.Async[[]Monitor]{Resource: p.monitors, IsEmpty: func(l []Monitor) bool { return len(l) == 0 }, Empty: kit.Blank{Icon: lucide.HeartPulse, Title: locales.NoMonitors(cx), TestID: "empty"}, Then: func(cx *core.Scope, get func() []Monitor) core.Node {
		return kit.Table[Monitor]{TestID: "monitor", Label: locales.Monitors(cx), Rows: get, Key: func(m Monitor) string { return m.ID }, OnOpen: p.monitor.ask, Columns: []kit.Column[Monitor]{
			{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(Monitor.name), Text: Monitor.name},
			{Title: locales.Asks(cx), Flex: 3, Mono: true, Text: Monitor.asks},
			{Title: locales.Interval(cx), Width: 150, Trailing: true, Text: func(m Monitor) string { return locales.EverySeconds(cx, m.Interval) }},
		}}
	}}
}

// monitorForm is the dialog that adds a monitor or changes one.
type monitorForm struct {
	p                                                                                              *page
	open                                                                                           *core.Signal[bool]
	editing                                                                                        *core.Signal[Monitor]
	note, typ, port, method, path, host, codes, body, interval, timeout, retries, fails, successes *core.Signal[string]
	redirects, anyCertificate                                                                      *core.Signal[bool]
}

func newMonitorForm(p *page) *monitorForm {
	text := func() *core.Signal[string] { return core.NewSignal(p.cx, "") }
	return &monitorForm{p: p, open: core.NewSignal(p.cx, false), editing: core.NewSignalFunc(p.cx, Monitor{}, nil), note: text(), typ: core.NewSignal(p.cx, CheckHTTPS), port: text(), method: core.NewSignal(p.cx, "GET"), path: text(), host: text(), codes: text(), body: text(), interval: text(), timeout: text(), retries: text(), fails: text(), successes: text(),
		redirects: core.NewSignal(p.cx, false), anyCertificate: core.NewSignal(p.cx, false)}
}

// ask opens the dialog on m, a new monitor when it has no ID.
func (f *monitorForm) ask(m Monitor) {
	f.editing.Set(m)
	port := ""
	if m.Port > 0 {
		port = strconv.Itoa(m.Port)
	}
	http := m.HTTP
	if !m.overHTTP() {
		// What the dialog asks once the type is another.
		http = newMonitor.HTTP
		http.Host = f.p.ZoneName
	}
	for field, text := range map[*core.Signal[string]]string{f.note: m.Description, f.typ: m.Type, f.port: port, f.method: http.Method, f.path: http.Path, f.host: http.Host, f.codes: http.Codes, f.body: http.Body,
		f.interval: strconv.Itoa(m.Interval), f.timeout: strconv.Itoa(m.Timeout), f.retries: strconv.Itoa(m.Retries), f.fails: strconv.Itoa(m.Fails), f.successes: strconv.Itoa(m.Successes)} {
		field.Set(text)
	}
	f.redirects.Set(http.Redirects)
	f.anyCertificate.Set(http.AnyCertificate)
	f.open.Set(true)
}

func (f *monitorForm) overHTTP() bool { return Monitor{Type: f.typ.Get()}.overHTTP() }

// code is the status the dialog holds, as Cloudflare writes it.
func (f *monitorForm) code() string {
	return strings.ToLower(strings.TrimSpace(input.Narrow(f.codes.Get())))
}

// goodCode reports whether c is a status, or a first digit for all that start with it.
func goodCode(c string) bool {
	if len(c) != 3 || c[0] < '1' || c[0] > '5' {
		return false
	}
	return c[1:] == "xx" || c[1] >= '0' && c[1] <= '9' && c[2] >= '0' && c[2] <= '9'
}

// read is the monitor the dialog holds, with the rest as in old.
func (f *monitorForm) read(old Monitor) (m Monitor, ok bool) {
	m, ok = old, true
	m.Description, m.Type, m.Port, m.HTTP = strings.TrimSpace(f.note.Get()), f.typ.Get(), 0, HTTPCheck{}
	switch {
	case strings.TrimSpace(f.port.Get()) != "":
		m.Port = number(f.port, 1, 65535, &ok)
	case m.Type == CheckTCP:
		// There is no usual one.
		ok = false
	}
	m.Interval, m.Timeout, m.Retries = number(f.interval, 5, 3600, &ok), number(f.timeout, 1, 3600, &ok), number(f.retries, 0, 100, &ok)
	m.Fails, m.Successes = number(f.fails, 0, 100, &ok), number(f.successes, 0, 100, &ok)
	if f.overHTTP() {
		m.HTTP = HTTPCheck{Method: f.method.Get(), Path: strings.TrimSpace(f.path.Get()), Host: strings.TrimSpace(f.host.Get()), Codes: f.code(), Body: f.body.Get(), Redirects: f.redirects.Get(), AnyCertificate: f.anyCertificate.Get()}
		ok = ok && strings.HasPrefix(m.HTTP.Path, "/") && (goodCode(m.HTTP.Codes) || m.HTTP.Codes == old.HTTP.Codes)
	}
	return m, ok
}

func (f *monitorForm) render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		p, old := f.p, f.editing.Get()
		fresh := old.ID == ""
		title := locales.EditMonitor(cx)
		if fresh {
			title = locales.AddMonitor(cx)
		}
		types := []ui.Option[string]{}
		for _, t := range []string{CheckHTTPS, CheckHTTP, CheckTCP, old.Type} {
			if len(types) < 3 || t != CheckHTTPS && t != CheckHTTP && t != CheckTCP {
				types = append(types, ui.Option[string]{Value: t, Label: Monitor{Type: t}.asks()})
			}
		}
		list := []core.Node{
			kit.TextField(locales.Note(cx), f.note, ui.Input{TestID: "monitor-note"}),
			kit.Field{Label: locales.Type(cx), Control: ui.Select[string]{Options: types, Value: f.typ.Get, Label: locales.Type(cx), Style: full, TestID: "monitor-type", OnChange: func(typ string) {
				// The usual port goes with the protocol, or an HTTP check would ask at 443.
				if n, ok := input.Number(f.port.GetUntracked()); ok && n == usualPort(f.typ.GetUntracked()) {
					f.port.Set("")
				}
				f.typ.Set(typ)
			}}},
			kit.Field{Label: locales.Port(cx), Control: ui.Input{Label: locales.Port(cx), Value: f.port.Get, OnChange: f.port.Set, KeyboardType: core.KeyboardNumber, TestID: "monitor-port", PlaceholderFunc: func() string {
				if n := usualPort(f.typ.Get()); n > 0 {
					return strconv.Itoa(n)
				}
				return ""
			}}},
			core.Show{When: f.overHTTP, Then: func(cx *core.Scope) core.Node {
				return core.VStack(core.Style{Gap: 12},
					choice(locales.Method(cx), f.method, []ui.Option[string]{{Value: "GET", Label: "GET"}, {Value: "HEAD", Label: "HEAD"}}, "monitor-method"),
					kit.TextField(locales.Path(cx), f.path, ui.Input{Placeholder: "/", NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "monitor-path"}),
					kit.TextField(locales.HostHeader(cx), f.host, ui.Input{NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "monitor-host"}),
					nameField(locales.Code(cx), locales.CodeRule(cx), "2xx", "monitor-codes", f.codes, func() bool { return !goodCode(f.code()) && f.code() != old.HTTP.Codes }),
					kit.TextField(locales.BodyText(cx), f.body, ui.Input{TestID: "monitor-body"}),
					kit.Toggle{Title: locales.Redirects(cx), Value: f.redirects, TestID: "monitor-redirects"},
					core.Show{When: func() bool { return f.typ.Get() == CheckHTTPS }, Then: func(cx *core.Scope) core.Node {
						return kit.Toggle{Title: locales.AnyCertificate(cx), Value: f.anyCertificate, TestID: "monitor-any-certificate"}
					}})
			}},
			beside(numberField(locales.IntervalSeconds(cx), f.interval, "monitor-interval"), numberField(locales.TimeoutSeconds(cx), f.timeout, "monitor-timeout"), numberField(locales.Retries(cx), f.retries, "monitor-retries")),
			beside(numberField(locales.Fails(cx), f.fails, "monitor-fails"), numberField(locales.Successes(cx), f.successes, "monitor-successes")),
		}
		var saved Monitor
		form := kit.Form{Open: f.open, Title: title, TestID: "monitor-form", Reload: p.monitors.Refetch, Fields: list,
			Valid:   func() bool { m, ok := f.read(old); return ok && (fresh || m != old) },
			Unsaved: func() bool { m, _ := f.read(old); return m != old },
			Submit: func() func(ctx context.Context) error {
				next, changed := core.Untracked(cx, func() Monitor { m, _ := f.read(old); return m }), errors.New(locales.Changed(p.cx))
				return func(ctx context.Context) (err error) {
					if fresh {
						saved, err = p.client.CreateMonitor(ctx, p.AccountID, next)
						return err
					}
					saved, err = p.client.UpdateMonitor(ctx, p.AccountID, old.ID, func(now *Monitor) error {
						if *now != old {
							return changed
						}
						*now = next
						return nil
					})
					return err
				}
			},
			Done: func() {
				kit.Notify(p.cx, locales.Saved(p.cx))
				settle(p.cx, p.monitors, saved, func(m Monitor) bool { return m.ID == saved.ID })
			}}
		if !fresh {
			form.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "monitor-delete", OnPress: func() {
				f.open.Set(false)
				p.confirm.Ask(locales.DeleteTitle(p.cx, old.name()), locales.DeleteMonitorText(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeleteMonitor(ctx, p.AccountID, old.ID) }, func() {
					kit.Notify(p.cx, locales.Deleted(p.cx))
					p.monitors.Refetch()
				})
			}}
		}
		return form
	})
}
