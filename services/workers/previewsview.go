package workers

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// previewList is the page of a script's previews.
func (p *page) previewList(cx *core.Scope, r route) base.NavPage {
	s := p.open[r.script]
	return kit.Page{Title: locales.Previews(cx), Back: func() { p.nav.Pop(1) }, TestID: "previews",
		Actions: []core.Node{kit.Refresh(cx, s.previews.Loading, s.previews.Refetch), kit.DashboardMenu(cx, kit.DashWorker.In(p.AccountID, r.script))},
		Body: kit.Async[[]Preview]{Resource: s.previews, IsEmpty: func(l []Preview) bool { return len(l) == 0 },
			Empty: kit.Blank{Icon: lucide.GitBranch, Title: locales.NoPreviews(cx), TestID: "no-previews"}, Then: func(cx *core.Scope, get func() []Preview) core.Node {
				return kit.Table[Preview]{TestID: "preview", Label: locales.Previews(cx), Rows: get, Key: func(v Preview) string { return v.ID }, OnOpen: func(v Preview) { p.nav.Push(route{script: r.script, preview: &v}) },
					Columns: []kit.Column[Preview]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(v Preview) string { return v.Name }), Text: func(v Preview) string { return v.Name }},
						{Title: locales.Url(cx), Flex: 3, Text: func(v Preview) string { return firstHost(v.URLs) }},
						{Title: locales.Deployed(cx), Width: 110, Trailing: true, End: true, Compare: kit.ByTime(func(v Preview) time.Time { return v.Deployed }), Text: func(v Preview) string { return kit.Ago(cx, v.Deployed) }},
					}}
			}}}.Screen(cx)
}

// firstHost is the first of urls as people read it.
func firstHost(urls []string) string {
	if len(urls) == 0 {
		return ""
	}
	return strings.TrimPrefix(urls[0], "https://")
}

// preview is the page of one of a script's previews: its addresses and its deployments.
func (p *page) preview(cx *core.Scope, r route) base.NavPage {
	s, v, confirm := p.open[r.script], *r.preview, kit.NewConfirm(cx)
	deployments := kit.NewResource(cx, p.Session, p.AccountID+"/"+r.script+"/"+v.ID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]PreviewDeployment, error) {
		return p.client.PreviewDeployments(ctx, p.AccountID, r.script, v.ID)
	})
	remove := func() {
		confirm.AskTyped(v.Name, locales.DeleteTitle(cx, v.Name), locales.DeletePreviewText(cx), kit.DeleteLabel(cx), func(ctx context.Context) error {
			return p.client.DeletePreview(ctx, p.AccountID, r.script, v.ID)
		}, func() {
			kit.Notify(p.cx, locales.PreviewDeleted(p.cx))
			s.previews.Refetch()
			p.nav.Remove(func(o route) bool { return o.preview == r.preview })
		})
	}
	// address is a row for each of urls, titled once.
	address := func(cx *core.Scope, title string, urls []string) core.Node {
		rows := core.Group{}
		for i, url := range urls {
			host := func() string { return strings.TrimPrefix(url, "https://") }
			row := ui.FormRow{Title: title, DetailFunc: host, TestID: "preview-url-" + strconv.Itoa(i+1), Control: kit.Shared(cx, host(), func() string { return url })}
			if secure(url) {
				row.Control = core.HStack(core.Style{Gap: 2}, row.Control, visit(cx, host))
			}
			rows = append(rows, row)
		}
		return rows
	}
	return kit.Page{Title: v.Name, Back: func() { p.nav.Pop(1) }, TestID: "preview-page",
		Actions: []core.Node{kit.Refresh(cx, deployments.Loading, deployments.Refetch), kit.More(core.NewSignal(cx, false), locales.More(cx), kit.InDashboard(cx, kit.DashWorker.In(p.AccountID, r.script)),
			ui.MenuItem{Text: locales.DeletePreview(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-preview", OnSelect: remove})},
		Body: core.Group{kit.Scroll(
			ui.FormSection{Children: append(core.Group{address(cx, locales.Url(cx), v.URLs)}, about([2]string{locales.Created(cx), kit.Time(cx, v.Created)}, [2]string{locales.Tags(cx), strings.Join(v.Tags, ", ")})...), TestID: "preview-facts"},
			kit.Async[[]PreviewDeployment]{Resource: deployments, Then: func(cx *core.Scope, get func() []PreviewDeployment) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					rows := core.Group{}
					for _, d := range get() {
						var says []string
						for _, one := range []string{firstHost(d.URLs), d.Author, d.Source, kit.Time(cx, d.Created)} {
							if one != "" {
								says = append(says, one)
							}
						}
						row := ui.FormRow{Title: "#" + strconv.Itoa(d.Number), Detail: strings.Join(says, " · "), TestID: "preview-deployment-" + strconv.Itoa(d.Number)}
						if len(d.URLs) > 0 && secure(d.URLs[0]) {
							host := func() string { return firstHost(d.URLs) }
							row.Control = core.HStack(core.Style{Gap: 2}, kit.Shared(cx, host(), func() string { return d.URLs[0] }), visit(cx, host))
						}
						rows = append(rows, row)
					}
					if len(rows) == 0 {
						rows = append(rows, ui.FormRow{Title: locales.NoDeployments(cx), TestID: "no-preview-deployments"})
					}
					return ui.FormSection{Title: locales.Deployments(cx), Children: rows, TestID: "preview-deployments"}
				})
			}}), confirm},
	}.Screen(cx)
}
