package email

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/email/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// typing is how long the search waits for another key before it asks.
const typing = 300 * time.Millisecond

// sending is the domains the zone sends mail from, and the addresses the account does not send to.
type sending struct {
	p       *page
	domains *core.Resource[[]SendingDomain]
	// shown is the domain whose dialog info opens.
	info  *core.Signal[bool]
	shown *core.Signal[SendingDomain]

	adding *core.Signal[bool]
	name   *core.Signal[string]

	// The test message, and what became of it.
	writing, told            *core.Signal[bool]
	from, to, subject, words *core.Signal[string]
	sent                     *core.Signal[letter]

	// query is the search as typed, and search the part of it that can be asked for.
	query, search *core.Signal[string]
	suppressed    *core.Resource[SuppressionPage]
	more          *kit.Task
	reading       *core.Signal[bool]
	entry         *core.Signal[Suppression]
}

// letter is a test message that was sent.
type letter struct {
	Outgoing
	result Sent
}

func newSending(p *page) *sending {
	cx := p.cx
	s := &sending{p: p, info: core.NewSignal(cx, false), shown: core.NewSignal(cx, SendingDomain{}), adding: core.NewSignal(cx, false), name: core.NewSignal(cx, ""),
		writing: core.NewSignal(cx, false), told: core.NewSignal(cx, false), from: core.NewSignal(cx, ""), to: core.NewSignal(cx, ""), subject: core.NewSignal(cx, ""), words: core.NewSignal(cx, ""), sent: core.NewSignalFunc(cx, letter{}, nil),
		query: core.NewSignal(cx, ""), search: core.NewSignal(cx, ""), more: kit.NewTask(cx), reading: core.NewSignal(cx, false), entry: core.NewSignal(cx, Suppression{})}
	wanted := p.when(wantSending)
	s.domains = kit.NewResource(cx, p.Session, p.ZoneID, wanted, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]SendingDomain, error) {
		return p.client.SendingDomains(ctx, p.ZoneID)
	})
	s.suppressed = core.NewResource(cx, func() (string, bool) { _, ok := wanted(); return s.search.Get(), ok }, func(ctx context.Context, search string, _ core.ResourceInfo) (SuppressionPage, error) {
		return p.client.Suppressions(ctx, p.AccountID, search, "")
	})
	stop := func() bool { return false }
	cx.Effect(func() {
		q, ok := askable(s.query.Get())
		stop()
		if ok {
			stop = cx.AfterFunc(typing, func() { s.search.Set(q) })
		}
	})
	return s
}

// askable is what Cloudflare can search for: a whole address, or the name of one at every domain. An address on its way is neither.
func askable(typed string) (search string, ok bool) {
	q := strings.TrimSpace(input.Narrow(typed))
	name, host, at := strings.Cut(q, "@")
	switch {
	case q == "":
		return "", true
	case !at:
		return name + "@", true
	}
	return q, host == "" || isAddress(q)
}

func (s *sending) loading() bool { return s.domains.Loading() || s.suppressed.Loading() }

func (s *sending) refetch() {
	s.domains.Refetch()
	s.suppressed.Refetch()
}

