package workflows

import (
	"bytes"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/ui"
	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows/locales"
)

func statusName(cx *core.Scope, s Status) string {
	switch s {
	case Queued:
		return locales.Queued(cx)
	case Running:
		return locales.Running(cx)
	case Waiting:
		return locales.Waiting(cx)
	case WaitingForPause:
		return locales.Pausing(cx)
	case Paused:
		return locales.Paused(cx)
	case RollingBack:
		return locales.RollingBack(cx)
	case Complete:
		return locales.Complete(cx)
	case Errored:
		return locales.Errored(cx)
	case Terminated:
		return locales.Terminated(cx)
	}
	return string(s)
}

func statusColor(s Status) ui.BadgeVariant {
	switch s {
	case Running:
		return ui.BadgeAccent
	case WaitingForPause, Paused, RollingBack:
		return ui.BadgeWarn
	case Complete:
		return ui.BadgeSuccess
	case Errored:
		return ui.BadgeDanger
	}
	return ui.BadgeNeutral
}

func statusBadge(cx *core.Scope, id string, status func() Status) core.Node {
	return ui.Badge{TextFunc: func() string { return statusName(cx, status()) }, VariantFunc: func() ui.BadgeVariant { return statusColor(status()) }, TestID: id}
}

// moving reports whether an instance changes without anybody's doing within moments, unlike one that sleeps or waits.
func (s Status) moving() bool {
	return s == Queued || s == Running || s == WaitingForPause || s == RollingBack
}

// countsText is how many instances a workflow has by status, on one line.
func countsText(cx *core.Scope, counts map[Status]int) string {
	var parts []string
	for _, s := range Statuses() {
		if n := counts[s]; n > 0 {
			parts = append(parts, locales.Count(cx, statusName(cx, s), n))
		}
	}
	return strings.Join(parts, " · ")
}

func sourceName(cx *core.Scope, source, event string) string {
	switch source {
	case SourceAPI:
		return locales.Api(cx)
	case SourceBinding:
		return locales.Worker(cx)
	case SourceCron:
		return locales.Schedule(cx)
	case SourceEvent:
		if event != "" {
			return event
		}
		return locales.Event(cx)
	case "", "unknown":
		return locales.Unknown(cx)
	}
	return source
}

// lengthUnits are the units took writes in, the largest first.
var lengthUnits = []struct {
	size time.Duration
	name string
}{{24 * time.Hour, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}, {time.Second, "second"}}

// took writes how long something lasted in its two largest units: "3 hr 12 min", "2.3 sec", "412 ms".
func took(cx *core.Scope, d time.Duration) string {
	lang := cx.Env().Language()
	short := func(n float64, unit string) string { return i18n.FormatUnit(lang, n, unit, i18n.ShortWidth) }
	d = max(d, 0)
	if d < time.Second {
		return short(float64(d.Milliseconds()), "millisecond")
	}
	if d < 10*time.Second {
		return short(math.Round(d.Seconds()*10)/10, "second")
	}
	d = d.Round(time.Second)
	i := slices.IndexFunc(lengthUnits, func(u struct {
		size time.Duration
		name string
	}) bool {
		return d >= u.size
	})
	text := short(float64(d/lengthUnits[i].size), lengthUnits[i].name)
	if i+1 < len(lengthUnits) {
		if rest := d % lengthUnits[i].size / lengthUnits[i+1].size; rest > 0 {
			text += " " + short(float64(rest), lengthUnits[i+1].name)
		}
	}
	return text
}

// between is how long something from start to end lasted, or lasts so far while it has no end, empty when it never started.
func between(cx *core.Scope, start, end time.Time) string {
	if start.IsZero() {
		return ""
	}
	if end.IsZero() {
		end = time.Now()
	}
	return took(cx, end.Sub(start))
}

// configured writes a length of a Retry's: milliseconds, or a number and its unit in English, which is what Cloudflare takes.
func configured(cx *core.Scope, s string) string {
	if s == DynamicDelay {
		return locales.ByCode(cx)
	}
	if ms, err := strconv.ParseFloat(s, 64); err == nil {
		return took(cx, time.Duration(ms)*time.Millisecond)
	}
	number, unit, _ := strings.Cut(strings.TrimSpace(s), " ")
	n, err := strconv.ParseFloat(number, 64)
	unit = strings.TrimSuffix(strings.TrimSpace(unit), "s")
	if err != nil || !slices.Contains([]string{"second", "minute", "hour", "day", "week", "month", "year"}, unit) {
		return s
	}
	return i18n.FormatUnit(cx.Env().Language(), n, unit, i18n.LongWidth)
}

// typeName is what a step does.
func typeName(cx *core.Scope, t StepType) string {
	switch t {
	case StepDo:
		return locales.Step(cx)
	case StepSleep:
		return locales.Sleep(cx)
	case StepWait:
		return locales.Wait(cx)
	case StepRollback:
		return locales.Rollback(cx)
	case StepTermination:
		return locales.Termination(cx)
	}
	return string(t)
}

func stepTitle(cx *core.Scope, s Step) string {
	if s.Name == "" {
		return typeName(cx, s.Type)
	}
	return s.Title()
}

