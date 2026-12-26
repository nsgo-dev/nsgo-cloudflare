package zones

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// HealthChecks is a zone's page of the checks that its servers still answer. It fills what holds it.
type HealthChecks struct {
	Session *session.Session
	ZoneID  string
	// ZoneName is the Host header that a new check starts with, and with AccountID the way to Cloudflare's dashboard: without a name there is none, and without an account the dashboard asks for it.
	ZoneName, AccountID string
	// Free has the page say that the free plan has no checks, in place of a way to add one.
	Free bool
	// Back, when set, puts a back button before the title.
	Back func()
}

// health is the page's state.
type health struct {
	HealthChecks
	cx      *core.Scope
	client  *Client
	list    *core.Resource[[]HealthCheck]
	confirm *kit.Confirm

	// The dialog edits a copy of editing, whose ID is empty for a new check.
	open                                                                                                   *core.Signal[bool]
	editing                                                                                                *core.Signal[HealthCheck]
	name, note, address, typ, port, method, path, host, body, interval, timeout, retries, fails, successes *core.Signal[string]
	running, redirects, anyCertificate                                                                     *core.Signal[bool]
	codes                                                                                                  *kit.Tags
	regions                                                                                                *core.Signal[[]string]
}

// newCheck is what the dialog starts a check with.
var newCheck = HealthCheck{Type: CheckHTTPS, Interval: 60, Timeout: 5, Retries: 2, Fails: 1, Successes: 1, HTTP: HTTPCheck{Method: "GET", Path: "/", Codes: []string{"200"}}}

// Render implements core.Node.
func (v HealthChecks) Render(cx *core.Scope) core.Node {
	return kit.Root(cx, func(cx *core.Scope) core.Node {
		text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
		p := &health{HealthChecks: v, cx: cx, client: NewClient(v.Session), confirm: kit.NewConfirm(cx), open: core.NewSignal(cx, false), editing: core.NewSignalFunc(cx, HealthCheck{}, nil),
			name: text(), note: text(), address: text(), typ: core.NewSignal(cx, CheckHTTPS), port: text(), method: core.NewSignal(cx, "GET"), path: text(), host: text(), body: text(), interval: text(), timeout: text(), retries: text(), fails: text(), successes: text(),
			running: core.NewSignal(cx, true), redirects: core.NewSignal(cx, false), anyCertificate: core.NewSignal(cx, false), codes: kit.NewTags(cx, nil, cleanCodes), regions: core.NewSignalFunc[[]string](cx, nil, nil)}
		p.list = kit.NewResource(cx, v.Session, v.ZoneID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]HealthCheck, error) {
			return p.client.HealthChecks(ctx, v.ZoneID)
		})
		return kit.Single(cx, p.page(cx))
	})
}