func (s *sending) view(cx *core.Scope) core.Node {
	kit.Steady(cx, func() bool { l, _ := s.suppressed.Get(); return len(l.List) > 100 })
	inline := core.Style{Padding: core.Symmetric(core.Zero, core.Zero)}
	heading := func(text string) core.Node {
		return core.Text{Content: text, Role: core.RoleHeader, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium, FlexShrink: core.NoShrink})}
	}
	return kit.Scroll(
		kit.Async[[]SendingDomain]{Resource: s.domains, Style: inline, IsEmpty: func(l []SendingDomain) bool { return len(l) == 0 },
			Empty: kit.Blank{Icon: lucide.Send, Title: locales.NoSendingDomains(cx), TestID: "no-sending-domains"},
			Then: func(cx *core.Scope, get func() []SendingDomain) core.Node {
				return ui.FormSection{Title: locales.SendingDomains(cx), TestID: "sending-domains", Children: []core.Node{core.Each(get, func(d SendingDomain) string { return d.ID }, func(cx *core.Scope, item func() SendingDomain, _ func() int) core.Node {
					return s.domainRow(cx, item)
				})}}
			}},
		core.VStack(core.Style{Gap: 6},
			core.HStack(core.Style{Gap: 12, Padding: core.Edges{Left: 12}, JustifyContent: core.JustifySpaceBetween}, heading(locales.Suppressions(cx)), kit.Search(cx, s.query, locales.FindAddress(cx))),
			kit.Async[SuppressionPage]{Resource: s.suppressed, Style: inline, IsEmpty: func(l SuppressionPage) bool { return len(l.List) == 0 },
				Empty: core.Dynamic(func(cx *core.Scope) core.Node {
					if s.search.Get() != "" {
						return kit.Blank{Icon: lucide.SearchX, Title: locales.NoAddressMatch(cx), TestID: "no-suppression-match"}
					}
					return kit.Blank{Icon: lucide.MailCheck, Title: locales.NoSuppressions(cx), TestID: "no-suppressions"}
				}),
				Then: func(cx *core.Scope, get func() SuppressionPage) core.Node {
					return core.VStack(core.Style{Gap: 12},
						ui.FormSection{TestID: "suppressions", Children: []core.Node{core.Each(func() []Suppression { return get().List }, func(e Suppression) string { return e.ID }, func(cx *core.Scope, item func() Suppression, _ func() int) core.Node {
							return s.suppressionRow(cx, item)
						})}},
						core.Show{When: func() bool { return get().Cursor != "" }, Then: func(cx *core.Scope) core.Node {
							return core.HStack(core.Style{JustifyContent: core.JustifyCenter}, ui.Button{Text: locales.LoadMore(cx), Variant: ui.ButtonSecondary, Busy: s.more.Busy, OnPress: s.loadMore, TestID: "load-more"})
						}})
				}}),
	)
}

// dialogs are what the tab opens.
func (s *sending) dialogs(cx *core.Scope) core.Node {
	return core.Group{core.Dynamic(s.domainInfo), s.addForm(cx), s.testForm(cx), core.Dynamic(s.sentInfo), core.Dynamic(s.suppressionInfo)}
}

func onOff(cx *core.Scope, on bool) (string, ui.BadgeVariant) {
	if on {
		return locales.On(cx), ui.BadgeSuccess
	}
	return locales.Off(cx), ui.BadgeNeutral
}

func (s *sending) domainRow(cx *core.Scope, item func() SendingDomain) core.Node {
	state := func() string { t, _ := onOff(cx, item().Enabled); return t }
	return kit.Row(ui.FormRow{TitleFunc: func() string { return item().Name }, TestID: "sending-domain",
		Control: badge("", state, func() ui.BadgeVariant { _, v := onOff(cx, item().Enabled); return v }),
		OnPress: func() {
			s.shown.Set(core.Untracked(cx, item))
			s.info.Set(true)
		}}, state)
}

// domainInfo is a sending domain with the records it needs, and what to do with it.
func (s *sending) domainInfo(cx *core.Scope) core.Node {
	d := s.shown.Get()
	records := core.NewResource(cx, func() (string, bool) { return s.p.domain(), s.info.Get() && d.ID != "" }, func(ctx context.Context, zone string, _ core.ResourceInfo) (DNS, error) {
		return s.p.client.SendingRecords(ctx, s.p.ZoneID, zone, d.ID)
	})
	rows := []core.Node{
		ui.FormRow{Title: locales.Sending(cx), Control: badge("", func() string { t, _ := onOff(cx, d.Enabled); return t }, func() ui.BadgeVariant { _, v := onOff(cx, d.Enabled); return v })},
		ui.FormRow{Title: locales.Added(cx), Value: func() string { return kit.Time(cx, d.Created) }}}
	act := func(title, id string, open func()) {
		rows = append(rows, ui.FormRow{Title: title, Variant: ui.FormRowAccent, TestID: id, OnPress: func() {
			s.info.Set(false)
			open()
		}})
	}
	switch {
	case !d.Enabled:
		act(locales.TurnSendingOn(cx), "sending-on", func() { s.ask(d.Name) })
	case !strings.HasPrefix(d.Name, "*."):
		// A wildcard names no address to write from.
		act(locales.WriteTest(cx), "write-test", func() { s.write(d) })
	}
	return kit.Info{Open: s.info, Title: d.Name, TestID: "sending-info",
		Children: tall(
			ui.FormSection{Children: rows},
			kit.Async[DNS]{Resource: records, Style: core.Style{Padding: core.Symmetric(core.Zero, core.Zero)}, Then: func(cx *core.Scope, get func() DNS) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node { return s.p.recordsSection(cx, get(), false) })
			}}),
		Danger: ui.Button{Text: locales.RemoveAction(cx), Variant: ui.ButtonDanger, TestID: "sending-remove", OnPress: func() {
			s.info.Set(false)
			s.p.confirm.Ask(locales.RemoveSendingTitle(s.p.cx, d.Name), locales.RemoveSendingText(s.p.cx, d.Name), locales.RemoveAction(s.p.cx), func(ctx context.Context) error { return s.p.client.DeleteSendingDomain(ctx, s.p.ZoneID, d.ID) }, func() {
				kit.Notify(s.p.cx, locales.SendingRemoved(s.p.cx))
				s.domains.Refetch()
			})
		}}}
}

