package browser

import (
	"bytes"
	"context"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/browser/locales"
)

// maxRuns is how many results the view keeps, since a screenshot may take megabytes.
const maxRuns = 20

// run is a page that was opened, and what was made of it.
type run struct {
	id      int
	output  Output
	request Request
	result  Result
	at      time.Time
}

// window is a size to open a page in.
type window struct{ width, height int }

var windows = []window{{1920, 1080}, {1280, 720}, {768, 1024}, {390, 844}}

func (w window) text(cx *core.Scope) string {
	size := strconv.Itoa(w.width) + " × " + strconv.Itoa(w.height)
	switch w.width {
	case 768:
		return locales.Tablet(cx, size)
	case 390:
		return locales.Phone(cx, size)
	}
	return size
}

func outputText(cx *core.Scope, o Output) string {
	switch o {
	case Screenshot:
		return locales.Screenshot(cx)
	case PDF:
		return "PDF"
	case Markdown:
		return "Markdown"
	case HTML:
		return "HTML"
	case Links:
		return locales.Links(cx)
	}
	return string(o)
}

func waitText(cx *core.Scope, w Wait) string {
	switch w {
	case Parsed:
		return locales.WaitParsed(cx)
	case Loaded:
		return locales.WaitLoaded(cx)
	case AlmostQuiet:
		return locales.WaitAlmostQuiet(cx)
	}
	return locales.WaitQuiet(cx)
}

