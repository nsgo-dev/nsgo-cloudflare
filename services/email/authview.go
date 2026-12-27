package email

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/email/locales"
)

// authentication is the zone's SPF and DMARC records, and whether Cloudflare gets its DMARC reports.
type authentication struct {
	p         *page
	records   *core.Resource[Authentication]
	reports   *core.Resource[DMARCReports]
	switching *kit.Task

	// The forms, each with the record it began with.
	spfOpen, dmarcOpen         *core.Signal[bool]
	spfWas, dmarcWas           *core.Signal[TXT]
	servers, all               *core.Signal[string]
	policy, subdomains, copies *core.Signal[string]
}

func newAuthentication(p *page) *authentication {
	cx := p.cx
	a := &authentication{p: p, switching: kit.NewTask(cx), spfOpen: core.NewSignal(cx, false), dmarcOpen: core.NewSignal(cx, false), spfWas: core.NewSignal(cx, TXT{}), dmarcWas: core.NewSignal(cx, TXT{}),
		servers: core.NewSignal(cx, ""), all: core.NewSignal(cx, ""), policy: core.NewSignal(cx, ""), subdomains: core.NewSignal(cx, ""), copies: core.NewSignal(cx, "")}
	a.records = core.NewResource(cx, p.when(wantAuth), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Authentication, error) {
		return p.client.Authentication(ctx, p.ZoneID, p.ZoneName)
	})
	a.reports = core.NewResource(cx, p.when(wantAuth), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (DMARCReports, error) {
		return p.client.DMARCReports(ctx, p.ZoneID)
	})
	return a
}

func (a *authentication) loading() bool { return a.records.Loading() || a.reports.Loading() }

func (a *authentication) refetch() {
	a.records.Refetch()
	a.reports.Refetch()
}

func (a *authentication) view(cx *core.Scope) core.Node {
	inline := core.Style{Padding: core.Symmetric(core.Zero, core.Zero)}
	return kit.Scroll(
		kit.Async[Authentication]{Resource: a.records, Style: inline, Then: func(cx *core.Scope, get func() Authentication) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				now := get()
				return core.VStack(core.Style{Gap: 20}, a.spfSection(cx, now), a.dmarcSection(cx, now))
			})
		}},
		kit.Async[DMARCReports]{Resource: a.reports, Style: inline, Then: a.reportsSection})
}

func (a *authentication) dialogs() core.Node {
	return core.Group{core.Dynamic(a.spfForm), core.Dynamic(a.dmarcForm)}
}

var mono = core.Style{FontFamily: ui.Mono, FontSize: 12}

// recordNode is a record with what it says in words. name is what the form that opens from it is called.
func recordNode(cx *core.Scope, r TXT, says, name, id string, edit func()) core.Node {
	return ui.FormRow{Title: r.Name, TestID: id,
		Below: core.VStack(core.Style{Gap: 4}, core.Text{Content: r.Content, MaxLines: 6, Style: ui.TypeBody.Merge(mono).Merge(core.Style{Color: core.ColorTextMuted})}, core.Text{Content: says, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorText})}),
		Control: core.HStack(core.Style{Gap: 8}, kit.CopyButton(cx, "TXT "+r.Name, func() string { return r.Content }),
			ui.Button{Text: locales.Edit(cx), Label: name, Variant: ui.ButtonSecondary, Size: ui.SizeSmall, OnPress: edit, TestID: id + "-edit"})}
}

func addRow(title, id string, add func()) core.Node {
	return ui.FormRow{Title: title, Variant: ui.FormRowAccent, OnPress: add, TestID: id}
}

func (a *authentication) spfSection(cx *core.Scope, now Authentication) core.Node {
	section := ui.FormSection{Title: "SPF", TestID: "spf"}
	for _, r := range now.SPF {
		section.Children = append(section.Children,
			recordNode(cx, r, locales.Says(cx, locales.OtherServers(cx), allText(cx, ParseSPF(r.Content).All)), locales.EditSpf(cx), "spf-record", func() { a.editSPF(r) }), a.checkRows(cx, r))
	}
	switch len(now.SPF) {
	case 0:
		section.Children = append(section.Children, addRow(locales.AddSpf(cx), "spf-add", func() { a.editSPF(TXT{Name: now.Name}) }))
	case 1:
	default:
		section.Footer = locales.OneSpf(cx)
	}
	return section
}

