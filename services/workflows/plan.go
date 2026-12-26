package workflows

import (
	"context"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows/locales"
)

// plan is the page of what a version's code does: a tree, which a phone and a screen reader take in as well as a wide window.
func (w *workflowPage) plan(cx *core.Scope, v Version) base.NavPage {
	graph := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Node, error) {
		return w.client.Graph(ctx, w.AccountID, w.name, v.ID)
	})
	return kit.Page{Title: locales.StepsOf(cx, short(v.ID)), Back: w.back, TestID: "plan-page",
		Actions: []core.Node{kit.Refresh(cx, graph.Loading, graph.Refetch)},
		Body: kit.Async[[]Node]{Resource: graph, IsEmpty: func(l []Node) bool { return len(l) == 0 },
			Empty: kit.Blank{Icon: lucide.ListTree, Title: locales.NoGraph(cx), TestID: "no-graph"}, Then: planTree}}.Screen(cx)
}

// planTree shows nodes with all they hold open, the key of each being its place: "2.0" is the first in the third.
func planTree(cx *core.Scope, get func() []Node) core.Node {
	closed := core.NewSignalFunc(cx, map[any]bool{}, nil)
	byKey := core.NewMemoFunc(cx, func() map[any]Node {
		all := map[any]Node{}
		var add func(under string, nodes []Node)
		add = func(under string, nodes []Node) {
			for i, n := range nodes {
				key := under + strconv.Itoa(i)
				all[key] = n
				add(key+".", n.Nodes)
			}
		}
		add("", get())
		return all
	}, nil)
	within := func(under string, n int) []any {
		keys := make([]any, n)
		for i := range keys {
			keys[i] = under + strconv.Itoa(i)
		}
		return keys
	}
	return ui.Tree{TestID: "plan", Label: locales.Steps(cx), ToggleLabel: locales.Expand(cx), EstimatedSize: 48, Style: core.Style{FlexGrow: 1},
		Roots:    func() []any { return within("", len(get())) },
		Children: func(key any) []any { return within(key.(string)+".", len(byKey.Get()[key].Nodes)) },
		Expanded: func(key any) bool { return !closed.Get()[key] },
		OnExpand: func(key any, open bool) {
			next := maps.Clone(closed.GetUntracked())
			next[key] = !open
			closed.Set(next)
		},
		RowLabel: func(key any) string {
			title, detail := nodeText(cx, byKey.Get()[key])
			return strings.TrimSuffix(title+", "+detail, ", ")
		},
		Row: func(cx *core.Scope, item ui.TreeItem) core.Node {
			node := func() Node { return byKey.Get()[item.Key()] }
			detail := func() string { _, d := nodeText(cx, node()); return d }
			return core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Padding: core.Symmetric(6, 0)},
				core.Icon{SVGFunc: func() *core.SVG { return nodeIcon(node().Type)() }, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink, Color: core.ColorTextMuted}},
				core.VStack(core.Style{Gap: 1, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					core.Text{ContentFunc: func() string { t, _ := nodeText(cx, node()); return t }, MaxLines: 2, Style: ui.TypeLabel},
					core.Show{When: func() bool { return detail() != "" }, Then: func(*core.Scope) core.Node {
						return core.Text{ContentFunc: detail, MaxLines: 2, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})}
					}}))
		}}
}

func nodeIcon(t NodeType) func() *core.SVG {
	switch t {
	case NodeSleep, NodeSleepUntil:
		return lucide.Moon
	case NodeWait:
		return lucide.Hourglass
	case NodeLoop:
		return lucide.Repeat
	case NodeParallel:
		return lucide.Rows3
	case NodeIf, NodeSwitch, NodeBranch:
		return lucide.Split
	case NodeTry, NodeCatch, NodeFinally:
		return lucide.Shield
	case NodeCall:
		return lucide.SquareFunction
	case NodeBreak:
		return lucide.CornerDownLeft
	}
	return lucide.Footprints
}

// nodeText is what a node does, and what more there is to say of it.
func nodeText(cx *core.Scope, n Node) (title, detail string) {
	join := func(parts ...string) string {
		var said []string
		for _, p := range parts {
			if p != "" {
				said = append(said, p)
			}
		}
		return strings.Join(said, " · ")
	}
	length := func(s string) string {
		if s == "" {
			return ""
		}
		return configured(cx, s)
	}
	named := func(detail string) (string, string) {
		if n.Name == "" {
			return detail, ""
		}
		return n.Name, detail
	}
	switch n.Type {
	case NodeDo, NodeRunner, NodeDynamic:
		tries := ""
		if n.Retry != nil {
			tries = locales.TriedAgain(cx, n.Retry.Limit)
		}
		return named(join(locales.Step(cx), oneLine(n.Command), tries))
	case NodeSleep:
		return named(join(locales.Sleep(cx), length(n.Duration)))
	case NodeSleepUntil:
		until := n.Until
		if at, err := time.Parse(time.RFC3339, until); err == nil {
			until = kit.Time(cx, at)
		}
		return named(join(locales.Sleep(cx), locales.Until(cx, until)))
	case NodeWait:
		most := length(n.Duration)
		if most != "" {
			most = locales.AtMost(cx, most)
		}
		return named(join(locales.Wait(cx), n.Event, most))
	case NodeLoop:
		return locales.Loop(cx), ""
	case NodeParallel:
		switch n.Kind {
		case "any":
			return locales.Parallel(cx), locales.UntilOneSucceeds(cx)
		case "race":
			return locales.Parallel(cx), locales.UntilOneEnds(cx)
		case "all_settled":
			return locales.Parallel(cx), locales.EvenIfSomeFail(cx)
		}
		return locales.Parallel(cx), ""
	case NodeIf:
		return locales.Condition(cx), ""
	case NodeSwitch:
		return locales.ConditionOn(cx, oneLine(n.Name)), ""
	case NodeBranch:
		if n.Condition == "" {
			return locales.Otherwise(cx), ""
		}
		return locales.When(cx, oneLine(n.Condition)), ""
	case NodeTry:
		return locales.Try(cx), ""
	case NodeCatch:
		return locales.OnFailure(cx), ""
	case NodeFinally:
		return locales.InAnyCase(cx), ""
	case NodeCall:
		return n.Name, locales.FunctionCall(cx)
	case NodeBreak:
		if n.Kind == "return" {
			return locales.EndsHere(cx), ""
		}
		return locales.LeavesLoop(cx), ""
	}
	return named(string(n.Type))
}
