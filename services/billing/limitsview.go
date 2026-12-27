package billing

import (
	"context"
	"errors"
	"net/mail"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/billing/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// limitsTab is the limits and the budget alerts, with the dialogs that make and change them.
type limitsTab struct {
	*page
	limits  *core.Resource[[]Limit]
	budgets *core.Resource[[]Budget]
	confirm *kit.Confirm

	// limit and budget are what the dialogs edit, without an ID for a new one. They share the signals of what both have.
	limit                 *core.Signal[Limit]
	budget                *core.Signal[Budget]
	limitOpen, budgetOpen *core.Signal[bool]
	name, amount          *core.Signal[string]
	enabled, stop         *core.Signal[bool]
	productID, limitEmail *core.Signal[string]
	emails                *kit.Tags
}

func newLimitsTab(p *page) *limitsTab {
	cx := p.cx
	return &limitsTab{page: p, confirm: kit.NewConfirm(cx), limit: core.NewSignalFunc(cx, Limit{}, nil), budget: core.NewSignalFunc(cx, Budget{}, nil), limitOpen: core.NewSignal(cx, false), budgetOpen: core.NewSignal(cx, false),
		name: core.NewSignal(cx, ""), amount: core.NewSignal(cx, ""), enabled: core.NewSignal(cx, true), stop: core.NewSignal(cx, true), productID: core.NewSignal(cx, Workers), limitEmail: core.NewSignal(cx, ""), emails: kit.NewTags(cx, []string{}, cleanEmails),
		limits: core.NewResource(cx, p.when(tabLimits), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Limit, error) {
			return p.client.Limits(ctx, p.AccountID)
		}),
		budgets: core.NewResource(cx, p.when(tabLimits), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Budget, error) {
			return p.client.Budgets(ctx, p.AccountID)
		})}
}

func (t *limitsTab) loading() bool { return t.limits.Loading() || t.budgets.Loading() }

func (t *limitsTab) refresh() {
	t.limits.Refetch()
	t.budgets.Refetch()
}

func (t *limitsTab) view(cx *core.Scope) core.Node {
	flush := core.Style{Padding: core.All(core.Zero)}
	add := func(title, testID string, open func()) core.Node {
		return ui.FormRow{Title: title, OnPress: open, Variant: ui.FormRowAccent, TestID: testID}
	}
	missing := core.NewMemo(cx, func() bool { return session.KindOf(t.limits.Err()) == session.KindNotFound })
	narrow := core.NewMemo(cx, func() bool { return cx.Env().Window().Width < kit.CompactWidth })
	// A token may have the permission for one of them alone, so each fails by itself.
	return kit.Scroll(
		core.Dynamic(func(cx *core.Scope) core.Node {
			if missing.Get() {
				return ui.FormSection{Title: locales.ByProduct(cx), Children: []core.Node{ui.FormRow{Title: locales.NotOffered(cx), TestID: "not-offered"}}}
			}
			return kit.Async[[]Limit]{Resource: t.limits, Style: flush, Then: func(cx *core.Scope, get func() []Limit) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					var rows []core.Node
					for _, l := range get() {
						rows = append(rows, t.limitRow(cx, l, narrow.Get()))
					}
					return ui.FormSection{Title: locales.ByProduct(cx), TestID: "limits", Children: append(rows, add(locales.AddLimit(cx), "add-limit", func() { t.editLimit(Limit{Product: Workers, Stop: true, Enabled: true}) }))}
				})
			}}
		}),
		kit.Async[[]Budget]{Resource: t.budgets, Style: flush, Then: func(cx *core.Scope, get func() []Budget) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				var rows []core.Node
				for _, b := range get() {
					rows = append(rows, t.budgetRow(cx, b))
				}
				return ui.FormSection{Title: locales.WholeAccount(cx), TestID: "budgets", Children: append(rows, add(locales.AddBudget(cx), "add-budget", func() { t.editBudget(Budget{Enabled: true}) }))}
			})
		}})
}

func productText(cx *core.Scope, id string) string {
	switch id {
	case Workers:
		return "Workers"
	case DurableObjects:
		return "Durable Objects"
	}
	return id
}

