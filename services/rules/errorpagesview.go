package rules

import (
	"context"
	"errors"
	"net/url"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules/locales"
)

// errorPagesTab is the page for each kind of error, block and challenge.
type errorPagesTab struct {
	*page
	pages *core.Resource[[]ErrorPage]
	open  *core.Signal[bool]
	shown *core.Signal[ErrorPage]
	// own and address are what the dialog has.
	own     *core.Signal[bool]
	address *core.Signal[string]
	task    *kit.Task
}

func newErrorPagesTab(p *page) *errorPagesTab {
	return &errorPagesTab{page: p, open: core.NewSignal(p.cx, false), shown: core.NewSignalFunc(p.cx, ErrorPage{}, nil), own: core.NewSignal(p.cx, false), address: core.NewSignal(p.cx, ""), task: kit.NewTask(p.cx),
		pages: core.NewResource(p.cx, p.when(tabErrorPages), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]ErrorPage, error) {
			return p.client.ErrorPages(ctx, p.ZoneID)
		})}
}

func (t *errorPagesTab) loading() bool { return t.pages.Loading() }

func (t *errorPagesTab) refresh() { t.pages.Refetch() }

// errorPageName is what Cloudflare's dashboard calls a kind of page; one newer than this package goes by its description.
func errorPageName(cx *core.Scope, p ErrorPage) string {
	switch p.ID {
	case "waf_block":
		return locales.PageWafBlock(cx)
	case "ip_block":
		return locales.PageIpBlock(cx)
	case "ratelimit_block":
		return locales.PageRateBlock(cx)
	case "500_errors":
		return locales.Page500(cx)
	case "1000_errors":
		return locales.Page1000(cx)
	case "managed_challenge":
		return locales.PageManaged(cx)
	case "country_challenge":
		return locales.PageIpChallenge(cx)
	case "waf_challenge":
		return locales.PageWafChallenge(cx)
	case "basic_challenge":
		return locales.PageInteractive(cx)
	case "under_attack":
		return locales.PageNonInteractive(cx)
	}
	if p.Description != "" {
		return p.Description
	}
	return p.ID
}

func (t *errorPagesTab) view(cx *core.Scope) core.Node {
	list := kit.Async[[]ErrorPage]{Resource: t.pages, IsEmpty: func(l []ErrorPage) bool { return len(l) == 0 }, Empty: kit.Blank{Icon: lucide.FileX, Title: locales.NoErrorPages(cx), TestID: "no-error-pages"},
		Then: func(cx *core.Scope, get func() []ErrorPage) core.Node {
			return kit.Scroll(ui.FormSection{TestID: "error-pages", Children: []core.Node{core.Each(get, func(p ErrorPage) string { return p.ID }, func(cx *core.Scope, item func() ErrorPage, _ func() int) core.Node {
				return kit.Row(ui.FormRow{TitleFunc: func() string { return errorPageName(cx, item()) }, TestID: "error-page-" + core.Untracked(cx, item).ID, OnPress: func() { t.edit(core.Untracked(cx, item)) },
					DetailFunc: func() string {
						if p := item(); p.Custom {
							return p.URL
						}
						return ""
					}, Value: func() string { return whose(cx, item().Custom) }})
			})}})
		}}
	return core.VStack(ui.FillRest, list, t.form(cx))
}

func whose(cx *core.Scope, custom bool) string {
	if custom {
		return locales.OwnPage(cx)
	}
	return locales.CloudflarePage(cx)
}

func (t *errorPagesTab) edit(p ErrorPage) {
	t.shown.Set(p)
	t.own.Set(p.Custom)
	t.address.Set(p.URL)
	t.open.Set(true)
}

// webPage reports whether text is the address of a page Cloudflare can copy.
func webPage(text string) bool {
	u, err := url.Parse(text)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

func (t *errorPagesTab) form(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := t.shown.Get()
		next := func() string {
			if !t.own.Get() {
				return ""
			}
			return typed(t.address.Get(), old.URL)
		}
		fields := []core.Node{
			kit.Field{Label: locales.Page(cx), Control: ui.Select[bool]{Options: []ui.Option[bool]{{Value: false, Label: whose(cx, false)}, {Value: true, Label: whose(cx, true)}}, Value: t.own.Get, OnChange: t.own.Set, Label: locales.Page(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "error-page-kind"}},
			core.Show{When: t.own.Get, Then: func(cx *core.Scope) core.Node {
				rows := []core.Node{kit.TextField("URL", t.address, ui.Input{Placeholder: "https://" + t.zone() + "/errors/500.html", KeyboardType: core.KeyboardURL, TestID: "error-page-url"})}
				if len(old.Tokens) > 0 {
					tokens := make([]core.Node, len(old.Tokens))
					for i, token := range old.Tokens {
						tokens[i] = kit.Value(cx, locales.RequiredToken(cx), func() string { return token })
					}
					rows = append(rows, ui.FormSection{TestID: "error-page-tokens", Children: tokens})
				}
				return core.VStack(core.Style{Gap: 16}, rows...)
			}},
		}
		if old.Custom && webPage(old.URL) {
			fields = append(fields, core.Show{When: func() bool { return next() == old.URL }, Then: func(cx *core.Scope) core.Node {
				return core.HStack(core.Style{Gap: 8, RowGap: 8, Wrap: core.Wrap},
					ui.Button{Text: locales.OpenPage(cx), Icon: lucide.ExternalLink, Variant: ui.ButtonSecondary, TestID: "error-page-open", OnPress: func() { cx.OpenURL(old.URL, nil) }},
					ui.Button{Text: locales.CopyAgain(cx), Icon: lucide.RefreshCw, Variant: ui.ButtonSecondary, Busy: t.task.Busy, TestID: "error-page-again", OnPress: func() { t.copyAgain(old) }})
			}})
		}
		var saved ErrorPage
		return kit.Form{Open: t.open, Title: errorPageName(cx, old), Fields: fields, TestID: "error-page-form", Reload: t.pages.Refetch,
			Valid: func() bool {
				if t.own.Get() && !webPage(next()) {
					return false
				}
				return t.own.Get() != old.Custom || next() != old.URL && old.Custom
			},
			Submit: func() func(ctx context.Context) error {
				url := core.Untracked(cx, next)
				saved = old
				saved.Custom, saved.URL = url != "", url
				return t.set(old, url)
			},
			Done: func() {
				kit.Notify(t.cx, locales.PageSaved(t.cx))
				kit.Put(t.cx, t.pages, saved, func(p ErrorPage) string { return p.ID })
				t.pages.Refetch()
			}}
	})
}

// set is a request that puts the page at url in the place of old, unless someone else changed that meanwhile.
func (t *errorPagesTab) set(old ErrorPage, url string) func(ctx context.Context) error {
	changed := locales.PageChanged(t.cx)
	return func(ctx context.Context) error {
		now, err := t.client.ErrorPages(ctx, t.ZoneID)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(now, func(p ErrorPage) bool { return p.ID == old.ID }); i >= 0 && (now[i].Custom != old.Custom || old.Custom && now[i].URL != old.URL) {
			return errors.New(changed)
		}
		return t.client.SetErrorPage(ctx, t.ZoneID, old.ID, url)
	}
}

// copyAgain has Cloudflare copy p's page anew, which it does not do by itself when the page changes.
func (t *errorPagesTab) copyAgain(p ErrorPage) {
	t.task.Run(t.set(p, p.URL), func() {
		kit.Notify(t.cx, locales.PageSaved(t.cx))
		if t.shown.GetUntracked().ID == p.ID {
			t.open.Set(false)
		}
		t.pages.Refetch()
	})
}
