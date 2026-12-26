package aisearch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/chat"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aisearch/locales"
)

// What the playground does with a question: have the instance's model answer it, or show what the instance finds for it.
const (
	modeChat   = "chat"
	modeSearch = "search"
)

// playground is a transcript of what an instance was asked.
type playground struct {
	p     *page
	cx    *core.Scope
	ref   Ref
	state *chat.ConversationState
	// runs are the questions so far, the last one the newest.
	runs        *core.Signal[[]*run]
	next        int
	draft, mode *core.Signal[string]
	// chunk is the one whose dialog shows while reading holds.
	chunk   *core.Signal[Chunk]
	reading *core.Signal[bool]
}

// run is one question with its answer. Its signals change on the graph's goroutine alone.
type run struct {
	id           int
	prompt, mode string
	// messages are what a chat's prompt was sent with, for Retry to send again.
	messages []Message
	cancel   context.CancelFunc

	status *core.Signal[chat.Status]
	text   *core.Signal[string]
	chunks *core.Signal[[]Chunk]
	cut    *core.Signal[bool]
	took   *core.Signal[time.Duration]
	err    *core.Signal[error]
}

// newPlayground returns the playground of the instance r, which keeps its runs as long as the view lives.
func newPlayground(p *page, r Ref) *playground {
	cx := p.cx
	return &playground{p: p, cx: cx, ref: r, state: chat.NewConversationState(cx), runs: core.NewSignalFunc[[]*run](cx, nil, nil), draft: core.NewSignal(cx, ""), mode: core.NewSignal(cx, modeChat),
		chunk: core.NewSignal(cx, Chunk{}), reading: core.NewSignal(cx, false)}
}

// readingWidth caps the transcript's lines and the composer under them.
const readingWidth core.Points = 720