// limitRow says how far l is spent. How it stands ends the row, or in a narrow window the line of what is spent, so that the text and the bar have the row's whole width.
func (t *limitsTab) limitRow(cx *core.Scope, l Limit, narrow bool) core.Node {
	does := locales.EmailsAt
	if l.Stop {
		does = locales.StopsAt
	}
	var state, spent string
	var below core.Node
	color := core.ColorTextMuted
	switch {
	case !l.Enabled:
		state = locales.Off(cx)
	case l.Spent == nil:
		spent = locales.SpentUnknown(cx)
	default:
		spent = locales.Spent(cx, money(cx, *l.Spent))
		if !l.Ends.IsZero() {
			spent = locales.SpentUntil(cx, money(cx, *l.Spent), billingDate(cx, l.Ends))
		}
		// Cloudflare calls 80% of a limit near it, and sends the first email there.
		if l.Spent.Nanos >= l.Amount.Nanos {
			state, color = locales.Reached(cx), core.ColorDanger
		} else if l.Spent.Nanos >= l.Amount.Nanos/5*4 {
			state = locales.Near(cx)
		}
	}
	stands := core.Text{Content: state, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: color, FlexShrink: core.NoShrink})}
	if spent != "" {
		line := core.Node(core.Text{Content: spent, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})})
		if narrow && state != "" {
			line = core.HStack(core.Style{Gap: 8}, line, stands)
		}
		lines := []core.Node{line}
		if l.Spent != nil {
			percent := float32(float64(l.Spent.Nanos) / float64(l.Amount.Nanos) * 100)
			lines = append(lines, ui.Progress{Value: func() float32 { return percent }, Label: spent})
		}
		below = core.VStack(core.Style{Gap: 6, Padding: core.Edges{Top: 2}}, lines...)
	}
	row := ui.FormRow{Title: l.Name, Detail: productText(cx, l.Product) + " · " + does(cx, money(cx, l.Amount)), Below: below, TestID: "limit-" + l.ID, OnPress: func() { t.editLimit(l) }}
	if !narrow {
		// The room is the same in every row: the bars beside it are to be compared.
		row.Control = core.View{Style: core.Style{MinWidth: core.Pt(104), AlignItems: core.AlignEnd, FlexShrink: core.NoShrink}, Children: []core.Node{stands}}
	} else if spent == "" && state != "" {
		row.Control = stands
	}
	return kit.Row(row, func() string { return state }, func() string { return spent })
}

func (t *limitsTab) budgetRow(cx *core.Scope, b Budget) core.Node {
	var detail []string
	if b.Amount.Nanos > 0 {
		detail = append(detail, locales.EmailsAt(cx, money(cx, b.Amount)))
	}
	if len(b.Emails) > 0 {
		detail = append(detail, strings.Join(b.Emails, ", "))
	}
	row := ui.FormRow{Title: b.Name, Detail: strings.Join(detail, " · "), TestID: "budget-" + b.ID, OnPress: func() { t.editBudget(b) }}
	if !b.Enabled {
		row.Value = func() string { return locales.Off(cx) }
	}
	return kit.Row(row)
}

func (t *limitsTab) editLimit(l Limit) {
	t.limit.Set(l)
	t.name.Set(l.Name)
	t.amount.Set(amountText(l.Amount))
	t.enabled.Set(l.Enabled)
	t.stop.Set(l.Stop)
	t.productID.Set(l.Product)
	t.limitEmail.Set(l.Email)
	t.limitOpen.Set(true)
}

func (t *limitsTab) editBudget(b Budget) {
	t.budget.Set(b)
	t.name.Set(b.Name)
	t.amount.Set(amountText(b.Amount))
	t.enabled.Set(b.Enabled)
	t.emails.Set(slices.Clone(b.Emails))
	t.budgetOpen.Set(true)
}

// cleanEmails are the addresses typed, each once.
func cleanEmails(tags, _ []string) []string {
	list := make([]string, 0, len(tags))
	for _, tag := range tags {
		if tag = input.Narrow(tag); !slices.Contains(list, tag) {
			list = append(list, tag)
		}
	}
	return list
}

// amountText is m to edit, empty when there is none yet.
func amountText(m Money) string {
	if m.Nanos == 0 {
		return ""
	}
	return m.decimal()
}

