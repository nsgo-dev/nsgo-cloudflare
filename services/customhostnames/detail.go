package customhostnames

import (
	"context"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/customhostnames/locales"
)

const (
	// preparing is how long after a hostname is added the page asks again for the records Cloudflare makes for it, and looks how often.
	preparing = 3 * time.Second
	looks     = 10
)

// detail is a hostname's page.
type detail struct {
	*page
	cx    *core.Scope
	id    string
	host  *core.Resource[Hostname]
	check *kit.Task
}

func newDetail(p *page, cx *core.Scope, h Hostname) *detail {
	d := &detail{page: p, cx: cx, id: h.ID, check: kit.NewTask(cx)}
	d.host = core.NewResourceWithValue(cx, h, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Hostname, error) {
		return p.client.Get(ctx, p.ZoneID, h.ID)
	})
	left := looks
	cx.Effect(func() {
		if d.host.Loading() || d.host.Err() != nil || !d.now().unprepared() || left == 0 {
			return
		}
		left--
		cx.AfterFunc(preparing, d.host.Refetch)
	})
	return d
}

func (d *detail) now() Hostname {
	h, _ := d.host.Get()
	return h
}

// unprepared reports whether Cloudflare has yet to say what the certificate waits for.
func (h Hostname) unprepared() bool {
	c := h.Certificate
	return c.Method != "" && !c.Uploaded && c.Status != StatusActive && len(c.Records)+len(c.Pages)+len(c.Emails)+len(c.Problems) == 0 && (c.Status == "" || c.Status == "initializing" || c.Status == "pending_validation")
}

// changed shows h, which Cloudflare answered a change with, here and in the list.
func (d *detail) changed(h Hostname) {
	kit.Settle(d.cx, d.host, h)
	d.list.Refetch()
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	edit := ui.Button{Text: locales.EditShort(cx), Variant: ui.ButtonSecondary, TestID: "edit", OnPress: func() { d.form.ask(core.Untracked(cx, d.now), d.changed) }}
	return kit.Page{TitleFunc: func() string { return d.now().Name }, TestID: "hostname-page", Back: func() { d.nav.Pop(1) },
		Body:    kit.Async[Hostname]{Resource: d.host, Then: func(cx *core.Scope, _ func() Hostname) core.Node { return d.sections(cx) }},
		Actions: []core.Node{kit.Refresh(cx, d.host.Loading, d.host.Refetch), d.menu(cx), edit}}.Screen(cx)
}

func (d *detail) menu(cx *core.Scope) core.Node {
	return kit.More(core.NewSignal(cx, false), locales.More(cx),
		kit.InDashboard(cx, kit.DashHostnames.In(d.AccountID, d.ZoneName)),
		ui.MenuItem{Text: locales.DeleteHostname(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() {
			name := core.Untracked(cx, d.now).Name
			d.confirm.AskTyped(name, locales.DeleteTitle(d.page.cx, name), locales.DeleteText(d.page.cx), kit.DeleteLabel(d.page.cx), func(ctx context.Context) error { return d.client.Delete(ctx, d.ZoneID, d.id) }, func() {
				kit.Notify(d.page.cx, locales.Deleted(d.page.cx))
				d.list.Refetch()
				d.quota.Refetch()
				d.nav.Remove(func(h Hostname) bool { return h.ID == d.id })
			})
		}})
}

func (d *detail) sections(cx *core.Scope) core.Node {
	return kit.Scroll(
		d.state(cx),
		core.Dynamic(func(cx *core.Scope) core.Node { return d.records(cx, d.now()) }),
		core.Dynamic(func(cx *core.Scope) core.Node { return d.settings(cx, d.now()) }),
	)
}

// state is how far the hostname and its certificate are, with what keeps them.
func (d *detail) state(cx *core.Scope) core.Node {
	problems := func(id string, get func() []string) core.Node {
		return core.Show{When: func() bool { return len(get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.Each(get, func(p string) string { return p }, func(cx *core.Scope, item func() string, _ func() int) core.Node {
				return core.Text{ContentFunc: item, Selectable: core.SelectableOn, TestID: id, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger})}
			})
		}}
	}
	return ui.FormSection{Title: locales.State(cx), Children: []core.Node{
		ui.FormRow{Title: locales.Hostname(cx), Control: badge("hostname-state", func() (string, ui.BadgeVariant) { return hostState(cx, d.now().Status) }), Below: problems("hostname-problem", func() []string {
			// It may go on naming what was wrong before.
			if d.now().Status == StatusActive {
				return nil
			}
			return d.now().Problems
		})},
		core.Show{When: func() bool { return d.now().Certificate.Status != "" }, Then: func(cx *core.Scope) core.Node {
			return ui.FormRow{Title: locales.Certificate(cx), Control: badge("certificate-state", func() (string, ui.BadgeVariant) { return certificateState(cx, d.now().Certificate.Status) }), Below: problems("certificate-problem", func() []string { return d.now().Certificate.Problems })}
		}},
		core.Show{When: func() bool { return !d.now().Ready() }, Then: func(cx *core.Scope) core.Node {
			return ui.FormRow{Title: locales.CheckAgain(cx), Variant: ui.FormRowAccent, Disabled: d.check.Busy, TestID: "check", OnPress: d.refreshNow}
		}},
	}}
}

