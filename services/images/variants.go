package images

import (
	"context"
	"errors"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/images/locales"
)

// public is the variant every account has, which cannot be deleted.
const public = "public"

// maxSide is the largest side of a variant.
const maxSide = 12000

func (p *page) variantList(cx *core.Scope) core.Node {
	return kit.Async[[]Variant]{Resource: p.variants, IsEmpty: func(l []Variant) bool { return len(l) == 0 }, Empty: kit.Blank{Icon: lucide.Proportions, Title: locales.NoVariants(cx), TestID: "no-variants"},
		Then: func(cx *core.Scope, get func() []Variant) core.Node {
			return kit.Table[Variant]{TestID: "variant", Label: locales.Variants(cx), Rows: get, Key: func(v Variant) string { return v.ID }, OnOpen: p.form.show,
				Columns: []kit.Column[Variant]{
					{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(v Variant) string { return v.ID }), Text: func(v Variant) string { return v.ID }},
					{Title: locales.Fit(cx), Flex: 2, Compare: kit.ByText(func(v Variant) string { return fitText(cx, v.Fit) }), Text: func(v Variant) string { return fitText(cx, v.Fit) }},
					{Title: locales.Size(cx), Width: 120, Trailing: true, Compare: kit.ByNumber(func(v Variant) int { return v.Width * v.Height }), Text: func(v Variant) string { return sizeText(cx, v) }},
					{Title: locales.PrivateImages(cx), Width: 130, Wide: true, Text: func(v Variant) string {
						if v.Public {
							return locales.ForEveryone(cx)
						}
						return locales.Signed(cx)
					}},
				}}
		}}
}

func sizeText(cx *core.Scope, v Variant) string {
	return kit.Count(cx, float64(v.Width)) + " × " + kit.Count(cx, float64(v.Height))
}

func fitText(cx *core.Scope, f Fit) string {
	switch f {
	case ScaleDown:
		return locales.ScaleDown(cx)
	case Contain:
		return locales.Contain(cx)
	case Pad:
		return locales.Pad(cx)
	case Cover:
		return locales.Cover(cx)
	case Crop:
		return locales.Crop(cx)
	}
	return string(f)
}

// variantForm adds a variant, or edits and deletes one.
type variantForm struct {
	*page
	open          *core.Signal[bool]
	old           *core.Signal[Variant]
	name          *core.Signal[string]
	fit           *core.Signal[Fit]
	keep          *core.Signal[Keep]
	width, height *core.Signal[float64]
	public        *core.Signal[bool]
}

func newVariantForm(p *page) *variantForm {
	cx := p.cx
	return &variantForm{page: p, open: core.NewSignal(cx, false), old: core.NewSignalFunc(cx, Variant{}, nil), name: core.NewSignal(cx, ""), fit: core.NewSignal(cx, ScaleDown), keep: core.NewSignal(cx, KeepNone), width: core.NewSignal(cx, 0.0), height: core.NewSignal(cx, 0.0), public: core.NewSignal(cx, false)}
}

// show opens the form on v, a new variant while it has no ID.
func (f *variantForm) show(v Variant) {
	f.old.Set(v)
	f.name.Set(v.ID)
	f.fit.Set(v.Fit)
	f.keep.Set(v.Keep)
	f.width.Set(float64(v.Width))
	f.height.Set(float64(v.Height))
	f.public.Set(v.Public)
	f.open.Set(true)
}

// filled is the variant the fields say.
func (f *variantForm) filled() Variant {
	v := f.old.Get()
	v.ID, v.Fit, v.Keep, v.Width, v.Height, v.Public = strings.TrimSpace(f.name.Get()), f.fit.Get(), f.keep.Get(), int(f.width.Get()), int(f.height.Get()), f.public.Get()
	return v
}

// same reports whether the form has nothing to change in a to make b of it.
func same(a, b Variant) bool {
	return a.Fit == b.Fit && a.Keep == b.Keep && a.Width == b.Width && a.Height == b.Height && a.Public == b.Public
}

