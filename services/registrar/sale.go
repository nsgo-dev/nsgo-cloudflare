package registrar

import (
	"context"
	"errors"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/registrar/locales"
)

// deal is what is known of a domain that is not the account's.
type deal struct {
	offer Offer
	terms Terms
	// purchase is its registration while that is under way. Nothing is sold then.
	purchase *Purchase
}

// sale is the page of a domain that is not the account's: what its registry says now, what it costs, and the way to buy it.
type sale struct {
	*page
	cx   *core.Scope
	name string
	deal *core.Resource[deal]

	years            *core.Signal[int]
	autoRenew, whois *core.Signal[bool]

	confirm *kit.Confirm
	task    *kit.Task
	// ordering is an order on its way, and unsure one whose answer was lost: it is not to be repeated before it is known what became of it.
	ordering, unsure *core.Signal[bool]
}

func newSale(p *page, cx *core.Scope, name string) *sale {
	s := &sale{page: p, cx: cx, name: name, years: core.NewSignal(cx, 1), autoRenew: core.NewSignal(cx, false), whois: core.NewSignal(cx, true),
		confirm: kit.NewConfirm(cx), task: kit.NewTask(cx), ordering: core.NewSignal(cx, false), unsure: core.NewSignal(cx, false)}
	unknown := errors.New(locales.NotDomain(cx, name))
	s.deal = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (d deal, err error) {
		if d.purchase, err = p.client.Underway(ctx, p.AccountID, name); err != nil {
			return d, err
		}
		found, err := p.client.Check(ctx, p.AccountID, name)
		switch {
		case err != nil:
			return d, err
		case len(found) == 0:
			return d, unknown
		}
		if d.offer = found[0]; d.offer.Available {
			d.terms, err = p.client.Terms(ctx, p.AccountID, name)
		}
		return d, err
	})
	cx.Effect(func() {
		if d, ok := s.deal.Get(); ok && d.terms.MinYears > core.Untracked(cx, s.years.Get) {
			s.years.Set(d.terms.MinYears)
		}
	})
	cx.Cleanup(func() {
		if core.Untracked(cx, s.ordering.Get) {
			// The order may go through without anyone here to see it.
			p.cx.Post(p.domains.Refetch)
		}
	})
	return s
}

// order is what the page's fields say.
func (s *sale) order(d deal) Order {
	return Order{Offer: d.offer, Years: s.years.Get(), AutoRenew: s.autoRenew.Get(), Public: !d.terms.NoPrivacy && !s.whois.Get()}
}

func (s *sale) total(o Order) string { return money(s.cx, o.Total(), o.Offer.Currency) }

// ask has the user agree to the exact amount. The order goes out once the question is closed: closing the question would otherwise give up a purchase that Cloudflare makes all the same.
func (s *sale) ask() {
	d, _ := s.deal.Get()
	o := core.Untracked(s.cx, func() Order { return s.order(d) })
	text := locales.RegisterText(s.cx, s.total(o), locales.Years(s.cx, o.Years))
	if o.AutoRenew {
		text += " " + locales.RegisterRenews(s.cx)
	}
	s.confirm.AskTyped(s.name, locales.RegisterTitle(s.cx, s.name), text, locales.RegisterAction(s.cx, s.total(o)), func(context.Context) error { return nil }, func() { s.buy(o) })
}

func (s *sale) buy(o Order) {
	s.ordering.Set(true)
	s.follow(func(ctx context.Context) (Purchase, error) { return s.client.Register(ctx, s.AccountID, o) })
}

// leave goes back, and asks first while an order is on its way.
func (s *sale) leave() {
	if !s.ordering.GetUntracked() {
		s.back()
		return
	}
	s.confirm.Ask(locales.LeaveTitle(s.cx), locales.LeaveText(s.cx), locales.Leave(s.cx), func(context.Context) error { return nil }, s.back)
}

// look asks what became of an order.
func (s *sale) look() {
	s.follow(func(ctx context.Context) (Purchase, error) { return s.client.Look(ctx, s.AccountID, s.name) })
}