// ask opens the dialog that adds the domain name.
func (s *sending) ask(name string) {
	s.name.Set(name)
	s.adding.Set(true)
}

// askNext proposes the zone's own domain while that does not send.
func (s *sending) askNext() {
	name := core.Untracked(s.p.cx, func() string {
		zone := s.p.domain()
		if list, _ := s.domains.Get(); slices.ContainsFunc(list, func(d SendingDomain) bool { return d.Enabled && input.Host(d.Name) == input.Host(zone) }) {
			return ""
		}
		return zone
	})
	s.ask(name)
}

func (s *sending) addForm(cx *core.Scope) core.Node {
	name := func() string { return input.Host(s.name.Get()) }
	inZone := func() bool {
		zone := input.Host(s.p.domain())
		return name() == zone || strings.HasSuffix(name(), "."+zone)
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		field := kit.TextField(locales.DomainName(cx), s.name, ui.Input{AutoFocus: true, KeyboardType: core.KeyboardURL, TestID: "sending-name", Invalid: func() bool { return strings.TrimSpace(s.name.Get()) != "" && !inZone() }})
		field.Rule = locales.OutsideZone(cx, s.p.domain())
		return kit.Form{Open: s.adding, Title: locales.AddSending(cx), Action: locales.AddSending(cx), TestID: "sending-form", Reload: s.domains.Refetch,
			Fields: []core.Node{field, core.Text{Content: locales.SendingRecords(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})}},
			Valid:  inZone,
			Submit: func() func(ctx context.Context) error {
				add := core.Untracked(cx, name)
				return func(ctx context.Context) error {
					_, err := s.p.client.AddSendingDomain(ctx, s.p.ZoneID, add)
					return err
				}
			},
			Done: func() {
				kit.Notify(s.p.cx, locales.SendingAdded(s.p.cx))
				s.domains.Refetch()
			}}
	})
}

// from reports whether address is one of domain itself, for a domain under it sends only if it is set up too.
func from(address, domain string) bool {
	return strings.HasSuffix(strings.ToLower(address), "@"+strings.ToLower(domain))
}

// write opens a test message from the domain d, as it was left if it was from there.
func (s *sending) write(d SendingDomain) {
	cx := s.p.cx
	if !from(s.from.GetUntracked(), d.Name) {
		s.from.Set("test@" + d.Name)
		s.subject.Set(locales.TestSubject(cx, d.Name))
		s.words.Set(locales.TestText(cx, d.Name))
	}
	if s.to.GetUntracked() == "" {
		cx.Untrack(func() {
			list, _ := s.p.addresses.Get()
			if i := slices.IndexFunc(list, func(a Address) bool { return !a.Verified.IsZero() }); i >= 0 {
				s.to.Set(list[i].Email)
			}
		})
	}
	s.writing.Set(true)
}