// checkRows is what Cloudflare finds in an SPF record.
func (a *authentication) checkRows(cx *core.Scope, r TXT) core.Node {
	found := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (SPFCheck, error) {
		return a.p.client.CheckSPF(ctx, a.p.ZoneID, r.ID)
	})
	check := func() SPFCheck { c, _ := found.Get(); return c }
	failed := func() bool { return found.State() == core.ResourceErrored }
	text := func() string {
		switch _, ok := found.Get(); {
		case failed():
			return locales.NotChecked(cx)
		case !ok:
			return locales.Checking(cx)
		}
		return locales.LookupsOf(cx, kit.Count(cx, float64(check().Lookups)), kit.Count(cx, MaxLookups))
	}
	return core.Group{
		ui.FormRow{Title: locales.Lookups(cx), TestID: "spf-check", DetailFunc: func() string {
			if failed() {
				return kit.Explain(cx, found.Err())
			}
			return ""
		}, Control: badge("spf-lookups", text, func() ui.BadgeVariant {
			switch _, ok := found.Get(); {
			case failed() || !ok:
				return ui.BadgeNeutral
			case check().Fine():
				return ui.BadgeSuccess
			}
			return ui.BadgeWarn
		})},
		core.Each(func() []SPFProblem {
			if failed() {
				return nil
			}
			return check().Problems
		}, func(p SPFProblem) SPFProblem { return p }, func(cx *core.Scope, item func() SPFProblem, _ func() int) core.Node {
			return ui.FormRow{TitleFunc: func() string { return problemText(cx, item()) }, DetailFunc: func() string { return item().Domain }, TestID: "spf-problem"}
		})}
}

// problemText says what is wrong with an SPF record, in Cloudflare's words where this package has none.
func problemText(cx *core.Scope, p SPFProblem) string {
	switch p.Code {
	case SPFLookupFailed:
		return locales.SpfLookupFailed(cx)
	case SPFNotFound:
		return locales.SpfNotFound(cx)
	case SPFInvalid:
		return locales.SpfInvalid(cx)
	case SPFInvalidDomain:
		return locales.SpfInvalidDomain(cx)
	case SPFLoop:
		return locales.SpfLoop(cx)
	case SPFInvalidMechanism:
		return locales.SpfInvalidEntry(cx)
	case SPFTooLarge:
		return locales.SpfTooLarge(cx)
	case SPFTooManyLookups:
		return locales.SpfTooMany(cx, kit.Count(cx, MaxLookups))
	}
	if p.Message != "" {
		return p.Message
	}
	return p.Code
}

func allText(cx *core.Scope, all string) string {
	switch all {
	case AllFail:
		return locales.AllFail(cx)
	case AllSoftFail:
		return locales.AllSoft(cx)
	case AllNeutral:
		return locales.AllNeutral(cx)
	case AllPass:
		return locales.AllPass(cx)
	}
	return locales.AllUnsaid(cx)
}

func policyText(cx *core.Scope, policy string) string {
	switch policy {
	case PolicyNone, "":
		return locales.PolicyNone(cx)
	case PolicyQuarantine:
		return locales.PolicyQuarantine(cx)
	case PolicyReject:
		return locales.PolicyReject(cx)
	}
	return policy
}

func (a *authentication) dmarcSection(cx *core.Scope, now Authentication) core.Node {
	section := ui.FormSection{Title: "DMARC", TestID: "dmarc"}
	for _, r := range now.DMARC {
		section.Children = append(section.Children, recordNode(cx, r, locales.Says(cx, locales.FailingMail(cx), policyText(cx, ParseDMARC(r.Content).Policy)), locales.EditDmarc(cx), "dmarc-record", func() { a.editDMARC(r) }))
	}
	switch {
	case now.Alias != "":
		section.Children = append(section.Children, ui.FormRow{Title: "CNAME _dmarc." + now.Name, Detail: now.Alias, TestID: "dmarc-alias"})
		section.Footer = locales.AliasText(cx)
	case len(now.DMARC) == 0:
		section.Children = append(section.Children, addRow(locales.AddDmarc(cx), "dmarc-add", func() { a.editDMARC(TXT{Name: "_dmarc." + now.Name}) }))
	case len(now.DMARC) > 1:
		section.Footer = locales.OneDmarc(cx)
	}
	return section
}