// render is the runs over what starts the next one.
func (g *playground) render(cx *core.Scope) core.Node {
	modes := []ui.Option[string]{{Value: modeChat, Label: locales.Chat(cx), TestID: "mode-chat"}, {Value: modeSearch, Label: locales.Search(cx), TestID: "mode-search"}}
	return core.VStack(ui.FillRest,
		core.Show{When: func() bool { return len(g.runs.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return chat.Conversation{State: g.state, JumpLabel: locales.Latest(cx), ContentWidth: readingWidth, TestID: "transcript", Children: []core.Node{
				core.Each(g.runs.Get, func(r *run) int { return r.id }, func(cx *core.Scope, item func() *run, _ func() int) core.Node {
					return g.turn(core.Untracked(cx, item))
				}),
			}}
		}, Else: func(cx *core.Scope) core.Node {
			return kit.Blank{Icon: lucide.MessageSquare, Title: locales.Invite(cx), TestID: "blank"}
		}},
		core.VStack(core.Style{Padding: core.Edges{Top: 4, Right: 16, Bottom: 16, Left: 16}, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink},
			core.VStack(core.Style{Width: core.Pct(100), MaxWidth: core.Pt(readingWidth)},
				chat.Composer{Draft: g.draft.Get, OnDraftChange: g.draft.Set, Label: locales.Question(cx), Placeholder: locales.Question(cx), SendLabel: locales.Send(cx), StopLabel: locales.Stop(cx), AutoFocus: !ui.Touch(cx), TestID: "composer",
					Running: g.running, OnStop: g.stop, OnSend: g.send, SendDisabled: g.running, Accessory: func(cx *core.Scope) core.Node {
						return ui.Tabs[string]{Variant: ui.TabsSegmented, Value: g.mode.Get, OnChange: g.mode.Set, Label: locales.Mode(cx), Options: modes, TestID: "mode"}
					}})),
		kit.Info{Open: g.reading, Title: locales.Passage(cx), TestID: "chunk-info", Children: []core.Node{tall(cx, core.Dynamic(func(cx *core.Scope) core.Node {
			c := g.chunk.Get()
			return core.VStack(core.Style{Gap: 16}, ui.FormSection{Children: []core.Node{
				kit.Value(cx, locales.Item(cx), func() string { return c.Key }),
				ui.FormRow{Title: locales.Score(cx), Value: func() string { return score(cx, c.Score) }},
			}}, core.Text{Content: c.Text, Selectable: core.SelectableOn, Style: ui.TypeBody, TestID: "chunk-text"})
		}))}},
	)
}

// clearButton forgets the transcript, which nothing else keeps.
func (g *playground) clearButton(*core.Scope) core.Node {
	return core.Show{When: func() bool { return len(g.runs.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		return ui.IconButton{Icon: lucide.Eraser, Label: locales.Clear(cx), TestID: "clear", OnPress: func() {
			g.p.confirm.Ask(locales.ClearTitle(g.cx), locales.ClearText(g.cx), locales.Clear(g.cx), func(context.Context) error { return nil }, func() {
				g.stop()
				g.runs.Set(nil)
				g.state.JumpToLatest()
			})
		}}
	}}
}

func (g *playground) last() *run {
	if runs := g.runs.Get(); len(runs) > 0 {
		return runs[len(runs)-1]
	}
	return nil
}

func (g *playground) running() bool {
	r := g.last()
	return r != nil && r.status.Get() == chat.Running
}

func (g *playground) stop() {
	if r := core.Untracked(g.cx, g.last); r != nil {
		r.cancel()
	}
}

// send asks what the draft says.
func (g *playground) send() {
	prompt := strings.TrimSpace(g.draft.GetUntracked())
	if prompt == "" {
		return
	}
	cx := g.cx
	g.next++
	r := &run{id: g.next, prompt: prompt, mode: g.mode.GetUntracked(), status: core.NewSignal(cx, chat.Running), text: core.NewSignal(cx, ""), chunks: core.NewSignalFunc[[]Chunk](cx, nil, nil), cut: core.NewSignal(cx, false), took: core.NewSignal(cx, time.Duration(0)), err: core.NewSignal[error](cx, nil)}
	if r.mode == modeChat {
		r.messages = append(g.history(), Message{Role: "user", Content: prompt})
	}
	g.draft.Set("")
	g.runs.Set(append(slices.Clone(g.runs.GetUntracked()), r))
	g.state.JumpToLatest()
	g.execute(r)
}

// history is the chat so far, without the turns that failed.
func (g *playground) history() []Message {
	var out []Message
	for _, r := range g.runs.GetUntracked() {
		if text := r.text.GetUntracked(); text != "" {
			out = append(out, Message{Role: "user", Content: r.prompt}, Message{Role: "assistant", Content: text})
		}
	}
	return out
}

func (g *playground) retry(r *run) {
	r.status.Set(chat.Running)
	r.text.Set("")
	r.chunks.Set(nil)
	r.cut.Set(false)
	r.err.Set(nil)
	g.state.JumpToLatest()
	g.execute(r)
}

// execute sends r on a goroutine of its own. It goes on while the user looks at another page, and leaving the view cancels it.
func (g *playground) execute(r *run) {
	var ctx context.Context
	g.cx.Run(func() { ctx = g.cx.Context() })
	ctx, r.cancel = context.WithCancel(ctx)
	words := locales.For(g.cx)
	go func() {
		start := time.Now()
		err := explained(words, g.request(ctx, r))
		took := time.Since(start)
		// Read before cancel: the user's Stop is what ended the run, whatever error it surfaced as.
		stopped := ctx.Err() != nil
		r.cancel()
		g.cx.Post(func() {
			r.took.Set(took)
			switch {
			case stopped && err != nil:
				r.status.Set(chat.Cancelled)
			case errors.Is(err, ErrCutOff) && r.text.GetUntracked() != "":
				r.cut.Set(true)
				r.status.Set(chat.Completed)
			case err != nil:
				r.err.Set(err)
				r.status.Set(chat.Failed)
			default:
				r.status.Set(chat.Completed)
			}
		})
	}()
}

func (g *playground) request(ctx context.Context, r *run) error {
	if r.mode == modeSearch {
		found, err := g.p.client.Search(ctx, g.p.AccountID, g.ref, r.prompt)
		if err == nil {
			g.cx.Post(func() { r.chunks.Set(found) })
		}
		return err
	}
	for piece, err := range g.p.client.Chat(ctx, g.p.AccountID, g.ref, r.messages) {
		if err != nil {
			return err
		}
		g.cx.Post(func() {
			if len(piece.Chunks) > 0 {
				r.chunks.Set(piece.Chunks)
			}
			if piece.Text != "" {
				r.text.Update(func(t string) string { return t + piece.Text })
			}
			if piece.Cut {
				r.cut.Set(true)
			}
		})
	}
	return nil
}

// turn shows a run: what was asked, the answer as it comes, and what it was written from.
func (g *playground) turn(r *run) core.Node {
	answered := func() bool { return r.text.Get() != "" || r.mode == modeSearch && r.status.Get() == chat.Completed }
	newest := func() bool { return g.last() == r }
	return chat.Turn{
		// The working row goes once the answer shows for itself that it is coming.
		Status: func() chat.Status {
			if s := r.status.Get(); s != chat.Running || !answered() {
				return s
			}
			return chat.Waiting
		},
		Conversation: g.state, HasFinal: answered,
		Prompt: func(*core.Scope) core.Node {
			return core.Text{Content: r.prompt, Selectable: core.SelectableOn, Style: ui.TypeBody}
		},
		Final: func(cx *core.Scope) core.Node { return g.final(cx, r) },
		Footer: func(cx *core.Scope) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				switch r.status.Get() {
				case chat.Failed:
					return core.Text{Content: explainRun(cx, r.err.Get()), Role: core.RoleAlert, Selectable: core.SelectableOn, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "run-error"}
				case chat.Cancelled:
					return core.Text{Content: locales.Stopped(cx), Style: caption, TestID: "run-stopped"}
				case chat.Completed:
					took := seconds(cx, r.took.Get())
					if r.cut.Get() {
						took = locales.CutShort(cx) + " · " + took
					}
					return core.Text{Content: took, Style: caption, TestID: "run-summary"}
				}
				return nil
			})
		},
		ShowActions: func() bool { return r.status.Get() != chat.Running && (answered() || newest()) },
		Actions: func(*core.Scope) core.Node {
			return core.Dynamic(func(*core.Scope) core.Node {
				a := chat.Actions{TestID: "run-actions"}
				if text := r.copyText(); text != "" {
					a.Text = func() string { return text }
				}
				// Asking an earlier turn again would leave the later ones answering something else.
				if newest() {
					a.OnRetry = func() { g.retry(r) }
				}
				return a
			})
		},
		TestID: fmt.Sprintf("run-%d", r.id),
	}
}