// follow shows what came of a registration: the domain's own page as soon as it has one, or how far it is.
func (s *sale) follow(work func(ctx context.Context) (Purchase, error)) {
	var bought Purchase
	var domain Domain
	s.task.RunQuiet(func(ctx context.Context) (err error) {
		if bought, err = work(ctx); err != nil {
			s.cx.Post(func() { s.failed(err) })
			return err
		}
		// Not there yet is no failure of the order.
		domain, _ = s.client.Get(ctx, s.AccountID, s.name)
		return nil
	}, func() {
		s.ordering.Set(false)
		s.unsure.Set(false)
		if own, ok := s.domains.Get(); ok && domain.Name != "" && !slices.ContainsFunc(own, func(d Domain) bool { return d.Name == domain.Name }) {
			// The list may take a while to come, and the domain would be offered as taken by somebody until then.
			s.domains.Mutate(append(slices.Clone(own), domain))
		}
		s.domains.Refetch()
		if bought.Stage == Done {
			kit.Notify(s.cx, locales.IsRegistered(s.cx, s.name))
		}
		if domain.Name != "" {
			s.nav.Replace(route{domain: domain})
			return
		}
		d, _ := s.deal.Get()
		d.purchase = &bought
		kit.Settle(s.cx, s.deal, d)
	})
}

func (s *sale) failed(err error) {
	s.ordering.Set(false)
	changed, isChanged := errors.AsType[*ChangedError](err)
	_, isFailure := errors.AsType[*Failure](err)
	switch {
	case isChanged:
		d, _ := s.deal.Get()
		d.offer = changed.Offer
		kit.Settle(s.cx, s.deal, d)
	case errors.Is(err, ErrUnsure):
		s.unsure.Set(true)
		s.domains.Refetch()
	case isFailure || errors.Is(err, ErrNotRegistered):
		// Now that it is known, the domain is for sale again.
		s.unsure.Set(false)
		s.deal.Refetch()
	}
}

// problem is why the last order or look came to nothing.
func (s *sale) problem(cx *core.Scope) string {
	err := s.task.Err()
	switch changed, ok := errors.AsType[*ChangedError](err); {
	case err == nil:
		return ""
	case ok && changed.Offer.Available:
		return locales.PriceChanged(cx)
	case ok:
		return locales.NoLongerAvailable(cx)
	case errors.Is(err, ErrNotRegistered):
		return locales.NotRegistered(cx)
	case errors.Is(err, ErrUnsure):
		return locales.Unsure(cx)
	}
	return kit.Explain(cx, err)
}

func (s *sale) screen(cx *core.Scope) base.NavPage {
	body := kit.Async[deal]{Resource: s.deal, Then: func(cx *core.Scope, get func() deal) core.Node {
		offer := func() Offer { return get().offer }
		cost := func(title, id string, amount func(Offer) string) core.Node {
			return ui.FormRow{Title: title, Value: func() string { return money(cx, amount(offer()), offer().Currency) }, TestID: id}
		}
		underway := func() bool { return get().purchase != nil || s.unsure.Get() }
		inDashboard := func() bool { return offer().Reason == DashboardOnly || offer().Available && get().terms.More }
		return kit.Scroll(
			core.HStack(core.Style{Gap: 8}, core.Show{When: func() bool { return !underway() }, Then: func(cx *core.Scope) core.Node { return offerBadge(cx, offer) }}),
			core.Show{When: func() bool { return s.problem(cx) != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return s.problem(cx) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "problem"}
			}},
			core.Show{When: func() bool { return !underway() && s.why(cx, get()) != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return s.why(cx, get()) }, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "why"}
			}},
			core.Show{When: underway, Then: func(cx *core.Scope) core.Node {
				return ui.FormSection{Title: locales.Registration(cx), Children: []core.Node{
					progress(cx, func() *Purchase { return get().purchase }, ui.Button{Text: locales.LookAgain(cx), Variant: ui.ButtonSecondary, OnPress: s.look, Busy: s.task.Busy, TestID: "look-again"}),
				}}
			}},
			core.Show{When: func() bool { return !underway() && offer().Price != "" }, Then: func(cx *core.Scope) core.Node {
				return ui.FormSection{Title: locales.Price(cx), Children: []core.Node{
					cost(locales.FirstYear(cx), "price", func(o Offer) string { return o.Price }),
					cost(locales.Renewal(cx), "renewal", func(o Offer) string { return o.Renewal }),
				}}
			}},
			core.Show{When: func() bool { return !underway() && inDashboard() }, Then: func(cx *core.Scope) core.Node {
				return ui.FormSection{Children: []core.Node{ui.FormRow{Title: locales.Register(cx), Control: s.toDashboard(cx)}}}
			}},
			core.Show{When: func() bool { return !underway() && offer().Available && !inDashboard() }, Then: func(cx *core.Scope) core.Node { return s.form(cx, get) }},
		)
	}}
	refresh := func() {
		if d, _ := s.deal.Get(); d.purchase != nil || s.unsure.GetUntracked() {
			s.look()
			return
		}
		s.task.Reset()
		s.deal.Refetch()
	}
	busy := func() bool { return s.deal.Loading() || s.task.Busy() }
	return kit.Page{Title: s.name, Body: core.Group{body, s.confirm}, Back: s.leave, Unsaved: s.ordering.Get, TestID: "offer-page", Actions: []core.Node{kit.Refresh(cx, busy, refresh), kit.DashboardMenu(cx, kit.DashRegister.In(s.AccountID))}}.Screen(cx)
}

