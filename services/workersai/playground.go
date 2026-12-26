package workersai

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/chat"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workersai/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// playground is a model's page: a transcript of what it was asked, with settings and facts beside it.
type playground struct {
	cx      *core.Scope
	client  *Client
	model   Model
	schema  *core.Resource[Schema]
	confirm *kit.Confirm
	state   *chat.ConversationState

	// runs are the requests so far, the last one the newest.
	runs  *core.Signal[[]*run]
	next  int
	draft *core.Signal[string]
	// width is the page's, which decides whether the settings stand beside the transcript or in a dialog.
	width   *core.Signal[core.Points]
	details *core.Signal[bool]

	// The settings, as typed. Empty ones are left to the model.
	system, temperature, maxTokens      *core.Signal[string]
	without, imageWidth, imageHeight    *core.Signal[string]
	steps, seed                         *core.Signal[string]
	from, to, language, limit, contexts *core.Signal[string]
	voice                               *core.Signal[string]
	look                                *core.Signal[LookTask]

	// pictures go with the next request, and reading is the files they come from.
	pictures *core.Signal[[]Picture]
	reading  *kit.Task

	// recording is the copy of a file the system made for the newest run, which its Retry reads again; "" where there is none.
	recording string
}

// run is one request with its answer. Its signals change on the graph's goroutine alone.
type run struct {
	id     int
	prompt string
	// request sends it and reports through the run's own methods; Retry sends it again.
	request func(ctx context.Context, r *run) error
	// pictures went with the prompt.
	pictures []Picture
	// messages are what the prompt was sent with, for the next turn of a chat to follow.
	messages []Message
	cancel   context.CancelFunc

	status          *core.Signal[chat.Status]
	text, reasoning *core.Signal[string]
	answer          *core.Signal[*answer]
	usage           *core.Signal[Usage]
	cut             *core.Signal[bool]
	took            *core.Signal[time.Duration]
	err             *core.Signal[error]
}

// answer is what a run gave that is not text.
type answer struct {
	picture *Picture
	vector  []float64
	scores  []score
	speech  *Speech
	// look is what was found in picture.
	look *Look
}

// score is a class or a document with how well it fits.
type score struct {
	name  string
	value float64
}

// wideEnough is the least width of a page whose settings stand beside the transcript.
const wideEnough core.Points = 720

// chatTokens is the limit a chat starts with: the models' own, 256, ends most answers in mid-sentence.
const chatTokens = 1024

// newPlayground returns the playground of m, which keeps its runs and settings as long as cx lives.
func newPlayground(cx *core.Scope, client *Client, m Model) *playground {
	text := func(v string) *core.Signal[string] { return core.NewSignal(cx, v) }
	p := &playground{cx: cx, client: client, model: m, confirm: kit.NewConfirm(cx), state: chat.NewConversationState(cx),
		runs: core.NewSignalFunc[[]*run](cx, nil, nil), draft: text(""), width: core.NewSignal(cx, core.Points(0)), details: core.NewSignal(cx, false),
		system: text(""), temperature: text(""), maxTokens: text(strconv.Itoa(chatTokens)), without: text(""), imageWidth: text(""), imageHeight: text(""), steps: text(""), seed: text(""),
		from: text("en"), to: text(""), language: text(""), limit: text(""), contexts: text(""),
		voice: text(""), look: core.NewSignal(cx, LookAsk), pictures: core.NewSignalFunc[[]Picture](cx, nil, nil), reading: kit.NewTask(cx)}
	p.schema = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Schema, error) {
		return client.Schema(ctx, m.Name)
	})
	cx.Cleanup(p.forget)
	return p
}

func (p *playground) wide() bool {
	return cmp.Or(p.width.Get(), p.cx.Env().Window().Width) >= wideEnough
}