func (s *sending) testForm(cx *core.Scope) core.Node {
	address := func(v *core.Signal[string]) string { return strings.TrimSpace(input.Narrow(v.Get())) }
	domain := func() string { return s.shown.Get().Name }
	badFrom := func() bool { return !isAddress(address(s.from)) || !from(address(s.from), domain()) }
	return core.Dynamic(func(cx *core.Scope) core.Node {
		sender := kit.TextField(locales.From(cx), s.from, ui.Input{KeyboardType: core.KeyboardEmail, TestID: "test-from", Invalid: badFrom})
		sender.Rule = locales.WrongDomain(cx, domain())
		return kit.Form{Open: s.writing, Title: locales.TestMessage(cx), Action: locales.Continue(cx), TestID: "test-form",
			Fields: []core.Node{sender,
				kit.TextField(locales.To(cx), s.to, ui.Input{Placeholder: "you@example.net", AutoFocus: true, KeyboardType: core.KeyboardEmail, TestID: "test-to"}),
				kit.Field{Label: locales.Subject(cx), Control: ui.Input{Label: locales.Subject(cx), Value: s.subject.Get, OnChange: s.subject.Set, MaxLength: MaxSubject, TestID: "test-subject"}},
				kit.Field{Label: locales.MessageText(cx), Control: ui.Input{Label: locales.MessageText(cx), Value: s.words.Get, OnChange: s.words.Set, Multiline: true, TestID: "test-text", Style: core.Style{Height: core.Pt(140)}}},
			},
			Valid: func() bool {
				return !badFrom() && isAddress(address(s.to)) && strings.TrimSpace(s.subject.Get()) != "" && strings.TrimSpace(s.words.Get()) != ""
			},
			Submit: func() func(ctx context.Context) error { return func(context.Context) error { return nil } },
			Done: func() {
				var m Outgoing
				s.p.cx.Untrack(func() {
					m = Outgoing{From: address(s.from), To: address(s.to), Subject: strings.TrimSpace(s.subject.Get()), Text: s.words.Get()}
				})
				s.send(m, core.Untracked(s.p.cx, domain))
			}}
	})
}

// send asks whether to send m from a domain, for it is a real message, and shows what became of it.
func (s *sending) send(m Outgoing, domain string) {
	cx := s.p.cx
	// The codes' own texts are keys such as "email.sending.error.email.recipient_plan_restricted", and some come as a lack of permission.
	words := map[int64]string{CodeNotEntitled: locales.NotEntitled(cx), CodeSendingDisabled: locales.SendingDisabled(cx), CodeSenderNotConfigured: locales.NotConfigured(cx, domain), CodeSuppressed: locales.IsSuppressed(cx, m.To),
		CodeSendingNotReady: locales.NotReady(cx, domain), CodeAccountSuspended: locales.Suspended(cx), CodeOnlyVerified: locales.OnlyVerified(cx)}
	var result Sent
	s.p.confirm.AskPlain(locales.SendTitle(cx), locales.SendText(cx, m.From, m.To), locales.Send(cx), func(ctx context.Context) (err error) {
		result, err = s.p.client.Send(ctx, s.p.AccountID, m)
		if e, ok := session.AsAPIError(err); ok {
			for _, problem := range e.Problems {
				if text := words[problem.Code]; text != "" {
					return errors.New(text)
				}
			}
		}
		return err
	}, func() {
		s.sent.Set(letter{m, result})
		s.told.Set(true)
	})
}

// sentInfo is what became of the test message.
func (s *sending) sentInfo(cx *core.Scope) core.Node {
	l := s.sent.Get()
	text, variant := locales.Accepted(cx), ui.BadgeNeutral
	switch {
	case len(l.result.Delivered) > 0:
		text, variant = locales.Delivered(cx), ui.BadgeSuccess
	case len(l.result.Bounced) > 0:
		text, variant = locales.Bounced(cx), ui.BadgeDanger
	case len(l.result.Suppressed) > 0:
		text, variant = locales.Suppressed(cx), ui.BadgeWarn
	case len(l.result.Queued) > 0:
		text = locales.Queued(cx)
	}
	rows := []core.Node{ui.FormRow{Title: locales.Outcome(cx), Control: badge("test-outcome", func() string { return text }, func() ui.BadgeVariant { return variant })},
		ui.FormRow{Title: locales.From(cx), Value: func() string { return l.From }}, ui.FormRow{Title: locales.To(cx), Value: func() string { return l.To }}}
	if l.result.ID != "" {
		rows = append(rows, kit.Value(cx, "Message-ID", func() string { return l.result.ID }))
	}
	return kit.Info{Open: s.told, Title: cmp.Or(l.Subject, locales.TestMessage(cx)), Children: []core.Node{ui.FormSection{Children: rows}}, TestID: "test-info"}
}

// reasonText is why an address is suppressed, in Cloudflare's own word where this package has none.
func reasonText(cx *core.Scope, reason string) string {
	switch reason {
	case SuppressedManually:
		return locales.ReasonManual(cx)
	case SuppressedComplaint:
		return locales.ReasonComplaint(cx)
	case SuppressedHard:
		return locales.ReasonHard(cx)
	case SuppressedSoft:
		return locales.ReasonSoft(cx)
	case SuppressedPolicy:
		return locales.ReasonPolicy(cx)
	}
	return reason
}

func scopeText(cx *core.Scope, e Suppression) string {
	return cmp.Or(e.Domain, locales.EveryDomain(cx))
}

