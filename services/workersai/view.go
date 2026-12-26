package workersai

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workersai/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists Cloudflare's models and opens each in a playground made for its task. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the model of this name, such as "@cf/meta/llama-3.3-70b-instruct-fp8-fast", over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the catalogue's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

func (v View) build(cx *core.Scope) core.Node {
	view := cx
	client := NewClient(v.Session, v.AccountID)
	list := &catalogue{cx: cx, account: v.AccountID, query: core.NewSignal(cx, ""), task: core.NewSignal(cx, "")}
	list.models = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Model, error) { return client.Models(ctx) })
	// The stack holds models; the catalogue is the one without a name.
	nav := base.NewNav(cx, Model{})
	list.open = nav.Push
	// A playground outlives its page, so that looking at another model loses no answers.
	playgrounds := map[string]*playground{}
	kit.Hold(cx, func() bool {
		for _, p := range playgrounds {
			if len(p.runs.GetUntracked()) > 0 {
				return true
			}
		}
		return false
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), nav, kit.Listed(list.models, func(m Model) Model { return m }), func(m Model) kit.Item { return kit.Item{ID: m.Name, Name: m.Name} })
	return nav.Stack(ui.FillRest, func(cx *core.Scope, m Model, _ func() int) base.NavPage {
		if m.Name != "" {
			p := playgrounds[m.Name]
			if p == nil {
				view.Run(func() { p = newPlayground(view, client, m) })
				playgrounds[m.Name] = p
			}
			return p.page(cx, func() { nav.Pop(1) })
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return list.page(cx)
	})
}

// catalogue is the list of models and its filters.
type catalogue struct {
	cx          *core.Scope
	account     string
	models      *core.Resource[[]Model]
	query, task *core.Signal[string]
	open        func(Model)
}

func (c *catalogue) page(cx *core.Scope) base.NavPage {
	return kit.Page{Title: locales.Title(cx), TestID: "workersai", Actions: []core.Node{kit.Refresh(cx, c.models.Loading, c.models.Refetch), kit.DashboardMenu(cx, kit.DashWorkersAI.In(c.account))},
		Body: kit.Async[[]Model]{Resource: c.models, IsEmpty: func(l []Model) bool { return len(l) == 0 },
			Empty: kit.Blank{Icon: lucide.BrainCircuit, Title: locales.None(cx), TestID: "empty"}, Then: c.table},
	}.Screen(cx)
}

func (c *catalogue) table(cx *core.Scope, get func() []Model) core.Node {
	shown := func() []Model {
		q, task := c.query.Get(), c.task.Get()
		all := get()
		m := kit.NewMatcher(q)
		if m.Empty() && task == "" {
			return all
		}
		var out []Model
		for _, item := range all {
			if task != "" && item.Task != task {
				continue
			}
			if m.Match(item.Name, item.Description, taskName(cx, item.Task)) || m.MatchSlice(skills(cx, item)) {
				out = append(out, item)
			}
		}
		return out
	}
	tasks := func() []ui.Option[string] {
		options := []ui.Option[string]{}
		for _, m := range get() {
			if !slices.ContainsFunc(options, func(o ui.Option[string]) bool { return o.Value == m.Task }) {
				options = append(options, ui.Option[string]{Value: m.Task, Label: taskName(cx, m.Task)})
			}
		}
		slices.SortFunc(options, func(a, b ui.Option[string]) int { return strings.Compare(a.Label, b.Label) })
		return append([]ui.Option[string]{{Label: locales.AllTasks(cx)}}, options...)
	}
	return core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, c.query, locales.Filter(cx)),
			ui.Select[string]{OptionsFunc: tasks, Value: c.task.Get, OnChange: c.task.Set, Label: locales.Task(cx), Style: core.Style{Width: core.Pt(170)}, TestID: "task-filter"}),
		kit.Table[Model]{TestID: "model", Label: locales.Title(cx), Rows: shown, Key: func(m Model) string { return m.ID }, OnOpen: c.open,
			Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
			Columns: []kit.Column[Model]{
				{Title: locales.Model(cx), Flex: 3, Text: func(m Model) string { return strings.Trim(m.Short()+", "+m.Description, ", ") }, Cell: func(_ *core.Scope, row func() Model) core.Node {
					return core.VStack(core.Style{Gap: 1, MinWidth: core.Pt(0)},
						core.Text{ContentFunc: func() string { return row().Short() }, MaxLines: 1, Style: ui.TypeLabel},
						core.Text{ContentFunc: func() string { return row().Description }, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})})
				}},
				{Title: locales.Task(cx), Width: 160, Text: func(m Model) string { return taskName(cx, m.Task) }},
				{Title: locales.Context(cx), Width: 72, End: true, Wide: true, Text: func(m Model) string { return contextText(cx, m) }},
				{Title: locales.Price(cx), Width: 276, End: true, Text: func(m Model) string { return priceText(cx, m) }},
			}},
	)
}

