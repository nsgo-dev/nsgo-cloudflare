package main

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// maxJournal is how many requests a journal keeps, the newest.
const maxJournal = 5000

// journal is the diagnostic log: the requests since the user turned it on, in memory alone.
type journal struct {
	on preference[bool]
	// keeps is on, for the goroutines the requests come from.
	keeps atomic.Bool
	// api knows the paths of Cloudflare's API, and so which parts of one are an ID or a name.
	api  func() *cftest.Server
	mu   sync.Mutex
	kept []entry
}

// entry is a request without anything of whose it is.
type entry struct {
	at           time.Time
	method, path string
	status       int
	took         time.Duration
	code         int64
}

func newJournal(app *core.Scope) *journal {
	j := &journal{on: newPreference[bool](app, "log"), api: sync.OnceValue(cftest.Demo)}
	j.keeps.Store(j.on.GetUntracked())
	return j
}

func (j *journal) turn(on bool) {
	j.on.Set(on)
	j.keeps.Store(on)
	j.mu.Lock()
	defer j.mu.Unlock()
	if !on {
		j.kept = nil
	}
}

// hear is a session's OnRequest.
func (j *journal) hear(r session.Request) {
	if !j.keeps.Load() {
		return
	}
	// A path the app knows nothing of may have a name anywhere.
	e := entry{at: time.Now().UTC(), method: r.Method, path: cmp.Or(j.api().Pattern(r.Method, r.Path), "(another path)"), status: r.Status, took: r.Duration, code: r.Code}
	j.mu.Lock()
	defer j.mu.Unlock()
	// It may have been turned off meanwhile.
	if !j.keeps.Load() {
		return
	}
	if len(j.kept) == maxJournal {
		j.kept = append(j.kept[:0], j.kept[maxJournal/2:]...)
	}
	j.kept = append(j.kept, e)
}

// text is the file the user saves, under a line about the app.
func (j *journal) text(about string) []byte {
	j.mu.Lock()
	defer j.mu.Unlock()
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s\n\n", about)
	for _, e := range j.kept {
		status := "no answer"
		if e.status > 0 {
			status = fmt.Sprint(e.status)
		}
		fmt.Fprintf(&b, "%s %s %s %s %dms", e.at.Format("2006-01-02T15:04:05.000Z"), e.method, e.path, status, e.took.Milliseconds())
		if e.code > 0 {
			fmt.Fprintf(&b, " code %d", e.code)
		}
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// diagnostics are the log and what is left of crashes, for a report of a problem. Nothing is sent: the user saves a file and reads it before anyone else does.
func (s *state) diagnostics(cx *core.Scope) ui.SettingsGroup {
	items := []ui.SettingsItem{{ID: "log", Title: locales.DiagnosticLog(cx), Description: locales.LogHolds(cx), Control: ui.Switch{Label: locales.DiagnosticLog(cx), Checked: s.journal.on.Get, OnChange: s.journal.turn, TestID: "log"}}}
	if s.journal.on.Get() {
		items = append(items, ui.SettingsItem{ID: "save-log", Title: locales.LogSoFar(cx), Control: saveButton(cx, locales.SaveLog(cx), "save-log", func() {
			s.save("flaredeck-log", s.journal.text(core.Untracked(s.app, func() string { return about(s.app) })), nil)
		})})
	}
	if n := len(s.crashes.Get()); n > 0 {
		items = append(items, ui.SettingsItem{ID: "crashes", Title: locales.CrashReports(cx, n), Control: saveButton(cx, locales.SaveCrashes(cx), "save-crashes", s.saveCrashes)})
	}
	return ui.SettingsGroup{ID: "diagnostics", Title: locales.Diagnostics(cx), Items: items}
}

func saveButton(cx *core.Scope, label, id string, save func()) core.Node {
	return ui.Button{Text: locales.Save(cx), Label: label, Variant: ui.ButtonSecondary, Size: ui.SizeSmall, OnPress: save, TestID: id}
}

// save asks where to keep data, and runs done once it is there.
func (s *state) save(name string, data []byte, done func()) {
	s.app.SaveFile(core.SaveOptions{Name: name + "-" + time.Now().Format(time.DateOnly) + ".txt", MIME: "text/plain", Data: data}, func(ok bool, _ string, err error) {
		switch {
		case err != nil:
			s.notice.Set(locales.NotSaved(s.app, err.Error()))
		case ok && done != nil:
			done()
		}
	})
}

// findCrashes looks for what an earlier launch left as it crashed.
func (s *state) findCrashes() {
	go func() {
		// A folder that cannot be read has nothing to offer.
		found, _ := s.app.CrashReports()
		s.app.Post(func() { s.crashes.Set(found) })
	}()
}

// crashed reports whether there is a crash the user was not told of yet.
func (s *state) crashed() bool {
	all := s.crashes.Get()
	return len(all) > 0 && all[len(all)-1].Time.UnixMilli() > s.toldCrash.Get()
}

// dismissCrashes leaves them to the settings.
func (s *state) dismissCrashes() {
	if all := s.crashes.GetUntracked(); len(all) > 0 {
		s.toldCrash.Set(all[len(all)-1].Time.UnixMilli())
	}
}

// saveCrashes writes all of them to one file, and removes them once it is saved, but for those that could not be read.
func (s *state) saveCrashes() {
	all := s.crashes.GetUntracked()
	go func() {
		var b bytes.Buffer
		var read, left []core.CrashReport
		var failed error
		for _, c := range all {
			trace, err := readCrash(c)
			if err != nil {
				failed, left = err, append(left, c)
				continue
			}
			read = append(read, c)
			fmt.Fprintf(&b, "Flaredeck %s, %s, %s, %s\n\n", strings.TrimSpace(c.Version+" "+c.Build), c.Platform, c.Kind, c.Time.UTC().Format(time.RFC3339))
			b.Write(trace)
			b.WriteString("\n\n")
		}
		s.app.Post(func() {
			if failed != nil {
				s.notice.Set(locales.NotSaved(s.app, failed.Error()))
			}
			if len(read) == 0 {
				return
			}
			s.save("flaredeck-crash", b.Bytes(), func() {
				s.crashes.Set(left)
				go func() {
					for _, c := range read {
						_ = c.Acknowledge()
					}
				}()
			})
		})
	}()
}

func readCrash(c core.CrashReport) ([]byte, error) {
	trace, err := c.Open()
	if err != nil {
		return nil, err
	}
	defer trace.Close()
	return io.ReadAll(trace)
}

// crashBar offers what a crash left, once.
func (s *state) crashBar(cx *core.Scope) core.Node {
	return core.View{Role: core.RoleStatus, TestID: "crashed", Style: bar, Children: []core.Node{
		core.Text{Content: locales.Crashed(cx), Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})},
		saveButton(cx, locales.SaveCrashes(cx), "crash-save", s.saveCrashes),
		ui.IconButton{Icon: lucide.X, Label: locales.Close(cx), OnPress: s.dismissCrashes, TestID: "crash-close"},
	}}
}