func (p *health) page(cx *core.Scope) kit.Page {
	dash := kit.DashHealth.In(p.AccountID, p.ZoneName)
	actions := []core.Node{kit.Refresh(cx, p.list.Loading, p.list.Refetch), kit.DashboardMenu(cx, dash)}
	empty := kit.Blank{Icon: lucide.HeartPulse, Title: locales.NoChecks(cx), TestID: "empty"}
	if p.Free {
		empty.Title = locales.ChecksPaid(cx)
	} else {
		actions = append(actions, kit.New(ui.Button{Text: locales.AddCheck(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() {
			h := newCheck
			h.HTTP.Host = p.ZoneName
			p.edit(h)
		}}))
	}
	return kit.Page{Title: locales.HealthChecks(cx), TestID: "health", Back: p.Back, Actions: actions, Body: core.Group{
		kit.Async[[]HealthCheck]{Resource: p.list, IsEmpty: func(l []HealthCheck) bool { return len(l) == 0 }, Empty: empty, Then: p.table}, p.form(cx), p.confirm}}
}

func (p *health) table(cx *core.Scope, get func() []HealthCheck) core.Node {
	return kit.Table[HealthCheck]{TestID: "check", Label: locales.HealthChecks(cx), Rows: get, Key: func(h HealthCheck) string { return h.ID }, OnOpen: p.edit, Columns: []kit.Column[HealthCheck]{
		{Title: locales.CheckName(cx), Flex: 2, Text: func(h HealthCheck) string { return h.Name }},
		{Title: locales.CheckAddress(cx), Flex: 3, Mono: true, Text: func(h HealthCheck) string { return h.target() }},
		{Title: locales.CheckInterval(cx), Width: 140, Wide: true, Text: func(h HealthCheck) string { return locales.EverySeconds(cx, h.Interval) }},
		{Title: locales.Status(cx), Width: 110, Trailing: true, Text: func(h HealthCheck) string { return healthText(cx, h) }, Cell: func(cx *core.Scope, row func() HealthCheck) core.Node {
			return ui.Badge{TextFunc: func() string { return healthText(cx, row()) }, VariantFunc: func() ui.BadgeVariant { return healthBadge(row()) }}
		}},
	}}
}

// target is what the check asks, as an address.
func (h HealthCheck) target() string {
	at := strings.ToLower(h.Type) + "://" + h.Address
	if strings.Contains(h.Address, ":") && !strings.HasPrefix(h.Address, "[") {
		at = strings.ToLower(h.Type) + "://[" + h.Address + "]"
	}
	if h.Port > 0 {
		at += ":" + strconv.Itoa(h.Port)
	}
	return at + h.HTTP.Path
}

func healthText(cx *core.Scope, h HealthCheck) string {
	switch {
	case h.Suspended || h.Status == Suspended:
		return locales.CheckPaused(cx)
	case h.Status == Healthy:
		return locales.CheckHealthy(cx)
	case h.Status == Unhealthy:
		return locales.CheckUnhealthy(cx)
	}
	// So is a check until its first answer.
	return locales.Unknown(cx)
}

func healthBadge(h HealthCheck) ui.BadgeVariant {
	switch {
	case h.Suspended:
	case h.Status == Healthy:
		return ui.BadgeSuccess
	case h.Status == Unhealthy:
		return ui.BadgeDanger
	}
	return ui.BadgeNeutral
}

// edit opens the dialog on h, a new check when it has no ID.
func (p *health) edit(h HealthCheck) {
	p.editing.Set(h)
	port := ""
	if h.Port > 0 {
		port = strconv.Itoa(h.Port)
	}
	for field, text := range map[*core.Signal[string]]string{p.name: h.Name, p.note: h.Description, p.address: h.Address, p.typ: h.Type, p.port: port, p.method: h.HTTP.Method, p.path: h.HTTP.Path, p.host: h.HTTP.Host, p.body: h.HTTP.Body,
		p.interval: strconv.Itoa(h.Interval), p.timeout: strconv.Itoa(h.Timeout), p.retries: strconv.Itoa(h.Retries), p.fails: strconv.Itoa(h.Fails), p.successes: strconv.Itoa(h.Successes)} {
		field.Set(text)
	}
	if h.Type == CheckTCP {
		// What the dialog asks once the type is another.
		p.method.Set(newCheck.HTTP.Method)
		p.path.Set(newCheck.HTTP.Path)
		p.host.Set(p.ZoneName)
		h.HTTP.Codes = newCheck.HTTP.Codes
	}
	p.running.Set(!h.Suspended)
	p.redirects.Set(h.HTTP.Redirects)
	p.anyCertificate.Set(h.HTTP.AnyCertificate)
	p.codes.Set(h.HTTP.Codes)
	p.regions.Set(h.Regions)
	p.open.Set(true)
}

// cleanCodes are statuses as Cloudflare writes them, each once.
func cleanCodes(tags, _ []string) []string {
	var list []string
	for _, tag := range tags {
		for _, code := range strings.FieldsFunc(strings.ToLower(input.Narrow(tag)), func(r rune) bool { return r == ',' || r == '、' || r == ' ' }) {
			if !slices.Contains(list, code) {
				list = append(list, code)
			}
		}
	}
	return list
}

// goodCode reports whether c is a status, or a first digit for all that start with it.
func goodCode(c string) bool {
	if len(c) != 3 || c[0] < '1' || c[0] > '5' {
		return false
	}
	return c[1:] == "xx" || c[1] >= '0' && c[1] <= '9' && c[2] >= '0' && c[2] <= '9'
}

func goodCheckName(name string) bool {
	return name != "" && !strings.ContainsFunc(name, func(c rune) bool {
		return c != '-' && c != '_' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z')
	})
}

// read is the check the dialog holds, with what it does not show as in old; ok is false while something of it cannot be sent.
func (p *health) read(old HealthCheck) (h HealthCheck, ok bool) {
	h, ok = old, true
	number := func(field *core.Signal[string], least, most int) int {
		n, whole := input.Number(field.Get())
		ok = ok && whole && n >= least && n <= most
		return n
	}
	h.Name, h.Description, h.Address, h.Type = strings.TrimSpace(p.name.Get()), strings.TrimSpace(p.note.Get()), strings.TrimSpace(input.ASCII(input.Narrow(p.address.Get()))), p.typ.Get()
	h.Port = 0
	if strings.TrimSpace(p.port.Get()) != "" {
		h.Port = number(p.port, 1, 65535)
	}
	h.Interval, h.Timeout, h.Retries = number(p.interval, 1, 3600), number(p.timeout, 1, 3600), number(p.retries, 0, 100)
	h.Fails, h.Successes = number(p.fails, 1, 100), number(p.successes, 1, 100)
	h.Suspended, h.Regions = !p.running.Get(), p.regions.Get()
	h.HTTP = HTTPCheck{}
	if h.Type != CheckTCP {
		h.HTTP = HTTPCheck{Method: p.method.Get(), Path: strings.TrimSpace(p.path.Get()), Host: strings.TrimSpace(p.host.Get()), Codes: p.codes.Get(), Body: p.body.Get(), Redirects: p.redirects.Get(), AnyCertificate: p.anyCertificate.Get()}
		ok = ok && strings.HasPrefix(h.HTTP.Path, "/") && !slices.ContainsFunc(h.HTTP.Codes, func(c string) bool { return !goodCode(c) })
	}
	return h, ok && goodCheckName(h.Name) && h.Address != "" && !strings.ContainsAny(h.Address, "/ ")
}

func (p *health) form(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := p.editing.Get()
		title := locales.AddCheck(cx)
		if old.ID != "" {
			title = locales.EditCheck(cx)
		}
		full := core.Style{Width: core.Pct(100)}
		overHTTP := func() bool { return p.typ.Get() != CheckTCP }
		number := func(label string, value *core.Signal[string], id string) core.Node {
			return core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(120), MinWidth: core.Pt(0)}, Children: []core.Node{kit.TextField(label, value, ui.Input{KeyboardType: core.KeyboardNumber, TestID: id})}}
		}
		numbers := func(fields ...core.Node) core.Node {
			return core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 12, AlignItems: core.AlignEnd}, Children: fields}
		}
		toggle := func(label string, value *core.Signal[bool], id string) core.Node {
			return core.HStack(core.Style{Gap: 12, JustifyContent: core.JustifySpaceBetween}, core.Text{Content: label, Style: ui.TypeBody.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}, ui.Switch{Label: label, Checked: value.Get, OnChange: value.Set, TestID: id})
		}
		types := []ui.Option[string]{{Value: CheckHTTPS, Label: CheckHTTPS}, {Value: CheckHTTP, Label: CheckHTTP}, {Value: CheckTCP, Label: CheckTCP}}
		fields := []core.Node{}
		if old.ID != "" {
			fields = append(fields, core.VStack(core.Style{Gap: 6}, ui.Badge{Text: healthText(cx, old), Variant: healthBadge(old), TestID: "check-status", Style: core.Style{AlignSelf: core.AlignStart}},
				core.Show{When: func() bool { return old.Failure != "" && old.Status == Unhealthy && !old.Suspended }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: old.Failure, Selectable: core.SelectableOn, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "check-failure"}
				}}))
		}
		fields = append(fields,
			toggle(locales.CheckRuns(cx), p.running, "check-runs"),
			kit.Field{Label: locales.CheckName(cx), Rule: locales.CheckNameRule(cx), Invalid: func() bool { n := strings.TrimSpace(p.name.Get()); return n != "" && !goodCheckName(n) },
				Control: ui.Input{Label: locales.CheckName(cx), Value: p.name.Get, OnChange: p.name.Set, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "check-name"}},
			kit.TextField(locales.CheckNote(cx), p.note, ui.Input{TestID: "check-note"}),
			kit.Field{Label: locales.CheckType(cx), Control: ui.Select[string]{Options: types, Value: p.typ.Get, Label: locales.CheckType(cx), Style: full, TestID: "check-type", OnChange: func(typ string) {
				// Cloudflare names the port of every check: the usual one goes with the protocol, or an HTTP check would ask at 443.
				if n, ok := input.Number(p.port.GetUntracked()); ok && n == usualPort(p.typ.GetUntracked()) {
					p.port.Set("")
				}
				p.typ.Set(typ)
			}}},
			kit.TextField(locales.CheckAddress(cx), p.address, ui.Input{Placeholder: "origin.example.com", TestID: "check-address"}),
			kit.TextField(locales.CheckPort(cx), p.port, ui.Input{Placeholder: locales.CheckPortUsual(cx), KeyboardType: core.KeyboardNumber, TestID: "check-port"}),
			core.Show{When: overHTTP, Then: func(cx *core.Scope) core.Node {
				methods := []ui.Option[string]{{Value: "GET", Label: "GET"}, {Value: "HEAD", Label: "HEAD"}}
				return core.VStack(core.Style{Gap: 12},
					kit.Field{Label: locales.CheckMethod(cx), Control: ui.Select[string]{Options: methods, Value: p.method.Get, OnChange: p.method.Set, Label: locales.CheckMethod(cx), Style: full, TestID: "check-method"}},
					kit.TextField(locales.CheckPath(cx), p.path, ui.Input{Placeholder: "/", TestID: "check-path"}),
					kit.TextField(locales.CheckHost(cx), p.host, ui.Input{TestID: "check-host"}),
					kit.Field{Label: locales.CheckCodes(cx), Rule: locales.CheckCodesRule(cx), Invalid: func() bool {
						return slices.ContainsFunc(p.codes.Entered(), func(c string) bool { return !goodCode(c) })
					},
						Control: p.codes.Input(ui.TagInput{Placeholder: "2xx", Label: locales.CheckCodes(cx), Style: full, TestID: "check-codes", RemoveLabel: func(c string) string { return locales.RemoveCode(cx, c) }})},
					kit.TextField(locales.CheckBody(cx), p.body, ui.Input{TestID: "check-body"}),
					toggle(locales.CheckRedirects(cx), p.redirects, "check-redirects"),
					core.Show{When: func() bool { return p.typ.Get() == CheckHTTPS }, Then: func(cx *core.Scope) core.Node {
						return toggle(locales.CheckAnyCertificate(cx), p.anyCertificate, "check-any-certificate")
					}})
			}},
			numbers(number(locales.CheckIntervalSeconds(cx), p.interval, "check-interval"), number(locales.CheckTimeoutSeconds(cx), p.timeout, "check-timeout"), number(locales.CheckRetries(cx), p.retries, "check-retries")),
			numbers(number(locales.CheckFails(cx), p.fails, "check-fails"), number(locales.CheckSuccesses(cx), p.successes, "check-successes")),
			p.places(cx),
		)
		var saved HealthCheck
		f := kit.Form{Open: p.open, Title: title, TestID: "check-form", Reload: p.list.Refetch, Valid: func() bool { _, ok := p.read(old); return ok }, Submit: func() func(ctx context.Context) error {
			send := p.submit(old)
			return func(ctx context.Context) (err error) { saved, err = send(ctx); return err }
		},
			Unsaved: func() bool { next, _ := p.read(old); return !next.same(old) },
			Done: func() {
				kit.Notify(p.cx, locales.CheckSaved(p.cx))
				kit.Put(p.cx, p.list, saved, func(h HealthCheck) string { return h.ID })
				p.list.Refetch()
			},
			Fields: []core.Node{core.Scroll{TestID: "check-fields", Style: core.Style{FlexShrink: core.Shrink(1), Margin: core.All(-2)}, Children: []core.Node{core.VStack(core.Style{Gap: 12, Padding: core.All(2)}, fields...)}}}}
		if old.ID != "" {
			f.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "check-delete", OnPress: func() {
				p.open.Set(false)
				p.confirm.Ask(locales.DeleteCheckTitle(p.cx, old.Name), locales.DeleteCheckText(p.cx), kit.DeleteLabel(p.cx),
					func(ctx context.Context) error { return p.client.DeleteHealthCheck(ctx, p.ZoneID, old.ID) },
					func() {
						kit.Notify(p.cx, locales.CheckDeleted(p.cx))
						p.list.Refetch()
					})
			}}
		}
		return f
	})
}