// contextText is how many tokens m reads, empty when the catalogue does not say.
func contextText(cx *core.Scope, m Model) string {
	if m.ContextWindow == 0 {
		return ""
	}
	return kit.Count(cx, float64(m.ContextWindow))
}

// taskName is the catalogue's name of a task in the user's language, and its own where that is not known here.
func taskName(cx *core.Scope, task string) string {
	switch task {
	case "Text Generation":
		return locales.TaskText(cx)
	case "Text-to-Image":
		return locales.TaskImage(cx)
	case "Text Embeddings":
		return locales.TaskEmbed(cx)
	case "Multimodal Embeddings":
		return locales.TaskEmbedAny(cx)
	case "Translation":
		return locales.TaskTranslate(cx)
	case "Text Classification":
		return locales.TaskClassify(cx)
	case "Summarization":
		return locales.TaskSummarize(cx)
	case "Automatic Speech Recognition":
		return locales.TaskTranscribe(cx)
	case "Text-to-Speech":
		return locales.TaskSpeak(cx)
	case "Image-to-Text":
		return locales.TaskDescribe(cx)
	case "Image Classification":
		return locales.TaskClassifyImage(cx)
	case "Object Detection":
		return locales.TaskDetect(cx)
	}
	return task
}

// skills are the names of what m can do beyond its task.
func skills(cx *core.Scope, m Model) []string {
	var out []string
	add := func(on bool, name func(*core.Scope) string) {
		if on {
			out = append(out, name(cx))
		}
	}
	add(m.FunctionCalling, locales.SkillFunctions)
	add(m.Reasoning, locales.SkillReasoning)
	add(m.Vision, locales.SkillVision)
	add(m.Batch, locales.SkillBatch)
	add(m.LoRA, locales.SkillLora)
	add(m.Realtime, locales.SkillRealtime)
	add(m.PaidOnly, locales.SkillPaid)
	return out
}

// amount writes a price with every digit it has, since most are fractions of a cent.
func amount(p Price) string {
	text := strconv.FormatFloat(p.Amount, 'f', -1, 64)
	if p.Currency == "USD" || p.Currency == "" {
		return "$" + text
	}
	return text + " " + p.Currency
}

// The units the catalogue's prices have.
const (
	unitInput        = "per M input tokens"
	unitOutput       = "per M output tokens"
	unitCached       = "per M cached input tokens"
	unitMinute       = "per audio minute"
	unitMinuteStream = "per audio minute (websocket)"
	unitCharacters   = "per 1k characters"
	unitTile         = "per 512 by 512 tile"
	unitStep         = "per step"
	unitRequest      = "per inference request"
)

// unitName is a price's unit in the user's language, and the catalogue's own words where it is not known here.
func unitName(cx *core.Scope, unit string) string {
	switch unit {
	case unitInput:
		return locales.UnitInput(cx)
	case unitOutput:
		return locales.UnitOutput(cx)
	case unitCached:
		return locales.UnitCached(cx)
	case unitMinute:
		return locales.UnitMinute(cx)
	case unitMinuteStream:
		return locales.UnitMinuteStream(cx)
	case unitCharacters:
		return locales.UnitCharacters(cx)
	case unitTile:
		return locales.UnitTile(cx)
	case unitStep:
		return locales.UnitStep(cx)
	case unitRequest:
		return locales.UnitRequest(cx)
	}
	return unit
}

// priceText is m's price in a table's cell: what a million tokens in and out cost, or its first price.
func priceText(cx *core.Scope, m Model) string {
	find := func(unit string) string {
		if i := slices.IndexFunc(m.Prices, func(p Price) bool { return p.Unit == unit }); i >= 0 {
			return amount(m.Prices[i])
		}
		return ""
	}
	in, out := find(unitInput), find(unitOutput)
	switch {
	case in != "" && out != "":
		return locales.PriceBoth(cx, in, out)
	case in != "":
		return locales.PriceIn(cx, in)
	case len(m.Prices) > 0:
		return amount(m.Prices[0]) + " " + unitName(cx, m.Prices[0].Unit)
	}
	return ""
}

// percent writes a score from 0 to 1 as a percentage.
func percent(cx *core.Scope, score float64) string {
	return i18n.FormatNumberSkeleton(cx.Env().Language(), score, "percent .0")
}