func (p *playground) page(cx *core.Scope, back func()) base.NavPage {
	content := kit.Async[Schema]{Resource: p.schema, Then: func(cx *core.Scope, get func() Schema) core.Node {
		schema := core.Untracked(cx, get)
		use := UseOf(p.model, schema)
		if p.to.GetUntracked() == "" {
			p.to.Set(cmp.Or(schema.Fields["target_language"].Default, "fr"))
		}
		if p.voice.GetUntracked() == "" {
			p.voice.Set(schema.Fields["speaker"].Default)
		}
		side := core.NewMemo(cx, p.wide)
		return core.HStack(ui.FillRest.Merge(core.Style{AlignItems: core.AlignStretch}),
			p.transcript(cx, schema, use),
			core.Show{When: side.Get, Then: func(cx *core.Scope) core.Node {
				return core.Scroll{TestID: "aside", Style: core.Style{Width: core.Pt(290), FlexShrink: core.NoShrink, Borders: core.Edges{Left: 1}, BorderColor: ui.ColorLine},
					Children: []core.Node{core.VStack(core.Style{Gap: 20, Padding: core.All(16)}, p.aside(cx, schema, use)...)}}
			}, Else: func(cx *core.Scope) core.Node {
				// A centred dialog clips what is taller than the window, so its content scrolls on its own.
				return kit.Info{Open: p.details, Title: p.model.Short(), TestID: "details", Children: []core.Node{
					core.Scroll{StyleFunc: func() core.Style { return core.Style{MaxHeight: core.Pt(max(cx.Env().Window().Height-190, 160))} },
						Children: []core.Node{core.VStack(core.Style{Gap: 20, Padding: core.Symmetric(2, 2)}, p.aside(cx, schema, use)...)}},
				}}
			}},
		)
	}}
	return kit.Page{Title: p.model.Short(), Back: back, TestID: "playground", Body: core.Group{
		core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { p.width.Set(b.Size.Width) }, Children: []core.Node{content}}, p.confirm},
		Actions: []core.Node{
			core.Show{When: func() bool { return len(p.runs.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
				return ui.IconButton{Icon: lucide.Eraser, Label: locales.Clear(cx), OnPress: p.clear, TestID: "clear"}
			}},
			core.Show{When: func() bool { _, ok := p.schema.Get(); return ok && !p.wide() }, Then: func(cx *core.Scope) core.Node {
				return ui.IconButton{Icon: lucide.SlidersHorizontal, Label: locales.Details(cx), OnPress: func() { p.details.Set(true) }, TestID: "open-details"}
			}},
		}}.Screen(cx)
}

// clear forgets the transcript, which nothing else keeps.
func (p *playground) clear() {
	p.confirm.Ask(locales.ClearTitle(p.cx), locales.ClearText(p.cx), locales.Clear(p.cx), func(context.Context) error { return nil }, func() {
		if r := p.last(); r != nil {
			r.cancel()
		}
		p.forget()
		p.runs.Set(nil)
		p.state.JumpToLatest()
	})
}

func (p *playground) last() *run {
	if runs := p.runs.Get(); len(runs) > 0 {
		return runs[len(runs)-1]
	}
	return nil
}

func (p *playground) running() bool {
	r := p.last()
	return r != nil && r.status.Get() == chat.Running
}