// places are the regions to check from.
func (p *health) places(cx *core.Scope) core.Node {
	names := map[string]string{"WNAM": locales.RegionWnam(cx), "ENAM": locales.RegionEnam(cx), "NSAM": locales.RegionNsam(cx), "SSAM": locales.RegionSsam(cx), "WEU": locales.RegionWeu(cx), "EEU": locales.RegionEeu(cx), "NAF": locales.RegionNaf(cx), "SAF": locales.RegionSaf(cx),
		"ME": locales.RegionMe(cx), "IN": locales.RegionIn(cx), "SEAS": locales.RegionSeas(cx), "NEAS": locales.RegionNeas(cx), "OC": locales.RegionOc(cx), AllRegions: locales.RegionAll(cx)}
	boxes := make([]core.Node, len(CheckRegions))
	for i, id := range CheckRegions {
		boxes[i] = ui.Checkbox{Text: names[id], Checked: func() bool { return slices.Contains(p.regions.Get(), id) }, TestID: "region-" + id, Style: core.Style{FlexBasis: core.Pt(150), FlexGrow: 1}, OnChange: func(on bool) {
			list := slices.DeleteFunc(slices.Clone(p.regions.GetUntracked()), func(r string) bool { return r == id })
			if on {
				list = append(list, id)
			}
			p.regions.Set(list)
		}}
	}
	return kit.Field{Label: locales.CheckRegions(cx), Control: core.View{Role: core.RoleGroup, Label: locales.CheckRegions(cx), Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8}, Children: boxes}}
}