func (f *variantForm) render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := f.old.Get()
		full := core.Style{Width: core.Pct(100)}
		side := func(label string, s *core.Signal[float64], id string) core.Node {
			return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}, Children: []core.Node{
				kit.Field{Label: label, Control: ui.NumberInput{Label: label, Value: s.Get, OnChange: s.Set, Min: 1, Max: maxSide, Step: 1, Precision: 1, Style: full, TestID: id}}}}
		}
		var fits []ui.Option[Fit]
		for _, fit := range []Fit{ScaleDown, Contain, Pad, Cover, Crop} {
			fits = append(fits, ui.Option[Fit]{Value: fit, Label: fitText(cx, fit), TestID: "fit-" + string(fit)})
		}
		fields := []core.Node{
			kit.Field{Label: locales.Fit(cx), Control: ui.Select[Fit]{Options: fits, Value: f.fit.Get, OnChange: f.fit.Set, Label: locales.Fit(cx), Style: full, TestID: "variant-fit"}},
			core.HStack(core.Style{Gap: 12}, side(locales.Width(cx), f.width, "variant-width"), side(locales.Height(cx), f.height, "variant-height")),
			kit.Field{Label: locales.FileMetadata(cx), Control: ui.Select[Keep]{Options: []ui.Option[Keep]{{Value: KeepNone, Label: locales.KeepNone(cx)}, {Value: KeepCopyright, Label: locales.KeepCopyright(cx)}, {Value: KeepAll, Label: locales.KeepAll(cx)}},
				Value: f.keep.Get, OnChange: f.keep.Set, Label: locales.FileMetadata(cx), Style: full, TestID: "variant-metadata"}},
			ui.FormRow{Title: locales.AlwaysPublic(cx), Detail: locales.AlwaysPublicText(cx), Control: ui.Switch{Label: locales.AlwaysPublic(cx), Checked: f.public.Get, OnChange: f.public.Set, TestID: "variant-open"}},
		}
		form := kit.Form{Open: f.open, Title: old.ID, TestID: "variant-form", Reload: f.variants.Refetch, Fields: fields,
			Valid: func() bool { return !same(old, f.filled()) },
			Submit: func() func(ctx context.Context) error {
				next, elsewhere := core.Untracked(cx, f.filled), errors.New(locales.VariantChanged(cx))
				return func(ctx context.Context) error {
					return f.client.EditVariant(ctx, f.AccountID, old.ID, func(now *Variant) error {
						if !same(*now, old) {
							return elsewhere
						}
						now.Fit, now.Keep, now.Width, now.Height, now.Public = next.Fit, next.Keep, next.Width, next.Height, next.Public
						return nil
					})
				}
			},
			Done: func() {
				kit.Notify(f.cx, locales.VariantSaved(f.cx))
				f.variants.Refetch()
			}}
		if old.ID == "" {
			form.Title, form.Action = locales.AddVariant(cx), locales.Create(cx)
			form.Fields = append([]core.Node{kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: true, Placeholder: "thumbnail", TestID: "variant-name"})}, fields...)
			form.Valid = func() bool { return strings.TrimSpace(f.name.Get()) != "" }
			form.Submit = func() func(ctx context.Context) error {
				v := core.Untracked(cx, f.filled)
				return func(ctx context.Context) error { return f.client.CreateVariant(ctx, f.AccountID, v) }
			}
		} else if old.ID != public {
			form.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "delete-variant", OnPress: func() {
				f.open.Set(false)
				f.delete(old.ID)
			}}
		}
		return form
	})
}

func (f *variantForm) delete(id string) {
	f.confirm.AskTyped(id, locales.DeleteTitle(f.cx, id), locales.DeleteVariantText(f.cx), kit.DeleteLabel(f.cx),
		func(ctx context.Context) error { return f.client.DeleteVariant(ctx, f.AccountID, id) }, func() {
			kit.Notify(f.cx, locales.VariantDeleted(f.cx))
			f.variants.Refetch()
		})
}