// transcript is the runs over what starts the next one.
func (p *playground) transcript(cx *core.Scope, schema Schema, use Use) core.Node {
	if use == UseOther {
		title := locales.NoPlayground(cx, taskName(cx, p.model.Task))
		if p.model.Realtime {
			title = locales.RealtimeOnly(cx)
		}
		return core.VStack(ui.FillRest, kit.Blank{Icon: lucide.CircleSlash, Title: title, TestID: "no-playground"})
	}
	bar := p.composer(cx, schema, use)
	switch use {
	case UseClassifyPicture:
		bar = ui.Button{Text: locales.ChoosePicture(cx), Icon: lucide.ImagePlus, Busy: func() bool { return p.running() || p.reading.Busy() }, OnPress: func() { p.choosePictures(false, p.classifyPicture) }, TestID: "choose-picture", Style: core.Style{AlignSelf: core.AlignCenter}}
	case UseTranscribe:
		bar = ui.Button{Text: locales.ChooseAudio(cx), Icon: lucide.AudioLines, Busy: p.running, OnPress: p.pickAudio, TestID: "choose-audio", Style: core.Style{AlignSelf: core.AlignCenter}}
	}
	return core.VStack(ui.FillRest,
		core.Show{When: func() bool { return len(p.runs.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return chat.Conversation{State: p.state, JumpLabel: locales.Latest(cx), ContentWidth: readingWidth, TestID: "transcript", Children: []core.Node{
				core.Each(p.runs.Get, func(r *run) int { return r.id }, func(cx *core.Scope, item func() *run, _ func() int) core.Node {
					return p.turn(core.Untracked(cx, item), use)
				}),
			}}
		}, Else: func(cx *core.Scope) core.Node {
			return kit.Blank{Icon: useIcon(use), Title: invitation(cx, use), TestID: "blank"}
		}},
		core.VStack(core.Style{Padding: core.Edges{Top: 4, Right: 16, Bottom: 16, Left: 16}, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink},
			core.VStack(core.Style{Width: core.Pct(100), MaxWidth: core.Pt(readingWidth), Gap: 8}, bar)),
	)
}

// readingWidth caps the transcript's lines and the composer under them.
const readingWidth core.Points = 720

func useIcon(use Use) func() *core.SVG {
	switch use {
	case UseImage:
		return lucide.ImagePlus
	case UseEmbed:
		return lucide.Waypoints
	case UseTranslate:
		return lucide.Languages
	case UseTranscribe:
		return lucide.AudioLines
	case UseSpeak:
		return lucide.Volume2
	case UseClassifyPicture, UseLook:
		return lucide.Image
	case UseClassify, UseRank:
		return lucide.Tags
	case UseSummarize:
		return lucide.ScrollText
	}
	return lucide.MessageSquare
}

// invitation is what an empty transcript asks for.
func invitation(cx *core.Scope, use Use) string {
	switch use {
	case UseImage:
		return locales.InviteImage(cx)
	case UseEmbed:
		return locales.InviteEmbed(cx)
	case UseTranslate:
		return locales.InviteTranslate(cx)
	case UseTranscribe:
		return locales.InviteTranscribe(cx)
	case UseSpeak:
		return locales.InviteSpeak(cx)
	case UseClassifyPicture:
		return locales.InviteClassifyPicture(cx)
	case UseLook:
		return locales.InviteLook(cx)
	case UseClassify:
		return locales.InviteClassify(cx)
	case UseRank:
		return locales.InviteRank(cx)
	case UseSummarize:
		return locales.InviteSummarize(cx)
	}
	return locales.InviteChat(cx)
}

func (p *playground) composer(cx *core.Scope, schema Schema, use Use) core.Node {
	label, action := locales.Message(cx), locales.Send(cx)
	switch use {
	case UseImage:
		label, action = locales.Prompt(cx), locales.Generate(cx)
	case UseEmbed, UseClassify, UseSummarize:
		label, action = locales.Text(cx), locales.Run(cx)
	case UseTranslate:
		label, action = locales.Text(cx), locales.Translate(cx)
	case UseRank:
		label, action = locales.Query(cx), locales.Run(cx)
	case UseSpeak:
		label, action = locales.Text(cx), locales.Speak(cx)
	case UseLook:
		action = locales.Run(cx)
	}
	c := chat.Composer{Draft: p.draft.Get, OnDraftChange: p.draft.Set, Label: label, Placeholder: label, SendLabel: action, StopLabel: locales.Stop(cx), AutoFocus: !ui.Touch(cx), TestID: "composer",
		Running: p.running, OnStop: p.stop, OnSend: func() { p.send(schema, use) }, SendDisabled: func() bool { return p.running() || !p.valid(schema, use) }}
	if use == UseTranslate {
		c.Accessory = func(cx *core.Scope) core.Node { return p.languages(cx, schema) }
	}
	if use == UseLook {
		c.Accessory, c.Placeholder, c.PlaceholderFunc = p.lookTasks, "", func() string { return p.lookHint(cx) }
	}
	if use == UseLook || use == UseChat && p.model.Vision {
		c.Trailing, c.Attachments, c.HasAttachments = p.pictureButton(use), p.attached, func() bool { return len(p.pictures.Get()) > 0 }
		c.OnDropFiles = func(uris []string) { p.dropPictures(uris, p.attach(use)) }
	}
	if use != UseRank {
		// In a narrow window what is wrong with a setting stands in a closed dialog.
		return core.Group{core.Show{When: func() bool { return !p.wide() && !p.settingsFit(schema, use) }, Then: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.CheckSettings(cx), Icon: lucide.SlidersHorizontal, Variant: ui.ButtonGhost, Style: core.Style{AlignSelf: core.AlignCenter}, OnPress: func() { p.details.Set(true) }, TestID: "check-settings"}
		}}, c}
	}
	return core.Group{ui.Input{Multiline: true, Label: locales.Documents(cx), Placeholder: locales.Documents(cx), Value: p.contexts.Get, OnChange: p.contexts.Set, TestID: "documents", Style: core.Style{Height: core.Pt(96)}}, c}
}

