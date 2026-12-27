package workersai

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/chat"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workersai/locales"
)

// turn shows a run: what was asked, the answer as it comes, and what it took.
func (p *playground) turn(r *run, use Use) core.Node {
	caption := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})
	answered := func() bool { return r.text.Get() != "" || r.answer.Get() != nil }
	newest := func() bool { return p.last() == r }
	return chat.Turn{
		// The working row goes once the answer shows for itself that it is coming.
		Status: func() chat.Status {
			if s := r.status.Get(); s != chat.Running || !answered() && r.reasoning.Get() == "" {
				return s
			}
			return chat.Waiting
		},
		Conversation: p.state, HasFinal: answered,
		Prompt: func(cx *core.Scope) core.Node { return asked(cx, r) },
		Reasoning: func(*core.Scope) core.Node {
			return chat.Reasoning{Text: r.reasoning.Get, Conversation: p.state, TestID: "reasoning", Status: func() chat.Status {
				if r.status.Get() == chat.Running && r.text.Get() == "" {
					return chat.Running
				}
				return chat.Completed
			}}
		},
		Final: func(cx *core.Scope) core.Node { return p.final(cx, r, use) },
		Footer: func(cx *core.Scope) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				switch r.status.Get() {
				case chat.Failed:
					return core.Text{Content: explain(cx, r.err.Get()), Role: core.RoleAlert, Selectable: core.SelectableOn, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "run-error"}
				case chat.Cancelled:
					return core.Text{Content: locales.Stopped(cx), Style: caption, TestID: "run-stopped"}
				case chat.Completed:
					return core.Text{Content: p.summary(cx, r), Style: caption, TestID: "run-summary"}
				}
				return nil
			})
		},
		ShowActions: func() bool { return r.status.Get() != chat.Running && (answered() || newest()) },
		Actions: func(cx *core.Scope) core.Node {
			a := chat.Actions{TestID: "run-actions"}
			if text := r.copyText(); text != "" {
				a.Text = func() string { return text }
			}
			switch answer := r.answer.GetUntracked(); {
			case answer == nil || answer.look != nil:
			case answer.speech != nil:
				a.Children = []core.Node{chat.IconAction{Label: locales.SaveSpeech(cx), Icon: lucide.Download, TestID: "save-speech", OnPress: func() { p.saveSpeech(r.id, *answer.speech) }}}
			case answer.picture != nil:
				a.Children = []core.Node{chat.IconAction{Label: locales.SavePicture(cx), Icon: lucide.Download, TestID: "save-picture", OnPress: func() { p.savePicture(r.id, *answer.picture) }}}
			}
			return core.Dynamic(func(*core.Scope) core.Node {
				a := a
				// Asking an earlier turn again would leave the later ones answering something else.
				if newest() {
					a.OnRetry = func() { p.retry(r) }
				}
				return a
			})
		},
		TestID: fmt.Sprintf("run-%d", r.id),
	}
}

// summary says what r took, and whether its answer stopped short.
func (p *playground) summary(cx *core.Scope, r *run) string {
	var parts []string
	if r.cut.Get() {
		parts = append(parts, locales.CutShort(cx))
	}
	if u := r.usage.Get(); u.Completion > 0 {
		parts = append(parts, locales.Tokens(cx, u.Prompt, u.Completion))
	}
	if a := r.answer.Get(); a != nil {
		if a.vector != nil {
			parts = append(parts, locales.Dimensions(cx, len(a.vector)))
		}
		switch {
		case a.look != nil:
			parts = append(parts, locales.Found(cx, a.look.found()))
		case a.speech != nil:
			parts = append(parts, kit.Bytes(cx, float64(len(a.speech.Data))))
		case a.picture != nil:
			if a.picture.Width > 0 {
				parts = append(parts, fmt.Sprintf("%d × %d", a.picture.Width, a.picture.Height))
			}
			parts = append(parts, kit.Bytes(cx, float64(len(a.picture.Data))))
		}
	}
	return strings.Join(append(parts, seconds(cx, r.took.Get())), " · ")
}

func seconds(cx *core.Scope, d time.Duration) string {
	if d < time.Second {
		return i18n.FormatUnit(cx.Env().Language(), float64(d.Milliseconds()), "millisecond", i18n.ShortWidth)
	}
	return i18n.FormatUnit(cx.Env().Language(), float64(d.Round(100*time.Millisecond))/float64(time.Second), "second", i18n.ShortWidth)
}