// stepState is where a step of an instance with that status is, in a word and its colour.
func stepState(cx *core.Scope, s Step, in Status) (string, ui.BadgeVariant) {
	switch {
	case s.Type == StepTermination:
		return locales.Terminated(cx), ui.BadgeNeutral
	case s.Failed && s.Type == StepWait:
		return locales.TimedOut(cx), ui.BadgeDanger
	case s.Failed:
		return locales.Errored(cx), ui.BadgeDanger
	case s.Done && s.Type == StepWait:
		return locales.Received(cx), ui.BadgeSuccess
	case s.Done:
		return locales.Complete(cx), ui.BadgeSuccess
	case in.Finished():
		return locales.Interrupted(cx), ui.BadgeNeutral
	case s.Type == StepSleep:
		return locales.Sleeping(cx), ui.BadgeNeutral
	case s.Type == StepWait:
		return locales.Waiting(cx), ui.BadgeNeutral
	}
	if n := len(s.Attempts); n > 0 && s.Attempts[n-1].Failed {
		return locales.Retrying(cx), ui.BadgeWarn
	}
	return locales.Running(cx), ui.BadgeAccent
}

// oneLine is the start of text without its line breaks, for a table's cell.
func oneLine(text string) string {
	const most = 300
	if len(text) > most {
		text = strings.ToValidUTF8(text[:most], "") + "…"
	}
	return strings.Join(strings.Fields(text), " ")
}

// maxShown is the longest text the page shows, past which it would lag; it can still be copied and saved.
const maxShown = 1 << 20

// isText reports whether data reads as text: UTF-8 without the control characters only other data has.
func isText(data []byte) bool {
	return utf8.Valid(data) && !bytes.ContainsFunc(data, func(r rune) bool { return r < ' ' && !strings.ContainsRune("\t\n\r\f\x1b", r) })
}

// pretty indents text when it is a JSON object or array, and says which language it is in.
func pretty(text string) (shown, language string) {
	if !gjson.Valid(text) {
		return text, ""
	}
	r := gjson.Parse(text)
	if !r.IsObject() && !r.IsArray() {
		return text, ""
	}
	var wide bytes.Buffer
	if segjson.Indent(&wide, []byte(r.Raw), "", "  ") != nil || wide.Len() > maxShown {
		return text, "json"
	}
	return wide.String(), "json"
}

// fileName is a name for something called name as a file with extension ext, without what file systems refuse.
func fileName(name, ext string) string {
	name = strings.Trim(strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name), ". ")
	if name == "" {
		name = "output"
	}
	return name + ext
}

// jsonProblem is what is wrong with text as an instance's parameters or an event's payload, empty for nothing.
func jsonProblem(cx *core.Scope, text string) string {
	switch {
	case len(text) > MaxPayload:
		return locales.TooLong(cx)
	case strings.TrimSpace(text) != "" && !gjson.Valid(text):
		return locales.BadJson(cx)
	}
	return ""
}

// jsonField is a field for JSON kept in value, with what is wrong with it under it.
func jsonField(cx *core.Scope, label, id string, value *core.Signal[string]) core.Node {
	problem := func() string { return jsonProblem(cx, value.Get()) }
	return kit.Field{Label: label, Control: core.VStack(core.Style{Gap: 4},
		ui.Input{Label: label, Value: value.Get, OnChange: value.Set, Placeholder: "{}", Multiline: true, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, Invalid: func() bool { return problem() != "" }, TestID: id,
			Style: core.Style{FontFamily: ui.Mono, FontSize: 12, MinHeight: core.Pt(140), MaxHeight: core.Pt(280), Width: core.Pct(100)}},
		note(problem, id+"-problem"))}
}

// nameField is a field for an instance's ID or an event's type kept in value, with what is wrong with it under it. hint shows while it is empty.
func nameField(label, id, hint, wrong string, value *core.Signal[string]) core.Node {
	problem := func() string {
		if text := value.Get(); text != "" && !ValidID(text) {
			return wrong
		}
		return ""
	}
	return kit.Field{Label: label, Control: core.VStack(core.Style{Gap: 4},
		kit.Entry{Input: ui.Input{Label: label, Value: value.Get, OnChange: value.Set, Placeholder: hint, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, Invalid: func() bool { return problem() != "" }, TestID: id}},
		note(problem, id+"-problem"))}
}

// note is a line in the colour of a mistake while text has something to say.
func note(text func() string, id string) core.Node {
	return core.Show{When: func() bool { return text() != "" }, Then: func(*core.Scope) core.Node {
		return core.Text{ContentFunc: text, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: id}
	}}
}

func row(title, text string) core.Node {
	return ui.FormRow{Title: title, Value: func() string { return text }}
}

// foot is the line under a table, for text and what goes on.
func foot(text func() string, end core.Node) core.Node {
	return core.HStack(core.Style{Gap: 8, MinHeight: core.Pt(34), FlexShrink: core.NoShrink, AlignItems: core.AlignCenter, Padding: core.Symmetric(6, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine},
		core.Text{TestID: "foot", ContentFunc: text, MaxLines: 2, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}, end)
}
