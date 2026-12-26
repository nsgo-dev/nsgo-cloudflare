package dns

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns/locales"
)

// Cloudflare tells what a scan found so far but not when it is over: the page asks looks times, scanEvery apart.
const (
	looks     = 15
	scanEvery = 2 * time.Second
)

// scanPage is a page of the view: the records a scan finds at the domain's present DNS provider, to add or to discard.
type scanPage struct {
	*page
	cx *core.Scope
	// found is what the scan has found so far, and left how often to ask for more.
	found *core.Signal[[]Record]
	left  *core.Signal[int]
	// out has those that the user unchecked, by what they are, since another scan gives them other IDs: what is found later comes checked.
	out *core.Signal[map[string]bool]
	// discarded has the IDs of those that are gone, which an answer from before that still has.
	discarded map[string]bool
	// asks reads and starts the scan, and reviews answers it.
	asks, reviews *kit.Task
	confirm       *kit.Confirm
}

type scanState uint8

const (
	scanLooking scanState = iota
	scanFailed
	scanNothing
	scanFound
)

func (p *page) scan(cx *core.Scope, back func()) kit.Page {
	s := &scanPage{page: p, cx: cx, found: core.NewSignalFunc[[]Record](cx, nil, nil), left: core.NewSignal(cx, looks), out: core.NewSignalFunc(cx, map[string]bool{}, nil), discarded: map[string]bool{},
		asks: kit.NewTask(cx), reviews: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	fresh := core.NewMemoFunc(cx, s.fresh, nil).Get
	some := func() bool { return len(fresh()) > 0 }
	state := core.NewMemo(cx, func() scanState {
		switch {
		case some():
			return scanFound
		case s.asks.Err() != nil:
			return scanFailed
		case s.looking():
			return scanLooking
		}
		return scanNothing
	})
	cx.Post(func() { s.look(false) })
	return kit.Page{Title: locales.Scan(cx), TestID: "scan", Back: back,
		Actions: []core.Node{ui.Button{Text: locales.ScanAgain(cx), Variant: ui.ButtonSecondary, Busy: s.looking, OnPress: func() { s.look(true) }, TestID: "scan-again"}},
		Body: core.Group{s.confirm, core.VStack(ui.FillRest,
			core.Text{Content: locales.ScanMisses(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: core.Symmetric(8, kit.Gutter)}), TestID: "scan-misses"},
			core.Show{When: some, Then: func(cx *core.Scope) core.Node {
				return core.Group{s.bar(cx, fresh), kit.Trouble(cx, s.asks.Err, func() { s.look(true) })}
			}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				switch state.Get() {
				case scanFailed:
					return kit.Failure(cx, s.asks.Err, func() { s.look(false) })
				case scanLooking:
					return core.VStack(core.Style{Padding: core.All(kit.Gutter)}, ui.Skeleton{Lines: 5, Label: locales.Scanning(cx), TestID: "scanning"})
				case scanNothing:
					return kit.Blank{Icon: lucide.SearchX, Title: locales.ScanNone(cx), TestID: "scan-none"}
				}
				return s.table(cx, fresh)
			}),
		)}}
}

func (s *scanPage) looking() bool { return s.left.Get() > 0 && s.asks.Err() == nil }

// look scans, and then asks for what it finds. Unless again is set, what an earlier scan found and nobody answered shows without another one. That scan may still be at it, so the page asks for more all the same.
func (s *scanPage) look(again bool) {
	s.left.Set(looks)
	clear(s.discarded)
	var found []Record
	s.asks.RunQuiet(func(ctx context.Context) (err error) {
		if !again {
			// What goes wrong here goes wrong with the scan too, which then says so.
			if found, err = s.client.Found(ctx, s.ZoneID); err == nil && len(found) > 0 {
				return nil
			}
		}
		return s.client.Scan(ctx, s.ZoneID)
	}, func() {
		if len(found) > 0 {
			s.found.Set(found)
		}
		s.wait()
	})
}

// wait asks a little later for what the scan has found, until it has asked often enough.
func (s *scanPage) wait() {
	s.cx.Run(func() {
		s.cx.AfterFunc(scanEvery, func() {
			var found []Record
			s.asks.RunQuiet(func(ctx context.Context) (err error) {
				found, err = s.client.Found(ctx, s.ZoneID)
				return err
			}, func() {
				s.found.Set(slices.DeleteFunc(appended(s.found.GetUntracked(), found), func(r Record) bool { return s.discarded[r.ID] }))
				s.left.Set(s.left.GetUntracked() - 1)
				if s.left.GetUntracked() > 0 {
					s.wait()
				}
			})
		})
	})
}

// appended is found with what was shown first, in the order it had: put in above the rows on the screen, a record would be out of sight, and be added unseen.
func appended(shown, found []Record) []Record {
	places := map[string]int{}
	for i, r := range shown {
		places[what(r)] = i
	}
	place := func(r Record) int {
		if i, ok := places[what(r)]; ok {
			return i
		}
		return len(shown)
	}
	slices.SortStableFunc(found, func(a, b Record) int { return cmp.Compare(place(a), place(b)) })
	return found
}