// typed reads the amount in the dialog, or gives was back as it is when nobody touched it: it may have more decimals than a field takes.
func (t *limitsTab) typed(was Money) (Money, bool) {
	text := t.amount.Get()
	if was.Nanos > 0 && text == was.decimal() {
		return was, true
	}
	return dollars(input.Narrow(text), 2)
}

// isEmail reports whether s is an address alone, without a name before it.
func isEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s
}

// maxLimitName is how many bytes the name of a limit may have.
const maxLimitName = 200

func (t *limitsTab) nameField(cx *core.Scope, focus bool, invalid func() bool) core.Node {
	return kit.TextField(locales.Name(cx), t.name, ui.Input{AutoFocus: focus, Invalid: invalid, TestID: "limit-name"})
}

func (t *limitsTab) amountField(cx *core.Scope, was Money) core.Node {
	field := kit.TextField(locales.AmountUSD(cx), t.amount, ui.Input{KeyboardType: core.KeyboardDecimal, Placeholder: "50.00", TestID: "limit-amount", Invalid: func() bool {
		_, ok := t.typed(was)
		return t.amount.Get() != "" && !ok
	}})
	field.Rule = locales.AmountRule(cx)
	return field
}

func (t *limitsTab) enabledRow(cx *core.Scope) core.Node {
	return core.HStack(core.Style{Gap: 12}, ui.Switch{Label: locales.Enabled(cx), Checked: t.enabled.Get, OnChange: t.enabled.Set, TestID: "limit-enabled"}, core.Text{Content: locales.Enabled(cx), Style: ui.TypeBody})
}

// told is work with ErrChanged in the user's words.
func (t *limitsTab) told(work func(ctx context.Context) error) func(ctx context.Context) error {
	words := locales.Changed(t.cx)
	return func(ctx context.Context) error {
		err := work(ctx)
		if errors.Is(err, ErrChanged) {
			return errors.New(words)
		}
		return err
	}
}

// remove is the button that deletes what a dialog edits, after a question in the dialog's place.
func (t *limitsTab) remove(open *core.Signal[bool], name, text string, work func(ctx context.Context) error, done func()) core.Node {
	return ui.Button{Text: kit.DeleteLabel(t.cx), Variant: ui.ButtonDanger, TestID: "limit-delete", OnPress: func() {
		open.Set(false)
		t.confirm.Ask(locales.DeleteTitle(t.cx, name), text, kit.DeleteLabel(t.cx), t.told(work), func() {
			kit.Notify(t.cx, locales.Deleted(t.cx))
			done()
		})
	}}
}

