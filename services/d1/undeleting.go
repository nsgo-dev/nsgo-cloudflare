package d1

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
)

// undeleting brings deleted databases back. It belongs to the view: the page of a database is gone by the time its deletion is undone.
type undeleting struct {
	p    *page
	cx   *core.Scope
	open *core.Signal[bool]
	// last is the database deleted here last.
	last Database
}

func newUndeleting(cx *core.Scope, p *page) *undeleting {
	return &undeleting{p: p, cx: cx, open: core.NewSignal(cx, false)}
}

// offer says that db is deleted, and offers to undo that.
func (u *undeleting) offer(db Database) {
	u.last = db
	// Each has its own, as another deletion may be undone while this one is.
	task := kit.NewTask(u.cx)
	kit.Offer(u.cx, locales.Deleted(u.cx), locales.UndoDelete(u.cx), func() {
		task.Run(func(ctx context.Context) error {
			_, err := u.p.client.Undelete(ctx, u.p.AccountID, db.ID, "")
			if err != nil {
				// It may be back all the same, when only the answer was lost.
				u.cx.Post(u.p.databases.Refetch)
			}
			return err
		}, func() { u.done(db.ID) })
	})
}

func (u *undeleting) done(id string) {
	if u.last.ID == id {
		u.last = Database{}
	}
	kit.Notify(u.cx, locales.Undeleted(u.cx))
	u.p.databases.Refetch()
}

// form asks for the ID of a database deleted earlier, and starts with that of the last one deleted here.
func (u *undeleting) form(cx *core.Scope) core.Node {
	id, name := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	cx.Effect(func() {
		if u.open.Get() {
			id.Set(u.last.ID)
			name.Set("")
		}
	})
	valid := func() bool { return ValidDatabaseID(strings.TrimSpace(id.Get())) }
	return kit.Form{Open: u.open, Title: locales.Undelete(cx), Action: locales.UndeleteAction(cx), TestID: "undelete-form", Valid: valid, Done: func() { u.done(strings.TrimSpace(id.GetUntracked())) }, Reload: u.p.databases.Refetch,
		Submit: func() func(ctx context.Context) error {
			id, name := strings.TrimSpace(id.GetUntracked()), strings.TrimSpace(name.GetUntracked())
			return func(ctx context.Context) error {
				_, err := u.p.client.Undelete(ctx, u.p.AccountID, id, name)
				return err
			}
		},
		Fields: []core.Node{
			kit.TextField(locales.Id(cx), id, ui.Input{AutoFocus: true, Placeholder: "00000000-0000-0000-0000-000000000000", Style: core.Style{FontFamily: ui.Mono, FontSize: 12}, TestID: "undelete-id"}),
			kit.TextField(locales.NewName(cx), name, ui.Input{Placeholder: locales.SameNameAsBefore(cx), TestID: "undelete-name"}),
			core.Text{Content: locales.UndeleteNote(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
		}}
}