// runForm opens a page and makes something of it. It keeps what was chosen for the next one.
func (p *page) runForm(cx *core.Scope) core.Node {
	address, output, size := core.NewSignal(cx, ""), core.NewSignal(cx, Screenshot), core.NewSignal(cx, windows[0])
	wait, selector, whole := core.NewSignal(cx, Loaded), core.NewSignal(cx, ""), core.NewSignal(cx, false)
	var outputs []ui.Option[Output]
	for _, o := range []Output{Screenshot, PDF, Markdown, HTML, Links} {
		outputs = append(outputs, ui.Option[Output]{Value: o, Label: outputText(cx, o), TestID: "output-" + string(o)})
	}
	var sizes []ui.Option[window]
	for _, w := range windows {
		sizes = append(sizes, ui.Option[window]{Value: w, Label: w.text(cx), TestID: "window-" + strconv.Itoa(w.width)})
	}
	var waits []ui.Option[Wait]
	for _, w := range []Wait{Parsed, Loaded, Quiet, AlmostQuiet} {
		waits = append(waits, ui.Option[Wait]{Value: w, Label: waitText(cx, w), TestID: "wait-" + string(w)})
	}
	wide := core.Style{Width: core.Pct(100)}
	var next *run
	return kit.Form{Open: p.opening, Title: locales.OpenPage(cx), Action: locales.Open(cx), TestID: "run-form",
		Fields: []core.Node{
			addressField(cx, address, "run-address"),
			kit.Field{Label: locales.Output(cx), Control: ui.Select[Output]{Options: outputs, Value: output.Get, OnChange: output.Set, Label: locales.Output(cx), Style: wide, TestID: "run-output"}},
			core.Show{When: func() bool { return output.Get() == Screenshot }, Then: func(cx *core.Scope) core.Node {
				return kit.Toggle{Title: locales.WholePage(cx), Value: whole, TestID: "run-whole"}
			}},
			kit.Field{Label: locales.Window(cx), Control: ui.Select[window]{Options: sizes, Value: size.Get, OnChange: size.Set, Label: locales.Window(cx), Style: wide, TestID: "run-window"}},
			kit.Field{Label: locales.WaitFor(cx), Control: ui.Select[Wait]{Options: waits, Value: wait.Get, OnChange: wait.Set, Label: locales.WaitFor(cx), Style: wide, TestID: "run-wait"}},
			kit.TextField(locales.Selector(cx), selector, ui.Input{Placeholder: "#content", TestID: "run-selector"}),
		},
		Valid: func() bool { return webAddress(address.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			o, w := output.GetUntracked(), size.GetUntracked()
			r := Request{Address: webAddress(address.GetUntracked()), Width: w.width, Height: w.height, Wait: wait.GetUntracked(), Selector: strings.TrimSpace(selector.GetUntracked()), WholePage: o == Screenshot && whole.GetUntracked()}
			return func(ctx context.Context) error {
				got, err := p.client.Run(ctx, p.AccountID, o, r)
				next = &run{output: o, request: r, result: got, at: time.Now()}
				return err
			}
		},
		Done: func() {
			p.keys++
			next.id = p.keys
			all := append([]*run{next}, p.runs.GetUntracked()...)
			p.runs.Set(all[:min(len(all), maxRuns)])
			p.push(route{run: next})
		}}
}

func (p *page) runList(cx *core.Scope) core.Node {
	table := kit.Table[*run]{TestID: "run", Label: locales.Pages(cx), Rows: p.runs.Get, Key: func(r *run) string { return strconv.Itoa(r.id) }, OnOpen: func(r *run) { p.push(route{run: r}) },
		Columns: []kit.Column[*run]{
			{Title: locales.Address(cx), Flex: 3, Text: func(r *run) string { return r.request.Address }},
			{Title: locales.Output(cx), Flex: 1, Text: func(r *run) string { return outputText(cx, r.output) }},
			{Title: locales.Window(cx), Width: 130, Wide: true, Text: func(r *run) string {
				return window{r.request.Width, r.request.Height}.text(cx)
			}},
			{Title: locales.Opened(cx), Width: 110, Trailing: true, Text: func(r *run) string { return kit.Ago(cx, r.at) }},
		}}
	return core.Show{When: func() bool { return len(p.runs.Get()) > 0 }, Then: func(*core.Scope) core.Node { return table }, Else: func(cx *core.Scope) core.Node {
		return kit.Blank{Icon: lucide.AppWindow, Title: locales.NoPages(cx), TestID: "empty"}
	}}
}

func (p *page) runPage(cx *core.Scope, key int, r *run) base.NavPage {
	name := outputText(cx, r.output)
	size := window{r.request.Width, r.request.Height}
	actions := []core.Node{}
	data, ext := r.result.Data, ""
	var body core.Node
	switch r.output {
	case Screenshot:
		ext = ".png"
		body = picture(r)
	case PDF:
		ext = ".pdf"
		body = kit.Blank{Icon: lucide.FileText, Title: "PDF, " + kit.Bytes(cx, float64(len(data))), TestID: "pdf"}
	case Links:
		ext, data = ".txt", []byte(strings.Join(r.result.Links, "\n"))
		body = p.links(cx, r.result.Links)
	default:
		language := "markdown"
		if ext = ".md"; r.output == HTML {
			ext, language = ".html", "html"
		}
		data = []byte(r.result.Text)
		if body = textBox(cx, r.result.Text, language, name); strings.TrimSpace(r.result.Text) == "" {
			body = kit.Blank{Icon: lucide.FileText, Title: locales.NothingThere(cx), TestID: "nothing"}
		}
	}
	if r.result.Data == nil {
		actions = append(actions, kit.CopyButton(cx, name, func() string { return string(data) }))
	}
	actions = append(actions, ui.Button{Text: locales.Save(cx), Variant: ui.ButtonSecondary, TestID: "save", OnPress: func() { save(cx, site(r.request.Address)+ext, data) }})
	about := func() string {
		used := length(cx, r.result.Used)
		if used != "" {
			used = locales.BrowserTime(cx, used)
		}
		return joined(name, size.text(cx), used)
	}
	return kit.Page{Title: site(r.request.Address), Back: func() { p.nav.Pop(1) }, TestID: "run-page", Body: core.VStack(ui.FillRest, head(r.request.Address, about), body), Actions: actions}.Screen(cx)
}

func save(cx *core.Scope, name string, data []byte) {
	cx.SaveFile(core.SaveOptions{Name: kit.FileName(name, "page"), Data: data}, func(_ bool, _ string, err error) { kit.Fail(cx, err) })
}

// picture shows a screenshot no larger than it is, which scrolls where it is longer than the page.
func picture(r *run) core.Node {
	style := core.Style{Width: core.Pct(100), MaxWidth: core.Pt(core.Points(r.request.Width)), BorderWidth: 1, BorderColor: ui.ColorLine, CornerRadius: ui.RadiusCard}
	img := ui.Image{Source: core.ImageSource{Data: r.result.Data}, Label: r.request.Address, ResizeMode: core.Contain, TestID: "picture", Style: style}
	if c, _, err := image.DecodeConfig(bytes.NewReader(r.result.Data)); err == nil && c.Height > 0 {
		img.AspectRatio = float32(c.Width) / float32(c.Height)
	}
	return core.Scroll{Style: ui.FillRest, Children: []core.Node{core.VStack(core.Style{Padding: core.All(kit.Gutter), AlignItems: core.AlignCenter}, img)}}
}

// links are addresses a page leads to.
func (p *page) links(cx *core.Scope, all []string) core.Node {
	query := core.NewSignal(cx, "")
	rows := func() []string {
		q := query.Get()
		return slices.DeleteFunc(slices.Clone(all), func(l string) bool { return !kit.Matches(q, l) })
	}
	empty := core.Dynamic(func(cx *core.Scope) core.Node {
		if query.Get() != "" {
			return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
		}
		return kit.Blank{Icon: lucide.Link, Title: locales.NoLinks(cx), TestID: "nothing"}
	})
	return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, query, locales.SearchLinks(cx))),
		kit.Table[string]{TestID: "link", Label: locales.Links(cx), Rows: rows, Key: func(l string) string { return l }, Empty: empty,
			Columns: []kit.Column[string]{
				{Title: locales.Address(cx), Lines: 2, Text: func(l string) string { return l }},
				{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() string) core.Node { return kit.CopyCell(cx, row, row) }},
			}})
}
