package stream

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/stream/locales"
)

// tag is what a BCP 47 tag looks like, such as "en" or "zh-Hans".
var tag = regexp.MustCompile(`^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*$`)

// autonyms are the names of GeneratedLanguages in themselves, as the player shows them.
var autonyms = map[string]string{"cs": "Čeština", "nl": "Nederlands", "en": "English", "fr": "Français", "de": "Deutsch", "it": "Italiano", "ja": "日本語", "ko": "한국어", "pl": "Polski", "pt": "Português", "ru": "Русский", "es": "Español"}

func (d *detail) captionSection(cx *core.Scope) core.Node {
	readOnly := kit.ReadOnlyKey.Use(cx)
	return ui.FormSection{Title: locales.Captions(cx), TestID: "captions", Children: []core.Node{
		kit.Trouble(cx, d.captions.Err, d.captions.Refetch),
		core.Each(func() []Caption { l, _ := d.captions.Get(); return l }, func(c Caption) string { return c.Language }, func(cx *core.Scope, caption func() Caption, _ func() int) core.Node {
			title := func() string {
				if c := caption(); c.Label != "" {
					return c.Label
				}
				return caption().Language
			}
			buttons := []core.Node{core.Show{When: func() bool { return caption().Status != Working && caption().Status != Broken }, Then: func(cx *core.Scope) core.Node {
				return ui.IconButton{Icon: lucide.Download, LabelFunc: func() string { return locales.DownloadCaptions(cx, title()) }, TestID: "caption-download", OnPress: func() { d.saveCaptions(core.Untracked(cx, caption)) }}
			}}}
			if !readOnly {
				buttons = append(buttons, ui.IconButton{Icon: lucide.Trash, LabelFunc: func() string { return locales.DeleteCaptions(cx, title()) }, TestID: "caption-delete", OnPress: func() {
					c, called := core.Untracked(cx, caption), core.Untracked(cx, title)
					d.confirm.Ask(locales.DeleteTitle(d.cx, called), locales.DeleteCaptionsText(d.cx), kit.DeleteLabel(d.cx),
						func(ctx context.Context) error { return d.client.DeleteCaptions(ctx, d.AccountID, d.id, c.Language) }, d.captions.Refetch)
				}})
			}
			return ui.FormRow{TitleFunc: title, TestID: "caption-" + core.Untracked(cx, caption).Language, DetailFunc: func() string { return progressText(cx, caption().Status, 0) }, Control: core.HStack(core.Style{Gap: 4}, buttons...)}
		}),
		core.Show{When: func() bool { return !readOnly }, Then: func(cx *core.Scope) core.Node {
			return ui.FormRow{Title: locales.AddCaptions(cx), Variant: ui.FormRowAccent, OnPress: func() { d.adding.Set(true) }, TestID: "add-captions"}
		}},
	}}
}

func (d *detail) saveCaptions(c Caption) {
	video := name(core.Untracked(d.cx, d.now))
	var data []byte
	d.making.Run(func(ctx context.Context) (err error) {
		data, err = d.client.CaptionFile(ctx, d.AccountID, d.id, c.Language)
		return err
	}, func() {
		d.cx.SaveFile(core.SaveOptions{Name: kit.FileName(video, "captions") + "." + c.Language + ".vtt", Data: data}, func(_ bool, _ string, err error) { kit.Fail(d.cx, err) })
	})
}

const (
	fromModel = "model"
	fromFile  = "file"
)

// captionForm adds captions: those a model writes from what it hears, or a file.
func (d *detail) captionForm(cx *core.Scope) core.Node {
	source, spoken, language := core.NewSignal(cx, fromModel), core.NewSignal(cx, "en"), core.NewSignal(cx, "")
	file := core.NewSignal[*core.File](cx, nil)
	drop := func() {
		if f := file.GetUntracked(); f != nil {
			discard(*f)
		}
		file.Set(nil)
	}
	cx.Cleanup(func() {
		if f := file.GetUntracked(); f != nil {
			discard(*f)
		}
	})
	core.Watch(cx, d.adding.Get, func(open bool) {
		if !open {
			drop()
			return
		}
		source.Set(fromModel)
		language.Set("")
	})
	pick := func() {
		cx.PickFiles(core.PickFilesOptions{Types: []string{".vtt", "text/vtt"}, TypesName: "WebVTT"}, func(files []core.File, err error) {
			kit.Fail(cx, err)
			if len(files) == 0 {
				return
			}
			if !d.adding.GetUntracked() {
				discard(files[0])
				return
			}
			drop()
			file.Set(&files[0])
		})
	}
	var languages []ui.Option[string]
	for _, l := range GeneratedLanguages {
		languages = append(languages, ui.Option[string]{Value: l, Label: autonyms[l]})
	}
	model := func() bool { return source.Get() == fromModel }
	wrong := func() bool { l := strings.TrimSpace(language.Get()); return l != "" && !tag.MatchString(l) }
	return kit.Form{Open: d.adding, Title: locales.AddCaptions(cx), Action: locales.Add(cx), TestID: "caption-form", Reload: d.captions.Refetch,
		Fields: []core.Node{
			ui.Tabs[string]{Variant: ui.TabsSegmented, Equal: true, Label: locales.UploadFrom(cx), Value: source.Get, OnChange: source.Set, TestID: "caption-source", Options: []ui.Option[string]{
				{Value: fromModel, Label: locales.Generate(cx), TestID: "caption-generate"}, {Value: fromFile, Label: locales.FromFile(cx), TestID: "caption-from-file"}}},
			core.Show{When: model, Then: func(cx *core.Scope) core.Node {
				return kit.Field{Label: locales.Spoken(cx), Control: ui.Select[string]{Options: languages, Value: spoken.Get, OnChange: spoken.Set, Label: locales.Spoken(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "caption-spoken"}}
			}, Else: func(cx *core.Scope) core.Node {
				f := kit.TextField(locales.Language(cx), language, ui.Input{Placeholder: "en", Invalid: wrong, TestID: "caption-language"})
				f.Rule = locales.LanguageRule(cx)
				there := func() bool {
					list, _ := d.captions.Get()
					return slices.ContainsFunc(list, func(c Caption) bool { return strings.EqualFold(c.Language, strings.TrimSpace(language.Get())) })
				}
				return core.VStack(core.Style{Gap: 12}, f,
					core.Show{When: there, Then: func(cx *core.Scope) core.Node {
						return core.Text{Content: locales.ReplacesCaptions(cx), Role: core.RoleStatus, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "caption-replaces"}
					}},
					kit.Field{Label: locales.WebVtt(cx), Control: chosen(cx, file.Get, pick, "caption-file")})
			}},
		},
		Valid: func() bool {
			return model() || file.Get() != nil && strings.TrimSpace(language.Get()) != "" && !wrong()
		},
		Submit: func() func(ctx context.Context) error {
			if core.Untracked(cx, model) {
				l := spoken.GetUntracked()
				return func(ctx context.Context) error { return d.client.Generate(ctx, d.AccountID, d.id, l) }
			}
			f, l := *file.GetUntracked(), strings.TrimSpace(language.GetUntracked())
			return func(ctx context.Context) error {
				body, err := f.Open()
				if err != nil {
					return err
				}
				defer body.Close()
				return d.client.PutCaptions(ctx, d.AccountID, d.id, l, body)
			}
		},
		Done: d.captions.Refetch}
}
