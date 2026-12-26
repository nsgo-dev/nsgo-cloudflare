package audit

import (
	"bytes"
	"context"
	"io"
	"os"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/audit/locales"
)

// exportMenu offers what the list's filter finds as a file.
func (p *page) exportMenu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	none := func() bool {
		b, ok := p.first.Get()
		return !ok || p.first.Loading() || p.first.State() == core.ResourceErrored || len(b.page.Entries) == 0 || p.exporting.Busy()
	}
	return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: locales.Export(cx), TestID: "export",
		Trigger: ui.Button{Icon: lucide.Download, Label: locales.Export(cx), Variant: ui.ButtonGhost}, Placement: core.PlaceBottom, Align: core.AlignEnd,
		Children: []core.Node{
			ui.MenuItem{Text: locales.ExportCsv(cx), Disabled: none, OnSelect: func() { p.export(CSV) }, TestID: "export-csv"},
			ui.MenuItem{Text: locales.ExportJson(cx), Disabled: none, OnSelect: func() { p.export(JSON) }, TestID: "export-json"},
		}}
}

// progress says how far an export is, under whichever page shows, and stops it.
func (p *page) progress(*core.Scope) core.Node {
	return core.Show{When: p.exporting.Busy, Then: func(cx *core.Scope) core.Node {
		text := func() string { return locales.Exporting(cx, p.exported.Get()) }
		return core.HStack(core.Style{Gap: 10, AlignItems: core.AlignCenter, Padding: core.Symmetric(6, kit.Gutter), PaddingEnv: core.EnvEdges{Bottom: core.EnvSafeArea}, Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine, Background: ui.ColorInset, FlexShrink: core.NoShrink},
			ui.Spinner{Size: 14},
			core.View{Role: core.RoleStatus, Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, TestID: "exporting", Children: []core.Node{core.Text{ContentFunc: text, MaxLines: 1, Style: ui.TypeBody}}},
			ui.Button{Text: locales.Stop(cx), Variant: ui.ButtonGhost, Size: ui.SizeSmall, OnPress: func() { p.exporting.Stop() }, TestID: "export-stop"})
	}}
}

// export writes every entry the list's filter finds, also those the list has not come to, and then asks where to keep the file. It goes on while an entry shows.
func (p *page) export(format Format) {
	if p.exporting.Busy() {
		return
	}
	f := core.Untracked(p.cx, func() Filter { b, _ := p.first.Get(); return b.filter })
	days := func(t time.Time) string { return t.Local().Format(time.DateOnly) }
	// The filter's end may be the midnight after its last day.
	file := core.SaveOptions{Name: "audit-" + days(f.Since) + "-" + days(f.Before.Add(-time.Second)) + "." + string(format), MIME: map[Format]string{CSV: "text/csv", JSON: "application/json"}[format]}
	dir := p.cx.CacheDir()
	p.exported.Set(0)
	var page context.Context
	p.cx.Run(func() { page = p.cx.Context() })
	// handed keeps the file from going with the page, once somebody else removes it.
	handed := func() bool { return true }
	stopped := false
	p.exporting.Ends = kit.TellEnd(p.cx, kit.Exporting, func() string { return file.Name })
	p.exporting.Run(func(ctx context.Context) error {
		write := func(w io.Writer) error {
			return p.client.Export(ctx, p.AccountID, f, format, w, func(n int) {
				p.cx.Post(func() {
					if ctx.Err() == nil {
						p.exported.Set(n)
					}
				})
			})
		}
		if dir == "" {
			// The web keeps no files.
			var b bytes.Buffer
			err := write(&b)
			file.Data = b.Bytes()
			return err
		}
		path, err := exportTo(dir, "audit-export-*."+string(format), write)
		file.Path = path
		if err == nil {
			// A page left from here on never hears of the file.
			handed = context.AfterFunc(page, func() { _ = os.Remove(path) })
		}
		stopped = ctx.Err() != nil
		return err
	}, func() {
		handed()
		remove := func() {
			if file.Path != "" {
				_ = os.Remove(file.Path)
			}
		}
		if stopped {
			remove()
			return
		}
		p.cx.SaveFile(file, func(_ bool, _ string, err error) {
			remove()
			kit.Fail(p.cx, err)
		})
	})
}

// exportTo writes what write does to a new file in dir named after pattern, which it leaves nothing of when that fails.
func exportTo(dir, pattern string, write func(io.Writer) error) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	err = write(f)
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