// what is what makes two records the same one. Cloudflare keeps the text of some TXT records in quotes, and of others as it was given.
func what(r Record) string {
	content := r.Content
	if r.Type == "TXT" {
		content = strings.Trim(content, `"`)
	}
	return r.Type + " " + strings.ToLower(r.Name) + " " + content
}

// fresh are the found records that the zone does not have, each once.
func (s *scanPage) fresh() []Record {
	has := map[string]bool{}
	list, _ := s.records.Get()
	for _, r := range list {
		has[what(r)] = true
	}
	return slices.DeleteFunc(slices.Clone(s.found.Get()), func(r Record) bool {
		old := has[what(r)]
		has[what(r)] = true
		return old
	})
}

// chosen are those of list that are checked.
func (s *scanPage) chosen(list []Record) []Record {
	out := s.out.Get()
	return slices.DeleteFunc(slices.Clone(list), func(r Record) bool { return out[what(r)] })
}

func (s *scanPage) choose(on bool, list ...Record) {
	out := maps.Clone(s.out.GetUntracked())
	for _, r := range list {
		if on {
			delete(out, what(r))
		} else {
			out[what(r)] = true
		}
	}
	s.out.Set(out)
}

// bar has what can be done with the checked records.
func (s *scanPage) bar(cx *core.Scope, fresh func() []Record) core.Node {
	count := core.NewMemo(cx, func() int { return len(s.chosen(fresh())) }).Get
	all := func() bool { return count() == len(fresh()) }
	none := func() bool { return count() == 0 }
	chosen := func() []Record { return core.Untracked(cx, func() []Record { return s.chosen(fresh()) }) }
	return kit.Bar(
		ui.Checkbox{Label: locales.SelectAll(cx), Checked: all, Indeterminate: func() bool { return !all() && !none() }, TestID: "select-all", OnChange: func(on bool) { s.choose(on, core.Untracked(cx, fresh)...) }},
		core.Text{ContentFunc: func() string { return locales.Selected(cx, count()) }, Style: ui.TypeLabel, TestID: "selected"},
		core.Spacer(),
		ui.Button{Text: locales.Discard(cx), Variant: ui.ButtonGhost, Disabled: func() bool { return none() || s.reviews.Busy() }, TestID: "scan-discard", OnPress: func() { s.discard(chosen()) }},
		ui.Button{Text: locales.ScanAdd(cx), Busy: s.reviews.Busy, Disabled: none, TestID: "scan-add", OnPress: func() { s.add(chosen()) }},
	)
}

// add puts list into the zone, and goes back to the zone's records once nothing else is left to decide.
func (s *scanPage) add(list []Record) {
	var added []Record
	s.reviews.Run(func(ctx context.Context) (err error) {
		added, err = s.client.Review(ctx, s.ZoneID, list, nil)
		// The records may be there although the answer is not, as after leaving this page, which the zone's list outlives.
		s.page.cx.Post(s.records.Refetch)
		return err
	}, func() {
		kit.Notify(s.page.cx, locales.Imported(s.page.cx, len(added)))
		s.answered(added)
		if len(s.found.GetUntracked()) == 0 && !core.Untracked(s.cx, s.looking) {
			s.nav.Pop(1)
		}
	})
}

func (s *scanPage) discard(list []Record) {
	ids := make([]string, len(list))
	for i, r := range list {
		ids[i] = r.ID
	}
	s.confirm.Ask(locales.DiscardTitle(s.cx, len(list)), locales.DiscardText(s.cx), locales.Discard(s.cx),
		func(ctx context.Context) error { _, err := s.client.Review(ctx, s.ZoneID, nil, ids); return err },
		func() {
			for _, id := range ids {
				s.discarded[id] = true
			}
			s.answered(list)
		})
}

// answered takes list off what was found, and with it what stays hidden for being in the zone already.
func (s *scanPage) answered(list []Record) {
	gone := map[string]bool{}
	for _, r := range list {
		gone[what(r)] = true
	}
	s.found.Set(slices.DeleteFunc(core.Untracked(s.cx, s.fresh), func(r Record) bool { return gone[what(r)] }))
}

// table is the found records. Their checkboxes lead in a wide table, and end the row where its columns stack.
func (s *scanPage) table(cx *core.Scope, fresh func() []Record) core.Node {
	width := core.NewSignal(cx, core.Points(0))
	narrow := core.NewMemo(cx, func() bool { return width.Get() < kit.CompactWidth })
	name := func(r Record) string { return r.Type + " " + r.Name }
	check := kit.Column[Record]{Width: 16, Trailing: true, Cell: func(cx *core.Scope, row func() Record) core.Node {
		return ui.Checkbox{LabelFunc: func() string { r := row(); return locales.Select(cx, name(r), r.Content) }, Checked: func() bool { return !s.out.Get()[what(row())] },
			OnChange: func(on bool) { s.choose(on, core.Untracked(cx, row)) }}
	}}
	columns := s.columns(cx)
	return core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
		all := slices.Insert(slices.Clone(columns), 0, check)
		if narrow.Get() {
			all = append(slices.Clone(columns), check)
		}
		return kit.Table[Record]{TestID: "found", Label: locales.Scan(cx), Rows: fresh, Key: func(r Record) string { return r.ID }, Name: name, Columns: all}
	})}}
}