func (s *sending) suppressionRow(cx *core.Scope, item func() Suppression) core.Node {
	until := func() string {
		if item().Expires.IsZero() {
			return ""
		}
		return kit.FromNow(cx, item().Expires)
	}
	return kit.Row(ui.FormRow{TitleFunc: func() string { return item().Email }, TitleMaxLines: 1, TestID: "suppression",
		DetailFunc: func() string {
			parts := []string{reasonText(cx, item().Reason), scopeText(cx, item())}
			if at := until(); at != "" {
				parts = append(parts, locales.Expires(cx, at))
			}
			return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " · ")
		},
		OnPress: func() {
			s.entry.Set(core.Untracked(cx, item))
			s.reading.Set(true)
		}})
}

// suppressionInfo shows the whole of a suppression, with a way to remove it.
func (s *sending) suppressionInfo(cx *core.Scope) core.Node {
	e := s.entry.Get()
	expires := locales.Never(cx)
	if !e.Expires.IsZero() {
		expires = kit.Time(cx, e.Expires)
	}
	rows := []core.Node{ui.FormRow{Title: locales.Reason(cx), Value: func() string { return reasonText(cx, e.Reason) }},
		ui.FormRow{Title: locales.AppliesTo(cx), Value: func() string { return scopeText(cx, e) }},
		ui.FormRow{Title: locales.Added(cx), Value: func() string { return kit.Time(cx, e.Created) }},
		ui.FormRow{Title: locales.ExpiresAt(cx), Value: func() string { return expires }}}
	if e.Note != "" {
		rows = append(rows, ui.FormRow{Title: locales.Note(cx), Detail: e.Note})
	}
	info := kit.Info{Open: s.reading, Title: e.Email, Children: []core.Node{ui.FormSection{Children: rows}}, TestID: "suppression-info"}
	if e.ReadOnly {
		info.Text = locales.SuppressionKept(cx)
		return info
	}
	text := locales.UnsuppressText(cx)
	switch e.Reason {
	case SuppressedComplaint:
		text = locales.UnsuppressComplaint(cx)
	case SuppressedHard:
		text = locales.UnsuppressBounce(cx)
	}
	info.Danger = ui.Button{Text: locales.RemoveAction(cx), Variant: ui.ButtonDanger, TestID: "suppression-remove", OnPress: func() {
		s.reading.Set(false)
		s.p.confirm.Ask(locales.UnsuppressTitle(s.p.cx, e.Email), text, locales.RemoveAction(s.p.cx), func(ctx context.Context) error { return s.p.client.DeleteSuppression(ctx, s.p.AccountID, e.ID) }, func() {
			kit.Notify(s.p.cx, locales.Unsuppressed(s.p.cx))
			s.removed(e.ID)
		})
	}}
	return info
}

// removed takes a suppression out of the list, which Cloudflare may go on listing for some moments.
func (s *sending) removed(id string) {
	now, ok := s.loaded()
	now.List = slices.DeleteFunc(slices.Clone(now.List), func(e Suppression) bool { return e.ID == id })
	if !ok || len(now.List) == 0 && now.Cursor != "" {
		s.suppressed.Refetch()
		return
	}
	s.suppressed.Mutate(now)
}

// loaded is what the list shows, read without following it, and whether it is there and not on its way again.
func (s *sending) loaded() (now SuppressionPage, ok bool) {
	s.p.cx.Untrack(func() {
		now, ok = s.suppressed.Get()
		ok = ok && !s.suppressed.Loading()
	})
	return now, ok
}

func (s *sending) loadMore() {
	last, ok := s.loaded()
	if !ok || last.Cursor == "" {
		return
	}
	search := s.search.GetUntracked()
	var next SuppressionPage
	s.more.Run(func(ctx context.Context) (err error) {
		next, err = s.p.client.Suppressions(ctx, s.p.AccountID, search, last.Cursor)
		return err
	}, func() {
		// Another search or a refresh may have started the list over, and these follow what it no longer holds.
		now, ok := s.loaded()
		if !ok || now.Cursor != last.Cursor {
			return
		}
		fresh := slices.DeleteFunc(slices.Clone(next.List), func(e Suppression) bool {
			return slices.ContainsFunc(now.List, func(had Suppression) bool { return had.ID == e.ID })
		})
		s.suppressed.Mutate(SuppressionPage{List: slices.Concat(now.List, fresh), Cursor: next.Cursor})
	})
}
