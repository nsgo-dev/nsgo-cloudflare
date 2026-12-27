package aigateway

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway/locales"
)

// customsPage is the providers the account made itself, and the dialog that adds one.
type customsPage struct {
	*overview
	cx                  *core.Scope
	confirm             *kit.Confirm
	open                *core.Signal[bool]
	name, slug, address *core.Signal[string]
}

func newCustomsPage(cx *core.Scope, o *overview) *customsPage {
	o.wantCustoms.Set(true)
	return &customsPage{overview: o, cx: cx, confirm: kit.NewConfirm(cx), open: core.NewSignal(cx, false), name: core.NewSignal(cx, ""), slug: core.NewSignal(cx, ""), address: core.NewSignal(cx, "")}
}

func (p *customsPage) add() {
	p.name.Set("")
	p.slug.Set("")
	p.address.Set("")
	p.open.Set(true)
}

func (p *customsPage) remove(one CustomProvider) {
	p.confirm.AskTyped(one.Name, locales.DeleteProviderTitle(p.cx), locales.DeleteProviderText(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) error {
		return p.client.DeleteCustomProvider(ctx, one.ID)
	}, func() {
		kit.Notify(p.cx, locales.ProviderDeleted(p.cx))
		p.customs.Refetch()
	})
}

func (p *customsPage) page(cx *core.Scope, back func()) base.NavPage {
	// Beside the whole words a phone cuts the page's own name.
	text := func() string {
		if cx.Env().Window().Width < kit.CompactWidth {
			return locales.AddShort(cx)
		}
		return locales.AddProvider(cx)
	}
	return kit.Page{Title: locales.CustomProviders(cx), Back: back, TestID: "customs-page",
		Actions: []core.Node{kit.Refresh(cx, p.customs.Loading, p.customs.Refetch), kit.DashboardMenu(cx, kit.DashAIGateway.In(p.client.accountID)), kit.New(ui.Button{TextFunc: text, Label: locales.AddProvider(cx), Icon: lucide.Plus, OnPress: p.add, TestID: "add-provider"})},
		Body: core.Group{kit.Async[[]CustomProvider]{Resource: p.customs, IsEmpty: func(l []CustomProvider) bool { return len(l) == 0 },
			Empty: kit.Blank{Icon: lucide.Plug, Title: locales.NoCustoms(cx), TestID: "no-customs"}, Then: func(cx *core.Scope, get func() []CustomProvider) core.Node {
				return kit.Scroll(core.Dynamic(func(cx *core.Scope) core.Node {
					var rows []core.Node
					for _, one := range get() {
						rows = append(rows, p.row(cx, one))
					}
					return ui.FormSection{Children: rows, TestID: "customs"}
				}))
			}}, p.form(cx), p.confirm},
	}.Screen(cx)
}

func (p *customsPage) row(cx *core.Scope, one CustomProvider) core.Node {
	parts := []string{one.Provider().Slug, one.BaseURL}
	if !one.Enabled {
		parts = append(parts, locales.Off(cx))
	}
	open, label := core.NewSignal(cx, false), locales.MoreFor(cx, one.Name)
	return ui.FormRow{Title: one.Name, Detail: strings.Join(parts, " · "), TestID: "custom-" + one.Slug,
		Control: ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: label, TestID: "custom-menu-" + one.Slug,
			Trigger: ui.Button{Icon: lucide.Ellipsis, Label: label, Variant: ui.ButtonGhost, Size: ui.SizeSmall}, Placement: core.PlaceBottom, Align: core.AlignEnd,
			Children: []core.Node{ui.MenuItem{Text: locales.DeleteProvider(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-provider", OnSelect: func() { p.remove(one) }}}}}
}

func (p *customsPage) form(cx *core.Scope) core.Node {
	text := func(s *core.Signal[string]) func() string { return func() string { return strings.TrimSpace(s.Get()) } }
	name, slug, address := text(p.name), text(p.slug), text(p.address)
	badSlug := func() bool { s := slug(); return s != "" && !ValidSlug(s) }
	badAddress := func() bool { a := address(); return a != "" && !strings.HasPrefix("https://", a) && !ValidBaseURL(a) }
	slugField := kit.TextField(locales.Slug(cx), p.slug, ui.Input{Placeholder: "acme-models", Invalid: badSlug, TestID: "provider-slug"})
	slugField.Rule = locales.SlugRule(cx)
	addressField := kit.TextField(locales.BaseURL(cx), p.address, ui.Input{Placeholder: "https://models.example.com", KeyboardType: core.KeyboardURL, Invalid: badAddress, TestID: "provider-address"})
	addressField.Rule = locales.AddressRule(cx)
	return kit.Form{Open: p.open, Title: locales.AddProviderTitle(cx), Action: locales.AddProvider(cx), TestID: "provider-form", Reload: p.customs.Refetch,
		Fields: []core.Node{
			kit.TextField(locales.Name(cx), p.name, ui.Input{AutoFocus: true, TestID: "provider-name"}),
			core.VStack(core.Style{Gap: 6}, slugField, core.Show{When: func() bool { return ValidSlug(slug()) }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return locales.SlugNote(cx, CustomProvider{Slug: slug()}.Provider().Slug) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "slug-note"}
			}}),
			addressField,
		},
		Valid: func() bool { return name() != "" && ValidSlug(slug()) && ValidBaseURL(address()) },
		Submit: func() func(ctx context.Context) error {
			name, slug, address := core.Untracked(cx, name), core.Untracked(cx, slug), core.Untracked(cx, address)
			return func(ctx context.Context) error {
				_, err := p.client.AddCustomProvider(ctx, name, slug, address)
				return err
			}
		},
		Done: func() {
			kit.Notify(p.cx, locales.ProviderAdded(p.cx))
			p.customs.Refetch()
		}}
}