// copyText is r's answer, or the passages it found.
func (r *run) copyText() string {
	if r.mode == modeChat {
		return r.text.Get()
	}
	var texts []string
	for _, c := range r.chunks.Get() {
		texts = append(texts, c.Text)
	}
	return strings.Join(texts, "\n\n")
}

func explainRun(cx *core.Scope, err error) string {
	if errors.Is(err, ErrCutOff) {
		return locales.CutOff(cx)
	}
	return kit.Explain(cx, err)
}

func seconds(cx *core.Scope, d time.Duration) string {
	if d < time.Second {
		return i18n.FormatUnit(cx.Env().Language(), float64(d.Milliseconds()), "millisecond", i18n.ShortWidth)
	}
	return i18n.FormatUnit(cx.Env().Language(), float64(d.Round(100*time.Millisecond))/float64(time.Second), "second", i18n.ShortWidth)
}

func score(cx *core.Scope, n float64) string {
	return i18n.FormatNumberSkeleton(cx.Env().Language(), n, "percent .0")
}

// fade is how long a character of an answer takes to appear as it streams.
const fade = 240 * time.Millisecond

func (g *playground) final(cx *core.Scope, r *run) core.Node {
	passages := func(title func(*core.Scope) string) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			list := r.chunks.Get()
			if len(list) == 0 {
				return nil
			}
			rows := make([]core.Node, len(list))
			for i, c := range list {
				rows[i] = ui.FormRow{Title: c.Key, TitleMaxLines: 1, Label: locales.ScoreOf(cx, c.Key, score(cx, c.Score)), TestID: "chunk",
					OnPress: func() {
						g.chunk.Set(c)
						g.reading.Set(true)
					},
					// A blank line between two paragraphs would be one of the three.
					Below: core.Text{Content: strings.Join(strings.Fields(c.Text), " "), MaxLines: 3, Style: caption}, Control: kit.Aside(func() string { return score(cx, c.Score) })}
			}
			return ui.FormSection{Title: title(cx), Children: rows, TestID: "chunks"}
		})
	}
	if r.mode == modeSearch {
		return core.Group{passages(locales.Results), core.Show{When: func() bool { return len(r.chunks.Get()) == 0 }, Then: func(cx *core.Scope) core.Node {
			return core.Text{Content: locales.NothingFound(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "nothing-found"}
		}}}
	}
	return core.VStack(core.Style{Gap: 16},
		ui.TextView{MarkdownFunc: r.text.Get, Options: textview.Options{Streaming: true}, FadeIn: fade, Selectable: true, OpenLinks: true, RenderImage: linkedImage,
			NoCodeBlockScrollbar: true, CodeBlockActions: []textview.CodeAction{{ID: textview.CopyAction, Label: locales.CopyCode(cx)}}, TestID: "answer"},
		passages(locales.Sources))
}

// linkedImage is a link to an image that an answer names, in the image's place. Loading it would send its address to whoever the model names, and an indexed page can make the model name one with the conversation in it.
func linkedImage(_ *core.Scope, image textview.Image) core.Node {
	return ui.Link{Text: cmp.Or(image.Alt, image.Src), Href: image.Src}
}