// form is how the domain is bought.
func (s *sale) form(cx *core.Scope, get func() deal) core.Node {
	total := func() string { return s.total(s.order(get())) }
	return ui.FormSection{Title: locales.Register(cx), Children: []core.Node{
		ui.FormRow{Title: locales.Term(cx), Control: ui.Select[int]{Label: locales.Term(cx), Value: s.years.Get, OnChange: s.years.Set, Disabled: s.ordering.Get, Style: core.Style{Width: core.Pt(120)}, TestID: "years",
			OptionsFunc: func() []ui.Option[int] {
				var list []ui.Option[int]
				for n := get().terms.MinYears; n <= get().terms.MaxYears; n++ {
					list = append(list, ui.Option[int]{Value: n, Label: locales.Years(cx, n)})
				}
				return list
			}}},
		ui.FormRow{Title: locales.AutoRenew(cx), Control: ui.Switch{Label: locales.AutoRenew(cx), Checked: s.autoRenew.Get, OnChange: s.autoRenew.Set, Disabled: s.ordering.Get, TestID: "renews"}},
		core.Show{When: func() bool { return !get().terms.NoPrivacy }, Else: func(cx *core.Scope) core.Node {
			return ui.FormRow{Title: locales.Whois(cx), Value: func() string { return locales.Public(cx) }, TestID: "public"}
		}, Then: func(cx *core.Scope) core.Node {
			return ui.FormRow{Title: locales.Redact(cx), Control: ui.Switch{Label: locales.Redact(cx), Checked: s.whois.Get, OnChange: s.whois.Set, Disabled: s.ordering.Get, TestID: "redact"}}
		}},
		ui.FormRow{Title: locales.Registrant(cx), Detail: locales.DefaultContact(cx), Control: s.toDashboard(cx)},
		ui.FormRow{Title: locales.Total(cx), Value: total, TestID: "total"},
		ui.FormRow{TitleFunc: func() string {
			if s.ordering.Get() {
				return locales.Ordering(cx)
			}
			return locales.NoRefund(cx)
		}, Control: ui.Button{Text: locales.Register(cx), OnPress: s.ask, Busy: s.ordering.Get, Disabled: func() bool { return total() == "" || s.deal.Loading() || s.task.Busy() }, TestID: "register"}},
	}}
}

// progress says how far a registration is, beside control. One that is nil is not known of.
func progress(cx *core.Scope, purchase func() *Purchase, control core.Node) core.Node {
	get := func() Purchase {
		if p := purchase(); p != nil {
			return *p
		}
		return Purchase{Stage: -1}
	}
	return ui.FormRow{TestID: "progress", Control: control,
		TitleFunc: func() string {
			switch get().Stage {
			case Working:
				return locales.Registering(cx)
			case Blocked:
				return locales.WaitsForRegistry(cx)
			case NeedsYou:
				return locales.WaitsForYou(cx)
			case Done:
				return locales.IsDone(cx)
			}
			return locales.NotKnown(cx)
		},
		DetailFunc: func() string {
			switch p := get(); {
			case p.Stage != NeedsYou:
				return ""
			case p.Action == ConfirmEmail && p.SentTo != "":
				return locales.ConfirmAt(cx, p.SentTo)
			case p.Action == ConfirmEmail:
				return locales.ConfirmMail(cx)
			}
			return joined(": ", locales.InDashboard(cx), get().Action)
		}}
}

// why says why the domain cannot be registered here, and is empty where the badge has said it all.
func (s *sale) why(cx *core.Scope, d deal) string {
	if d.offer.Available && d.terms.More {
		return locales.MoreText(cx)
	}
	switch d.offer.Reason {
	case Taken:
		return locales.TakenText(cx)
	case Premium:
		return locales.PremiumText(cx)
	case DashboardOnly:
		return locales.DashboardOnlyText(cx)
	case Unsupported:
		return locales.UnsupportedText(cx)
	case Closed:
		return locales.ClosedText(cx)
	}
	return ""
}