// languages picks what a translation goes from and to.
func (p *playground) languages(cx *core.Scope, schema Schema) core.Node {
	small := core.Style{Height: core.Pt(26), Width: core.Pt(130), FlexShrink: core.Shrink(1), MinWidth: core.Pt(84)}
	pick := func(label, id string, value *core.Signal[string], options []ui.Option[string]) core.Node {
		return ui.Select[string]{Options: options, Value: value.Get, OnChange: value.Set, Label: label, Searchable: len(options) > 12, SearchPlaceholder: label, Style: small, TestID: id}
	}
	if targets := schema.Fields["target_language"].Options; len(targets) > 0 {
		options := make([]ui.Option[string], len(targets))
		for i, t := range targets {
			options[i] = ui.Option[string]{Value: t, Label: languageName(t)}
		}
		return pick(locales.To(cx), "to", p.to, options)
	}
	options := make([]ui.Option[string], len(translationLanguages))
	for i, l := range translationLanguages {
		options[i] = ui.Option[string]{Value: l[0], Label: l[1]}
	}
	return core.HStack(core.Style{Gap: 6, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, pick(locales.From(cx), "from", p.from, options),
		core.Icon{SVGFunc: lucide.ArrowRight, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink, Color: core.ColorTextMuted}},
		pick(locales.To(cx), "to", p.to, options))
}

// whole reads a setting that is a whole number, 0 when left empty.
func whole(text string) (int, bool) {
	if strings.TrimSpace(text) == "" {
		return 0, true
	}
	n, ok := input.Number(text)
	return n, ok && n > 0
}

// decimal reads a setting that may have a fraction, nil when left empty.
func decimal(text string) (*float64, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, true
	}
	n, err := strconv.ParseFloat(strings.Replace(input.Narrow(text), ",", ".", 1), 64)
	return &n, err == nil && n >= 0
}

// valid holds Send until there is what the settings need.
func (p *playground) valid(schema Schema, use Use) bool {
	return p.settingsFit(schema, use) && !p.reading.Busy() && (use != UseRank || len(p.documents()) > 0) && (use != UseLook || p.lookReady())
}

// settingsFit reports whether the model takes the settings as they are, with none of their fields marked invalid.
func (p *playground) settingsFit(schema Schema, use Use) bool {
	fits := func(name string, value *core.Signal[string]) bool { return schema.Fields[name].fits(name, value.Get()) }
	switch use {
	case UseChat:
		_, ok := whole(p.maxTokens.Get())
		return ok && fits("temperature", p.temperature)
	case UseImage:
		return fits("width", p.imageWidth) && fits("height", p.imageHeight) && fits(schema.stepsField(), p.steps) && fits("seed", p.seed)
	case UseSummarize:
		return fits("max_length", p.limit)
	}
	return true
}