// reportsText is what keeps the DMARC reports from coming, in Cloudflare's word where this package has none.
func reportsText(cx *core.Scope, r DMARCReports) string {
	if !r.Enabled {
		return ""
	}
	switch r.Status {
	case ReportsNoRecord:
		return locales.ReportsNoRecord(cx)
	case ReportsManyRecords:
		return locales.OneDmarc(cx)
	case ReportsNoAddress:
		return locales.ReportsNoAddress(cx)
	case ReportsAlias:
		return locales.ReportsAlias(cx)
	case ReportsNotAuthorized:
		return locales.ReportsNotAuthorized(cx)
	}
	return r.Status
}

func (a *authentication) reportsSection(cx *core.Scope, get func() DMARCReports) core.Node {
	return ui.FormSection{Title: locales.DmarcReports(cx), TestID: "reports-section", Children: []core.Node{
		ui.FormRow{Title: locales.ToCloudflare(cx), DetailFunc: func() string { return reportsText(cx, get()) }, TestID: "reports-row",
			Control: ui.Switch{Label: locales.ToCloudflare(cx), Checked: func() bool { return get().Enabled }, Disabled: a.switching.Busy, TestID: "reports", OnChange: func(on bool) {
				if on {
					a.reportsOn()
				} else {
					a.reportsOff()
				}
			}}},
		// Turning them on again is what puts the address there, but not into a record at another name.
		core.Show{When: func() bool {
			r := get()
			at, _ := a.records.Get()
			return r.Enabled && at.Alias == "" && (r.Status == ReportsNoRecord || r.Status == ReportsNoAddress)
		}, Then: func(cx *core.Scope) core.Node {
			return addRow(locales.AddCloudflare(cx), "reports-add", a.reportsOn)
		}}}}
}

func (a *authentication) setReports(on bool, now *DMARCReports) func(ctx context.Context) error {
	return func(ctx context.Context) (err error) {
		*now, err = a.p.client.SetDMARCReports(ctx, a.p.ZoneID, on)
		return err
	}
}

// reportsOn asks first, for it changes the DMARC record.
func (a *authentication) reportsOn() {
	cx := a.p.cx
	var now DMARCReports
	a.p.confirm.AskPlain(locales.ReportsTitle(cx), locales.ReportsText(cx, core.Untracked(cx, a.p.domain)), locales.TurnOn(cx), a.setReports(true, &now), func() { a.reportsSet(now, locales.ReportsOn(cx)) })
}

func (a *authentication) reportsOff() {
	var now DMARCReports
	a.switching.Run(a.setReports(false, &now), func() { a.reportsSet(now, locales.ReportsOff(a.p.cx)) })
}

func (a *authentication) reportsSet(now DMARCReports, done string) {
	kit.Notify(a.p.cx, done)
	a.reports.Mutate(now)
	a.refetch()
}

// save is the request that puts content in the place of the record was, and what it is then into saved.
func (a *authentication) save(was TXT, content string, saved *TXT) func(ctx context.Context) error {
	changed := locales.RecordChanged(a.p.cx)
	return func(ctx context.Context) (err error) {
		*saved, err = a.p.client.saveAuthentication(ctx, a.p.ZoneID, was, content)
		if errors.Is(err, ErrChanged) {
			return errors.New(changed)
		}
		return err
	}
}

func (a *authentication) saved(r TXT) {
	kit.Notify(a.p.cx, locales.RecordSaved(a.p.cx))
	// Until the records are loaded again, a form that opens starts from this one, and nothing offers to add it once more.
	now := core.Untracked(a.p.cx, func() Authentication { now, _ := a.records.Get(); return now })
	list := &now.SPF
	if isDMARC(r.Content) {
		list = &now.DMARC
	}
	*list = append(slices.DeleteFunc(slices.Clone(*list), func(o TXT) bool { return o.ID == r.ID }), r)
	a.records.Mutate(now)
	a.refetch()
	// The settings compare the zone's SPF record too.
	a.p.settings.Refetch()
	if strings.Contains(a.p.wanted.GetUntracked(), wantDNS) {
		a.p.dns.Refetch()
	}
}