func (t *limitsTab) limitForm(cx *core.Scope) core.Node {
	old := t.limit.Get()
	title, action, isNew := locales.EditLimit(cx), "", old.ID == ""
	if isNew {
		title, action = locales.AddLimit(cx), locales.Add(cx)
	}
	var danger core.Node
	if !isNew {
		text := ""
		if old.Stop {
			text = locales.DeleteLimitText(cx, productText(cx, old.Product))
		}
		danger = t.remove(t.limitOpen, old.Name, text, func(ctx context.Context) error { return t.client.DeleteLimit(ctx, t.AccountID, old) }, t.limits.Refetch)
	}
	longName := func() bool { return len(strings.TrimSpace(t.name.Get())) > maxLimitName }
	badEmail := func() bool { s := strings.TrimSpace(t.limitEmail.Get()); return s != "" && !isEmail(input.Narrow(s)) }
	choice := func(text string, stop bool, testID string) core.Node {
		return ui.Radio{Text: text, Checked: func() bool { return t.stop.Get() == stop }, OnChange: func(bool) { t.stop.Set(stop) }, TestID: testID}
	}
	var saved Limit
	products := []ui.Option[string]{{Value: Workers, Label: productText(cx, Workers)}, {Value: DurableObjects, Label: productText(cx, DurableObjects)}}
	return kit.Form{Open: t.limitOpen, Title: title, Action: action, Danger: danger, TestID: "limit-form", Reload: t.limits.Refetch,
		Valid: func() bool {
			_, ok := t.typed(old.Amount)
			return ok && strings.TrimSpace(t.name.Get()) != "" && !longName() && !badEmail() && (t.stop.Get() || strings.TrimSpace(t.limitEmail.Get()) != "")
		},
		Fields: []core.Node{
			t.nameField(cx, isNew, longName),
			kit.Field{Label: locales.Product(cx), Control: ui.Select[string]{Options: products, Value: t.productID.Get, OnChange: t.productID.Set, Label: locales.Product(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "limit-product"}},
			t.amountField(cx, old.Amount),
			kit.Field{Label: locales.Then(cx), Control: core.VStack(core.Style{Gap: 6}, ui.RadioGroup{Label: locales.Then(cx), Children: []core.Node{choice(locales.Stop(cx), true, "limit-stop"), choice(locales.EmailOnly(cx), false, "limit-notify")}},
				core.Show{When: t.stop.Get, Then: func(cx *core.Scope) core.Node {
					return core.Text{ContentFunc: func() string { return locales.StopText(cx, productText(cx, t.productID.Get())) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "stop-text"}
				}})},
			kit.TextField(locales.Email(cx), t.limitEmail, ui.Input{KeyboardType: core.KeyboardEmail, Invalid: badEmail, TestID: "limit-email"}),
			t.enabledRow(cx),
		},
		Submit: func() func(ctx context.Context) error {
			l := old
			l.Name, l.Product, l.Stop, l.Email, l.Enabled = strings.TrimSpace(t.name.GetUntracked()), t.productID.GetUntracked(), t.stop.GetUntracked(), strings.TrimSpace(input.Narrow(t.limitEmail.GetUntracked())), t.enabled.GetUntracked()
			l.Amount, _ = t.typed(old.Amount)
			if l.Product != old.Product {
				l.Spent = nil
			}
			return t.told(func(ctx context.Context) (err error) {
				if isNew {
					return t.client.CreateLimit(ctx, t.AccountID, l)
				}
				saved = l
				saved.Version, err = t.client.updateLimit(ctx, t.AccountID, l)
				return err
			})
		},
		Done: func() {
			kit.Notify(t.cx, locales.Saved(t.cx))
			kit.Put(t.cx, t.limits, saved, func(l Limit) string { return l.ID })
			t.limits.Refetch()
		}}
}

func (t *limitsTab) budgetForm(cx *core.Scope) core.Node {
	old := t.budget.Get()
	title, action, isNew := locales.EditBudget(cx), "", old.ID == ""
	if isNew {
		title, action = locales.AddBudget(cx), locales.Add(cx)
	}
	var danger core.Node
	if !isNew {
		danger = t.remove(t.budgetOpen, old.Name, "", func(ctx context.Context) error { return t.client.DeleteBudget(ctx, t.AccountID, old.ID) }, t.budgets.Refetch)
	}
	var saved Budget
	return kit.Form{Open: t.budgetOpen, Title: title, Action: action, Danger: danger, TestID: "budget-form", Reload: t.budgets.Refetch,
		Valid: func() bool {
			_, ok := t.typed(old.Amount)
			return ok && strings.TrimSpace(t.name.Get()) != "" && (len(t.emails.Get()) > 0 || old.Services) &&
				!slices.ContainsFunc(t.emails.Get(), func(e string) bool { return !isEmail(e) && !slices.Contains(old.Emails, e) })
		},
		Fields: []core.Node{
			t.nameField(cx, isNew, nil),
			t.amountField(cx, old.Amount),
			kit.Field{Label: locales.Emails(cx), Control: t.emails.Input(ui.TagInput{Label: locales.Emails(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "budget-emails",
				Accept:      func(tag string) bool { return isEmail(input.Narrow(tag)) },
				RemoveLabel: func(tag string) string { return locales.RemoveEmail(cx, tag) }})},
			t.enabledRow(cx),
		},
		Submit: func() func(ctx context.Context) error {
			b := old
			b.Name, b.Emails, b.Enabled = strings.TrimSpace(t.name.GetUntracked()), slices.Clone(core.Untracked(cx, t.emails.Get)), t.enabled.GetUntracked()
			b.Amount, _ = t.typed(old.Amount)
			return t.told(func(ctx context.Context) error {
				if isNew {
					return t.client.CreateBudget(ctx, t.AccountID, b)
				}
				saved = b
				return t.client.UpdateBudget(ctx, t.AccountID, old, b)
			})
		},
		Done: func() {
			kit.Notify(t.cx, locales.Saved(t.cx))
			kit.Put(t.cx, t.budgets, saved, func(b Budget) string { return b.ID })
			t.budgets.Refetch()
		}}
}