// copyText is r's answer as text, "" for a picture or speech.
func (r *run) copyText() string {
	if text := r.text.GetUntracked(); text != "" {
		return text
	}
	a := r.answer.GetUntracked()
	if a == nil {
		return ""
	}
	if a.vector != nil {
		return vectorText(a.vector)
	}
	if a.look != nil {
		return lookText(a.look)
	}
	var b strings.Builder
	for _, s := range a.scores {
		fmt.Fprintf(&b, "%s\t%g\n", s.name, s.value)
	}
	return b.String()
}

// fade is how long a character of an answer takes to appear as it streams.
const fade = 240 * time.Millisecond

func (p *playground) final(cx *core.Scope, r *run, use Use) core.Node {
	switch use {
	case UseChat:
		return ui.TextView{MarkdownFunc: r.text.Get, Options: textview.Options{Streaming: true}, FadeIn: fade, Selectable: true, OpenLinks: true, RenderImage: linkedImage,
			NoCodeBlockScrollbar: true, CodeBlockActions: []textview.CodeAction{{ID: textview.CopyAction, Label: locales.CopyCode(cx)}}, TestID: "answer"}
	case UseImage, UseEmbed, UseClassify, UseRank, UseSpeak, UseClassifyPicture, UseLook:
		return core.Dynamic(func(cx *core.Scope) core.Node {
			a := r.answer.Get()
			switch {
			case a == nil && use == UseLook:
				return core.Text{ContentFunc: r.text.Get, Selectable: core.SelectableOn, Style: ui.TypeBody, TestID: "answer"}
			case a == nil:
				return nil
			case a.look != nil:
				return marked(cx, r, a)
			case a.speech != nil:
				return listen(cx, *a.speech)
			case a.picture != nil:
				ratio := a.picture.ratio()
				// A tall picture is as narrow as keeps it on one screen.
				return core.VStack(core.Style{Width: core.Pct(100), MaxWidth: core.Pt(pictureSide * core.Points(min(ratio, 1)))},
					ui.Image{Source: core.ImageSource{Data: a.picture.Data}, Label: r.prompt, ResizeMode: core.Contain, AspectRatio: ratio, TestID: "picture", Style: core.Style{Width: core.Pct(100)}})
			case a.vector != nil:
				// The values past the first few lines tell a reader nothing; Copy has them all.
				return core.Text{Content: strings.ReplaceAll(vectorText(a.vector[:min(len(a.vector), 64)]), ",", ", "), MaxLines: 3, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorText}), TestID: "vector"}
			}
			rows := make([]core.Node, len(a.scores))
			for i, s := range a.scores {
				rows[i] = scoreRow(cx, s)
			}
			return core.VStack(core.Style{Gap: 12}, rows...)
		})
	}
	return core.Text{ContentFunc: r.text.Get, Selectable: core.SelectableOn, Style: ui.TypeBody, TestID: "answer"}
}

// linkedImage is a link to an image that an answer names, in the image's place. Loading it would send its address to whoever the model names, and a text pasted into the chat can make the model name one with the conversation in it.
func linkedImage(_ *core.Scope, image textview.Image) core.Node {
	return ui.Link{Text: cmp.Or(image.Alt, image.Src), Href: image.Src}
}

// scoreRow is a class or document over a bar of its score.
func scoreRow(cx *core.Scope, s score) core.Node {
	return core.VStack(core.Style{Gap: 4},
		core.HStack(core.Style{Gap: 12, AlignItems: core.AlignStart},
			core.Text{Content: s.name, Selectable: core.SelectableOn, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
			core.Text{Content: percent(cx, s.value), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.NoShrink})}),
		ui.Progress{Value: func() float32 { return float32(min(max(s.value, 0), 1) * 100) }, Label: s.name})
}

// pictureSide is a picture's longer side.
const pictureSide core.Points = 420

// ratio is p's width by its height, 1 for a format whose size is not known.
func (p Picture) ratio() float32 {
	if p.Width == 0 || p.Height == 0 {
		return 1
	}
	return float32(p.Width) / float32(p.Height)
}

// extensions are the files a picture's bytes make.
var extensions = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "image/gif": ".gif"}

func (p *playground) savePicture(id int, picture Picture) {
	name := fmt.Sprintf("%s-%d%s", p.model.Short(), id, extensions[picture.ContentType])
	p.cx.SaveFile(core.SaveOptions{Name: name, MIME: picture.ContentType, Data: picture.Data}, func(_ bool, _ string, err error) { kit.Fail(p.cx, err) })
}