// submit reads the dialog into the request that saves it.
func (p *health) submit(old HealthCheck) func(ctx context.Context) (HealthCheck, error) {
	var next HealthCheck
	p.cx.Untrack(func() { next, _ = p.read(old) })
	changed := errors.New(locales.CheckChanged(p.cx))
	return func(ctx context.Context) (HealthCheck, error) {
		if old.ID == "" {
			return p.client.CreateHealthCheck(ctx, p.ZoneID, next)
		}
		return p.client.UpdateHealthCheck(ctx, p.ZoneID, old.ID, func(now *HealthCheck) error {
			if !now.same(old) {
				return changed
			}
			*now = next
			return nil
		})
	}
}

// same reports whether h and o are set alike, whatever their servers do. The order of regions and codes means nothing.
func (h HealthCheck) same(o HealthCheck) bool {
	alike := func(a, b []string) bool {
		return len(a) == len(b) && !slices.ContainsFunc(a, func(v string) bool { return !slices.Contains(b, v) })
	}
	return h.Name == o.Name && h.Description == o.Description && h.Address == o.Address && h.Type == o.Type && h.Port == o.Port && h.Interval == o.Interval && h.Timeout == o.Timeout && h.Retries == o.Retries && h.Fails == o.Fails && h.Successes == o.Successes && h.Suspended == o.Suspended && alike(h.Regions, o.Regions) &&
		h.HTTP.Method == o.HTTP.Method && h.HTTP.Path == o.HTTP.Path && h.HTTP.Host == o.HTTP.Host && h.HTTP.Body == o.HTTP.Body && h.HTTP.Redirects == o.HTTP.Redirects && h.HTTP.AnyCertificate == o.HTTP.AnyCertificate && alike(h.HTTP.Codes, o.HTTP.Codes)
}