// documents are the lines to rank.
func (p *playground) documents() []string {
	var out []string
	for line := range strings.Lines(p.contexts.Get()) {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// send starts a run on the draft with the settings as they are now.
func (p *playground) send(schema Schema, use Use) {
	prompt := strings.TrimSpace(p.draft.GetUntracked())
	number := func(s *core.Signal[string]) int { n, _ := whole(s.GetUntracked()); return n }
	c, model := p.client, p.model.Name
	var request func(ctx context.Context, r *run) error
	var messages []Message
	draft := ""
	pictures := p.pictures.GetUntracked()
	switch use {
	case UseChat:
		messages = p.history(prompt, pictures)
		p.pictures.Set(nil)
		r := ChatRequest{Messages: messages, MaxTokens: number(p.maxTokens)}
		if system := strings.TrimSpace(p.system.GetUntracked()); system != "" {
			r.Messages = append([]Message{{Role: "system", Content: system}}, messages...)
		}
		r.Temperature, _ = decimal(p.temperature.GetUntracked())
		request = func(ctx context.Context, run *run) error { return p.stream(ctx, run, r) }
	case UseImage:
		r := ImageRequest{Prompt: prompt, Without: strings.TrimSpace(p.without.GetUntracked()), Width: number(p.imageWidth), Height: number(p.imageHeight), Steps: number(p.steps), Seed: number(p.seed)}
		request = func(ctx context.Context, run *run) error {
			picture, err := c.Image(ctx, model, r)
			p.give(run, &answer{picture: &picture}, err)
			return err
		}
	case UseEmbed:
		request = func(ctx context.Context, run *run) error {
			vectors, err := c.Embed(ctx, model, prompt)
			if err == nil {
				p.give(run, &answer{vector: vectors[0]}, nil)
			}
			return err
		}
	case UseTranslate:
		from, to := p.from.GetUntracked(), p.to.GetUntracked()
		request = p.write(func(ctx context.Context) (string, error) { return c.Translate(ctx, model, prompt, from, to) })
	case UseSummarize:
		limit := number(p.limit)
		request = p.write(func(ctx context.Context) (string, error) { return c.Summarize(ctx, model, prompt, limit) })
	case UseClassify:
		request = func(ctx context.Context, run *run) error {
			labels, err := c.Classify(ctx, model, prompt)
			scores := make([]score, len(labels))
			for i, l := range labels {
				scores[i] = score{l.Name, l.Score}
			}
			p.give(run, &answer{scores: scores}, err)
			return err
		}
	case UseRank:
		documents := core.Untracked(p.cx, p.documents)
		request = func(ctx context.Context, run *run) error {
			ranked, err := c.Rank(ctx, model, prompt, documents)
			scores := make([]score, len(ranked))
			for i, r := range ranked {
				scores[i] = score{documents[r.Index], r.Score}
			}
			p.give(run, &answer{scores: scores}, err)
			return err
		}
	case UseSpeak:
		voice := p.voice.GetUntracked()
		request = func(ctx context.Context, run *run) error {
			speech, err := c.Speak(ctx, model, prompt, voice)
			p.give(run, &answer{speech: &speech}, err)
			return err
		}
	case UseLook:
		// The picture stays for the next question about it.
		task := p.look.GetUntracked()
		if task == LookDescribe {
			// Nor is a text for one of the other tasks lost.
			draft, prompt = p.draft.GetUntracked(), ""
		}
		request = p.lookAt(LookRequest{Task: task, Picture: pictures[0], Text: prompt})
		switch task {
		case LookDescribe:
			prompt = lookName(p.cx, task)
		case LookFind, LookPoint:
			prompt = locales.TaskFor(p.cx, lookName(p.cx, task), prompt)
		}
	}
	p.draft.Set(draft)
	p.start(prompt, pictures, messages, request)
}

// classifyPicture asks what the first of pictures shows.
func (p *playground) classifyPicture(pictures []Picture) {
	c, model := p.client, p.model.Name
	p.start("", pictures[:1], nil, func(ctx context.Context, run *run) error {
		labels, err := c.ClassifyPicture(ctx, model, pictures[0])
		scores := make([]score, len(labels))
		for i, l := range labels {
			scores[i] = score{l.Name, l.Score}
		}
		p.give(run, &answer{scores: scores}, err)
		return err
	})
}

// history is the conversation so far, without the turns that failed, and prompt with its pictures after it.
func (p *playground) history(prompt string, pictures []Picture) []Message {
	var out []Message
	for _, r := range p.runs.GetUntracked() {
		if text := r.text.GetUntracked(); text != "" {
			out = append(out, Message{Role: "user", Content: r.prompt, Pictures: r.pictures}, Message{Role: "assistant", Content: text})
		}
	}
	return append(out, Message{Role: "user", Content: prompt, Pictures: pictures})
}

// forget deletes the newest run's copy of a recording: the app's to delete, once nothing asks for it again.
func (p *playground) forget() {
	if p.recording != "" {
		_ = os.Remove(p.recording)
		p.recording = ""
	}
}

// start adds a run and sends it.
func (p *playground) start(prompt string, pictures []Picture, messages []Message, request func(ctx context.Context, r *run) error) {
	p.forget()
	p.next++
	r := &run{id: p.next, prompt: prompt, pictures: pictures, request: request, messages: messages, status: core.NewSignal(p.cx, chat.Running), text: core.NewSignal(p.cx, ""), reasoning: core.NewSignal(p.cx, ""),
		answer: core.NewSignal[*answer](p.cx, nil), usage: core.NewSignal(p.cx, Usage{}), cut: core.NewSignal(p.cx, false), took: core.NewSignal(p.cx, time.Duration(0)), err: core.NewSignal[error](p.cx, nil)}
	p.runs.Set(append(slices.Clone(p.runs.GetUntracked()), r))
	p.state.JumpToLatest()
	p.execute(r)
}

func (p *playground) retry(r *run) {
	r.status.Set(chat.Running)
	r.text.Set("")
	r.reasoning.Set("")
	r.answer.Set(nil)
	r.usage.Set(Usage{})
	r.cut.Set(false)
	r.err.Set(nil)
	p.state.JumpToLatest()
	p.execute(r)
}

// execute sends r on a goroutine of its own. It goes on while the user looks at another model, and leaving the view cancels it.
func (p *playground) execute(r *run) {
	var ctx context.Context
	p.cx.Run(func() { ctx = p.cx.Context() })
	ctx, r.cancel = context.WithCancel(ctx)
	go func() {
		start := time.Now()
		err := r.request(ctx, r)
		took := time.Since(start)
		// Read before cancel: the user's Stop is what ended the run, whatever error it surfaced as.
		stopped := ctx.Err() != nil
		r.cancel()
		p.cx.Post(func() {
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

func (p *playground) stop() {
	if r := core.Untracked(p.cx, p.last); r != nil {
		r.cancel()
	}
}

// give shows a when err is nil.
func (p *playground) give(r *run, a *answer, err error) {
	if err == nil {
		p.cx.Post(func() { r.answer.Set(a) })
	}
}

// write is a request whose answer is a text that comes whole.
func (p *playground) write(work func(ctx context.Context) (string, error)) func(ctx context.Context, r *run) error {
	return func(ctx context.Context, r *run) error {
		text, err := work(ctx)
		if err == nil {
			p.cx.Post(func() { r.text.Set(text) })
		}
		return err
	}
}

// stream shows a chat's answer as it comes.
func (p *playground) stream(ctx context.Context, r *run, request ChatRequest) error {
	for chunk, err := range p.client.Chat(ctx, p.model.Name, request) {
		if err != nil {
			return err
		}
		p.cx.Post(func() {
			if chunk.Text != "" {
				r.text.Update(func(t string) string { return t + chunk.Text })
			}
			if chunk.Reasoning != "" {
				r.reasoning.Update(func(t string) string { return t + chunk.Reasoning })
			}
			if chunk.Usage != nil {
				r.usage.Set(*chunk.Usage)
			}
			if chunk.Finish == "length" || request.MaxTokens > 0 && r.usage.GetUntracked().Completion >= request.MaxTokens {
				r.cut.Set(true)
			}
		})
	}
	return nil
}

// maxAudio bounds a recording to the size of request Cloudflare's API takes.
const maxAudio = 100 << 20

func (p *playground) pickAudio() {
	p.cx.PickFiles(core.PickFilesOptions{Types: []string{"audio/*"}, TypesName: locales.Audio(p.cx)}, func(files []core.File, err error) {
		if err != nil {
			kit.Fail(p.cx, err)
		}
		if len(files) == 0 {
			return
		}
		file := files[0]
		language := strings.TrimSpace(p.language.GetUntracked())
		tooLarge := errors.New(locales.TooLarge(p.cx, kit.Bytes(p.cx, maxAudio)))
		p.start(file.Name, nil, nil, p.write(func(ctx context.Context) (string, error) {
			f, err := file.Open()
			if err != nil {
				return "", err
			}
			defer f.Close()
			audio, err := io.ReadAll(io.LimitReader(f, maxAudio+1))
			if err != nil {
				return "", err
			}
			if len(audio) > maxAudio {
				return "", tooLarge
			}
			contentType := file.MIME
			if contentType == "" || contentType == "application/octet-stream" {
				contentType = http.DetectContentType(audio)
			}
			t, err := p.client.Transcribe(ctx, p.model.Name, audio, contentType, language)
			return t.Text, err
		}))
		// iOS and Android hand over a copy.
		if file.Temporary {
			p.recording = file.Path
		}
	})
}

// explain is err in words fit to show. Workers AI answers with statuses that mean something else in the rest of the API: 429 when the day's free allocation is used up or no GPU is free, 403 when a model needs a plan or its terms accepted. Its own words say which.
func explain(cx *core.Scope, err error) string {
	if e, ok := session.AsAPIError(err); ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code >= 3000 && p.Code < 6000 && p.Message != "" }) {
		return e.Error()
	}
	switch {
	case errors.Is(err, ErrCutOff):
		return locales.CutOff(cx)
	case errors.Is(err, errAnswer):
		return locales.Unreadable(cx)
	}
	return kit.Explain(cx, err)
}

// vectorText is a vector as JSON, which other tools read.
func vectorText(vector []float64) string {
	data, _ := json.Marshal(vector)
	return string(data)
}