func (d *detail) refreshNow() {
	var h Hostname
	d.check.Run(func(ctx context.Context) (err error) {
		h, err = d.client.Refresh(ctx, d.ZoneID, d.id)
		return err
	}, func() {
		kit.Notify(d.cx, locales.Checking(d.cx))
		d.changed(h)
	})
}

// line is a part of a record to copy. It stands under its title, since a phone has no room for a token beside it.
func line(cx *core.Scope, title, value string) core.Node {
	return ui.FormRow{Title: title, Control: kit.CopyButton(cx, title, func() string { return value }), Below: core.Text{Content: value, Selectable: core.SelectableOn, Style: ui.TypeBody.Merge(core.Style{FontFamily: ui.Mono, FontSize: 12, Color: core.ColorTextMuted})}}
}

func recordLines(cx *core.Scope, records []Record) []core.Node {
	var rows []core.Node
	for _, r := range records {
		rows = append(rows, line(cx, locales.RecordName(cx, r.Type), r.Name), line(cx, locales.RecordValue(cx, r.Type), r.Value))
	}
	return rows
}

func fileLines(cx *core.Scope, files []File) []core.Node {
	var rows []core.Node
	for _, f := range files {
		rows = append(rows, line(cx, locales.Url(cx), f.URL), line(cx, locales.FileText(cx), f.Body))
	}
	return rows
}

// records are what the hostname's owner adds: what leads it here, and what is still missing to show that it may.
func (d *detail) records(cx *core.Scope, h Hostname) core.Node {
	var sections []core.Node
	section := func(id, title string, rows []core.Node) {
		if len(rows) > 0 {
			sections = append(sections, ui.FormSection{Title: title, Children: rows, TestID: id})
		}
	}
	if f, ok := d.fallback.Get(); ok && d.fallback.Err() == nil && f.Origin != "" {
		section("point", locales.PointRecord(cx), recordLines(cx, []Record{{"CNAME", h.Name, f.Origin}}))
	}
	if h.Status != StatusActive {
		if h.Ownership.Name != "" {
			section("ownership", locales.Ownership(cx), recordLines(cx, []Record{h.Ownership}))
		}
		if h.Page.URL != "" {
			section("ownership-file", locales.OrPage(cx), fileLines(cx, []File{h.Page}))
		}
	}
	c := h.Certificate
	if c.Status != StatusActive {
		section("certificate-records", locales.ForCertificate(cx), recordLines(cx, c.Records))
		// Once it leads here Cloudflare serves the file itself.
		if h.Status != StatusActive {
			section("certificate-files", locales.ForCertificateEarly(cx), fileLines(cx, c.Pages))
		}
		var emails []core.Node
		for _, e := range c.Emails {
			emails = append(emails, ui.FormRow{Title: e})
		}
		section("certificate-emails", locales.Emailed(cx), emails)
		if h.unprepared() {
			sections = append(sections, core.Text{Content: locales.Preparing(cx), TestID: "preparing", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: core.Symmetric(core.Zero, 12)})})
		}
	}
	// A record that stands for good is of use when the certificate is renewed, too.
	if c.Method == ByTXT {
		section("delegation", locales.Delegation(cx), recordLines(cx, c.Delegation))
	}
	return core.VStack(core.Style{Gap: 16}, sections...)
}

func (d *detail) settings(cx *core.Scope, h Hostname) core.Node {
	row := func(title, value string) core.Node {
		return ui.FormRow{Title: title, Value: func() string { return value }}
	}
	c := h.Certificate
	origin := h.Origin
	if origin == "" {
		origin = locales.OriginHint(cx)
	}
	rows := []core.Node{ui.FormRow{Title: locales.Origin(cx), Detail: origin}}
	if c.Method != "" {
		version := locales.AsZone(cx)
		if c.MinTLS != "" {
			version = "TLS " + c.MinTLS
		}
		if !c.Uploaded {
			rows = append(rows, ui.FormRow{Title: locales.Validation(cx), Detail: methodText(cx, c.Method)})
		}
		rows = append(rows, row(locales.MinTls(cx), version))
	}
	if c.Wildcard {
		rows = append(rows, row(locales.Wildcard(cx), kit.OnOff(cx, true)))
	}
	if c.Authority != "" {
		rows = append(rows, row(locales.Authority(cx), authority(c.Authority)))
	}
	if !c.Expires.IsZero() {
		rows = append(rows, row(locales.Expires(cx), date(cx, c.Expires)))
	}
	rows = append(rows, row(locales.Added(cx), kit.Time(cx, h.Created)))
	return ui.FormSection{Title: locales.Settings(cx), Children: rows, TestID: "settings"}
}

// authority is who issued a certificate by name.
func authority(a string) string {
	switch a {
	case "google":
		return "Google Trust Services"
	case "lets_encrypt":
		return "Let's Encrypt"
	case "ssl_com":
		return "SSL.com"
	}
	return a
}
