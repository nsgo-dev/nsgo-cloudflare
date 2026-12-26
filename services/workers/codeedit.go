package workers

import (
	"context"
	"errors"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// codeEdit is what a script's page has of the change to its code, which outlives a change of tab.
type codeEdit struct {
	// code is what the edit began with, nil while there is none, and text what became of it.
	code    *core.Signal[*Code]
	text    *core.Signal[string]
	changed func() bool
	// The dialog asks before the code goes live, with a note as the version's message.
	publishing *core.Signal[bool]
	note       *core.Signal[string]
	// sent is set once the dialog asked for something, which leaves a version behind even where it fails later.
	sent bool
}

func newCodeEdit(s *scriptPage) *codeEdit {
	cx := s.cx
	e := &codeEdit{code: core.NewSignal[*Code](cx, nil), text: core.NewSignal(cx, ""), publishing: core.NewSignal(cx, false), note: core.NewSignal(cx, "")}
	e.changed = core.NewMemo(cx, func() bool {
		code := e.code.Get()
		return code != nil && e.text.Get() != kit.Lines(string(code.Module.Content))
	}).Get
	cx.Effect(func() {
		if !e.publishing.Get() && e.sent {
			e.sent = false
			cx.Untrack(s.changed)
		}
	})
	return e
}

// edit loads the code again, with the version it is of, and opens it for changes.
func (s *scriptPage) edit() {
	var code Code
	several, notServing := errors.New(locales.OneModuleOnly(s.cx)), errors.New(locales.NotServing(s.cx))
	s.task.Run(func(ctx context.Context) (err error) {
		switch code, err = s.client.EditableCode(ctx, s.AccountID, s.name); {
		case errors.Is(err, ErrSeveralModules):
			return several
		case errors.Is(err, ErrNotServing):
			return notServing
		}
		return err
	}, func() {
		s.editing.text.Set(kit.Lines(string(code.Module.Content)))
		s.editing.code.Set(&code)
	})
}

// discard runs then once the changes to the code are given up, which it asks about when there are any.
func (s *scriptPage) discard(then func()) {
	if !core.Untracked(s.cx, s.editing.changed) {
		then()
		return
	}
	s.confirm.Ask(locales.DiscardCode(s.cx), "", locales.Discard(s.cx), func(context.Context) error { return nil }, then)
}

// codeEditor is the code under change, and what ends that.
func (s *scriptPage) codeEditor(cx *core.Scope) core.Node {
	e := s.editing
	code := e.code.GetUntracked()
	stop := func() { e.code.Set(nil) }
	publish := func() {
		e.note.Set("")
		e.publishing.Set(true)
	}
	return core.VStack(ui.FillRest,
		kit.Bar(
			core.Text{Content: code.Module.Name, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeCode.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), AlignSelf: core.AlignCenter})},
			core.Spacer(),
			kit.CopyButton(cx, locales.Module(cx), e.text.Get),
			ui.Button{Text: kit.CancelLabel(cx), Variant: ui.ButtonSecondary, OnPress: func() { s.discard(stop) }, TestID: "edit-cancel"},
			ui.Button{Text: locales.Publish(cx), Disabled: func() bool { return !e.changed() }, OnPress: publish, TestID: "publish"},
		),
		editor.Editor{DefaultValue: e.text.GetUntracked(), OnChange: e.text.Set, Language: code.Module.Name, NoHighlighting: !colored(code.Module.Content), AutoFocus: true, Label: code.Module.Name, TestID: "edit-source",
			ScrollBeyondLastLine: -1, Style: ui.FillRest},
		kit.Form{Open: e.publishing, Title: locales.PublishTitle(cx), Action: locales.Publish(cx), TestID: "publish-form",
			Fields: []core.Node{
				core.Text{Content: locales.PublishText(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})},
				kit.TextField(locales.Message(cx), e.note, ui.Input{AutoFocus: true, TestID: "publish-message"}),
			},
			Submit: func() func(ctx context.Context) error {
				e.sent = true
				now, note, changed := *code, strings.TrimSpace(e.note.GetUntracked()), errors.New(locales.VersionChanged(cx))
				now.Module.Content = []byte(kit.Breaks(string(code.Module.Content), e.text.GetUntracked()))
				return func(ctx context.Context) error {
					err := s.client.PublishCode(ctx, s.AccountID, s.name, now, note)
					if errors.Is(err, ErrVersionChanged) {
						return changed
					}
					return err
				}
			},
			Done: func() {
				published := code.Module
				published.Content = []byte(kit.Breaks(string(code.Module.Content), e.text.GetUntracked()))
				kit.Settle(s.cx, s.modules, []Module{published})
				kit.Notify(s.page.cx, locales.CodePublished(s.cx))
				stop()
			}},
	)
}