// preview is the text of the record that a form makes, while it makes one.
func preview(cx *core.Scope, id string, content func() (string, bool)) core.Node {
	return core.Show{When: func() bool { _, ok := content(); return ok }, Then: func(cx *core.Scope) core.Node {
		return kit.Field{Label: locales.Record(cx), Control: core.Text{ContentFunc: func() string { c, _ := content(); return c }, TestID: id, Style: ui.TypeBody.Merge(mono)}}
	}}
}

// lines is a field of one thing on each line, for as many as there are.
func lines(label, rule, placeholder, id string, value *core.Signal[string], valid func() bool) core.Node {
	f := kit.TextField(label, value, ui.Input{Multiline: true, Placeholder: placeholder, Style: mono.Merge(core.Style{Height: core.Pt(96)}), TestID: id, Invalid: func() bool { return !valid() }})
	f.Rule = rule
	return f
}

func choice(label, id string, value *core.Signal[string], options []ui.Option[string]) core.Node {
	return kit.Field{Label: label, Control: ui.Select[string]{Options: options, Value: value.Get, OnChange: value.Set, Label: label, Style: core.Style{Width: core.Pct(100)}, TestID: id}}
}

// spfOf is what the form for the record r begins with.
func spfOf(r TXT) SPF {
	if r.ID == "" {
		return SPF{All: AllSoftFail}
	}
	return ParseSPF(r.Content)
}

func (a *authentication) editSPF(r TXT) {
	s := spfOf(r)
	a.spfWas.Set(r)
	a.servers.Set(strings.Join(s.Terms, "\n"))
	a.all.Set(s.All)
	a.spfOpen.Set(true)
}

func (a *authentication) spfForm(cx *core.Scope) core.Node {
	was := a.spfWas.Get()
	old := spfOf(was)
	content := func() (string, bool) {
		s := SPF{All: a.all.Get(), After: old.After}
		for _, typed := range strings.Fields(input.Narrow(a.servers.Get())) {
			t, ok := term(typed)
			if !ok {
				return "", false
			}
			if !slices.ContainsFunc(s.Terms, func(o string) bool { return strings.EqualFold(o, t) }) {
				s.Terms = append(s.Terms, t)
			}
		}
		return s.String(), true
	}
	valid := func() bool { _, ok := content(); return ok }
	title := locales.EditSpf(cx)
	if was.ID == "" {
		title = locales.AddSpf(cx)
	}
	options := []ui.Option[string]{}
	for _, all := range []string{AllFail, AllSoftFail, AllNeutral, AllPass} {
		options = append(options, ui.Option[string]{Value: all, Label: allText(cx, all)})
	}
	if old.All == "" {
		options = append(options, ui.Option[string]{Label: allText(cx, "")})
	}
	return a.form(kit.Form{Open: a.spfOpen, Title: title, TestID: "spf-form", Fields: []core.Node{
		lines(locales.Servers(cx), locales.ServersRule(cx), "include:_spf.example.net\n192.0.2.0/24", "spf-servers", a.servers, valid),
		choice(locales.OtherServers(cx), "spf-all", a.all, options),
		preview(cx, "spf-preview", content)}}, was, old.String(), content)
}

// form is f for the record was, whose fields began as the text before.
func (a *authentication) form(f kit.Form, was TXT, before string, content func() (string, bool)) kit.Form {
	f.Valid = func() bool { now, ok := content(); return ok && (was.ID == "" || now != before) }
	f.Unsaved = func() bool { now, ok := content(); return !ok || now != before }
	f.Reload = a.refetch
	var saved TXT
	f.Submit = func() func(ctx context.Context) error {
		text := core.Untracked(a.p.cx, func() string { text, _ := content(); return text })
		return a.save(was, text, &saved)
	}
	f.Done = func() { a.saved(saved) }
	return f
}

// dmarcOf is what the form for the record r begins with. Receivers take a record without a policy for one that asks for nothing.
func dmarcOf(r TXT) DMARC {
	d := ParseDMARC(r.Content)
	if d.Policy == "" {
		d.Policy = PolicyNone
	}
	return d
}

