package workersai

import (
	"fmt"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/audio"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workersai/locales"
)

// listen plays s. It ends with cx, as when its run is asked again or the transcript is cleared.
func listen(cx *core.Scope, s Speech) core.Node {
	if !cx.Env().CanPlayAudio() {
		return core.Text{Content: locales.CannotPlay(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "speech"}
	}
	state := core.NewSignal(cx, audio.PlayerIdle)
	at, whole := core.NewSignal(cx, time.Duration(0)), core.NewSignal(cx, time.Duration(0))
	problem := core.NewSignal[error](cx, nil)
	var player *audio.Player
	follow := func() { state.Set(player.State()) }
	player = audio.NewPlayer(cx, audio.Source{Data: s.Data}, audio.PlayerOptions{
		// Whoever presses Play wants to hear it, whatever the phone's silent switch says.
		AudioSession: core.AudioSessionPlayback,
		OnLoad:       whole.Set,
		OnProgress:   func(now, of time.Duration) { at.Set(now); whole.Set(of) },
		OnPause:      func(audio.PauseReason) { follow() },
		OnEnd:        follow,
		OnError:      func(err error) { problem.Set(err); follow() },
	})
	player.Preload()
	playing := func() bool { s := state.Get(); return s == audio.PlayerPlaying || s == audio.PlayerLoading }
	press := func() {
		if core.Untracked(cx, playing) {
			player.Pause()
			return
		}
		problem.Set(nil)
		state.Set(audio.PlayerLoading)
		player.Play(func(err error) {
			problem.Set(err)
			follow()
		})
	}
	clock := core.Style{FlexShrink: core.NoShrink, FontFamily: ui.Mono, FontSize: 12, Color: core.ColorTextMuted}
	return core.VStack(core.Style{Gap: 6, Width: core.Pct(100), MaxWidth: core.Pt(pictureSide)},
		core.HStack(core.Style{Gap: 12, AlignItems: core.AlignCenter},
			ui.IconButton{Variant: ui.IconButtonPrimary, Icon: func() *core.SVG {
				if playing() {
					return lucide.Pause()
				}
				return lucide.Play()
			}, LabelFunc: func() string {
				if playing() {
					return locales.Pause(cx)
				}
				return locales.Play(cx)
			}, OnPress: press, TestID: "play"},
			ui.Progress{Label: locales.Position(cx), Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Value: func() float32 {
				if of := whole.Get(); of > 0 {
					return float32(at.Get()) / float32(of) * 100
				}
				return 0
			}},
			core.Text{ContentFunc: func() string { return clockText(at.Get()) + " / " + clockText(whole.Get()) }, Style: clock, TestID: "position"}),
		core.Show{When: func() bool { return problem.Get() != nil }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string { return kit.Explain(cx, problem.Get()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "play-error"}
		}})
}

// clockText is d in minutes and seconds.
func clockText(d time.Duration) string {
	s := int(d.Round(time.Second) / time.Second)
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// speechExtensions are the files a speech's types make.
var speechExtensions = map[string]string{"audio/mpeg": ".mp3", "audio/wav": ".wav", "audio/x-wav": ".wav", "audio/ogg": ".ogg", "audio/flac": ".flac", "audio/aac": ".aac"}

func (p *playground) saveSpeech(id int, s Speech) {
	p.cx.SaveFile(core.SaveOptions{Name: fmt.Sprintf("%s-%d%s", p.model.Short(), id, speechExtensions[s.ContentType]), MIME: s.ContentType, Data: s.Data}, func(_ bool, _ string, err error) { kit.Fail(p.cx, err) })
}

// voices picks who speaks, for a model that lists them.
func (p *playground) voices(cx *core.Scope, schema Schema) []core.Node {
	names := schema.Fields["speaker"].Options
	if len(names) == 0 {
		return nil
	}
	options := make([]ui.Option[string], len(names))
	for i, name := range names {
		options[i] = ui.Option[string]{Value: name, Label: strings.ToUpper(name[:1]) + name[1:]}
	}
	return []core.Node{kit.Field{Label: locales.Voice(cx), Control: ui.Select[string]{Options: options, Value: p.voice.Get, OnChange: p.voice.Set, Label: locales.Voice(cx), Placeholder: locales.Automatic(cx),
		Searchable: len(options) > 12, SearchPlaceholder: locales.Voice(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "voice"}}}
}