func (a *authentication) editDMARC(r TXT) {
	d := dmarcOf(r)
	addresses := slices.Clone(d.Reports)
	for i, uri := range addresses {
		if len(uri) > len(mailto) && strings.EqualFold(uri[:len(mailto)], mailto) {
			addresses[i] = uri[len(mailto):]
		}
	}
	a.dmarcWas.Set(r)
	a.policy.Set(d.Policy)
	a.subdomains.Set(d.Subdomains)
	a.copies.Set(strings.Join(addresses, "\n"))
	a.dmarcOpen.Set(true)
}

const mailto = "mailto:"

// reportURI is where reports go for what someone typed, an email address or a whole URI. host is the address's domain.
func reportURI(typed string) (uri, host string, ok bool) {
	address := typed
	if len(typed) > len(mailto) && strings.EqualFold(typed[:len(mailto)], mailto) {
		address = typed[len(mailto):]
	} else if strings.Contains(typed, "://") {
		return typed, "", !strings.Contains(typed, ";")
	}
	// A size limit may follow, as in "dmarc@example.com!10m".
	address, size, limited := strings.Cut(address, "!")
	name, host, _ := strings.Cut(address, "@")
	host = input.ASCII(host)
	uri = mailto + name + "@" + host
	if limited {
		uri += "!" + size
	}
	return uri, host, isAddress(address) && !strings.ContainsAny(uri[len(mailto):], ";:")
}

func (a *authentication) dmarcForm(cx *core.Scope) core.Node {
	was := a.dmarcWas.Get()
	old := dmarcOf(was)
	zone := strings.TrimPrefix(was.Name, "_dmarc.")
	// typed are the addresses that get the reports, and those of other domains, which have to agree.
	typed := func() (uris, others []string, ok bool) {
		for _, t := range strings.FieldsFunc(input.Narrow(a.copies.Get()), func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' || r == '\t' }) {
			uri, host, ok := reportURI(t)
			if !ok {
				return nil, nil, false
			}
			if !slices.Contains(uris, uri) {
				uris = append(uris, uri)
			}
			if host != "" && !ofZone(host, zone) && !ofZone(host, "cloudflare.net") && !slices.Contains(others, host) {
				others = append(others, host)
			}
		}
		return uris, others, true
	}
	valid := func() bool { _, _, ok := typed(); return ok }
	content := func() (string, bool) {
		uris, _, ok := typed()
		return DMARC{Policy: a.policy.Get(), Subdomains: a.subdomains.Get(), Reports: uris, Others: old.Others}.String(), ok
	}
	title := locales.EditDmarc(cx)
	if was.ID == "" {
		title = locales.AddDmarc(cx)
	}
	// options are the policies, with one that receivers do not know when the record has it.
	options := func(now string, more ...ui.Option[string]) []ui.Option[string] {
		for _, p := range []string{PolicyNone, PolicyQuarantine, PolicyReject} {
			more = append(more, ui.Option[string]{Value: p, Label: policyText(cx, p)})
		}
		if !slices.ContainsFunc(more, func(o ui.Option[string]) bool { return o.Value == now }) && now != "" {
			more = append(more, ui.Option[string]{Value: now, Label: now})
		}
		return more
	}
	elsewhere := func() []string { _, others, _ := typed(); return others }
	return a.form(kit.Form{Open: a.dmarcOpen, Title: title, TestID: "dmarc-form", Fields: []core.Node{
		choice(locales.FailingMail(cx), "dmarc-policy", a.policy, options(old.Policy)),
		choice(locales.OnSubdomains(cx), "dmarc-subdomains", a.subdomains, options(old.Subdomains, ui.Option[string]{Label: locales.SamePolicy(cx)})),
		core.VStack(core.Style{Gap: 6}, lines(locales.ReportsTo(cx), locales.ReportsRule(cx), "dmarc@"+zone, "dmarc-reports", a.copies, valid),
			core.Show{When: func() bool { return len(elsewhere()) > 0 }, Then: func(cx *core.Scope) core.Node {
				return caption("dmarc-elsewhere", func() string { return locales.ReportsElsewhere(cx, strings.Join(elsewhere(), ", ")) })
			}}),
		preview(cx, "dmarc-preview", content)}}, was, old.String(), content)
}

// ofZone reports whether host is the domain zone or under it.
func ofZone(host, zone string) bool {
	host, zone = strings.ToLower(host), strings.ToLower(zone)
	return host == zone || strings.HasSuffix(host, "."+zone)
}
