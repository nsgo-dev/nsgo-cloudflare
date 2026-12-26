package stream

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/stream/locales"
)

const (
	// leastDays and mostDays are how long Cloudflare keeps recordings it is to delete by itself.
	leastDays = 30
	mostDays  = 1096
	// keyExpiry is how long a copied key stays in the clipboard.
	keyExpiry = 5 * time.Minute
)

func (p *page) inputList(cx *core.Scope) core.Node {
	return core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, p.query, locales.SearchInputs(cx))),
		kit.Async[inputList]{Resource: p.inputs, IsEmpty: func(l inputList) bool { return len(l.Inputs) == 0 }, Empty: kit.Blank{Icon: lucide.RadioTower, Title: locales.NoInputs(cx), TestID: "no-inputs"},
			Then: func(cx *core.Scope, get func() inputList) core.Node {
				rows := func() []Input {
					q := p.query.Get()
					return slices.DeleteFunc(slices.Clone(get().Inputs), func(i Input) bool { return !kit.Matches(q, i.Name, i.ID) })
				}
				return core.VStack(ui.FillRest, kit.Table[Input]{TestID: "input", Label: locales.LiveInputs(cx), Rows: rows, Key: func(i Input) string { return i.ID }, OnOpen: func(i Input) { p.push(route{input: &i}) },
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Input]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(inputName), Text: inputName},
						{Title: locales.Created(cx), Width: 120, Compare: kit.ByTime(func(i Input) time.Time { return i.Created }), Text: func(i Input) string { return kit.Ago(cx, i.Created) }},
						{Title: locales.State(cx), Width: 96, Trailing: true, Text: func(i Input) string { return enabledText(cx, i) }, Cell: func(cx *core.Scope, row func() Input) core.Node { return enabledBadge(cx, row) }},
					}},
					core.Show{When: func() bool { return get().Total > len(get().Inputs) }, Then: func(cx *core.Scope) core.Node {
						return core.Text{TestID: "input-total", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: core.Symmetric(8, kit.Gutter)}), ContentFunc: func() string {
							return locales.ShownOf(cx, kit.Count(cx, float64(len(get().Inputs))), kit.Count(cx, float64(get().Total)))
						}}
					}})
			}})
}

func inputName(i Input) string {
	if i.Name != "" {
		return i.Name
	}
	return i.ID
}

func enabledText(cx *core.Scope, i Input) string {
	if i.Enabled {
		return locales.Open(cx)
	}
	return locales.Closed(cx)
}

func enabledBadge(cx *core.Scope, of func() Input) core.Node {
	return ui.Badge{TextFunc: func() string { return enabledText(cx, of()) }, VariantFunc: func() ui.BadgeVariant {
		if of().Enabled {
			return ui.BadgeSuccess
		}
		return ui.BadgeNeutral
	}, TestID: "enabled"}
}

// inputForm adds a live input, or edits one.
type inputForm struct {
	*page
	open    *core.Signal[bool]
	old     *core.Signal[Input]
	name    *core.Signal[string]
	enabled *core.Signal[bool]
	record  *core.Signal[bool]
	expires *core.Signal[bool]
	days    *core.Signal[float64]
	signed  *core.Signal[bool]
	origins *kit.Tags
	// saved shows the changed input on the page it was edited from, and again loads it there when nobody knows whether it was changed.
	saved func(Input)
	again func()
}

func newInputForm(p *page) *inputForm {
	cx := p.cx
	return &inputForm{page: p, open: core.NewSignal(cx, false), old: core.NewSignalFunc(cx, Input{}, nil), name: core.NewSignal(cx, ""), enabled: core.NewSignal(cx, true), record: core.NewSignal(cx, true), expires: core.NewSignal(cx, false), days: core.NewSignal(cx, 0.0), signed: core.NewSignal(cx, false), origins: kit.NewTags(cx, nil, cleanOrigins)}
}

// show opens the form on i, a new input while it has no ID.
func (f *inputForm) show(i Input) {
	f.old.Set(i)
	f.page.cx.Batch(func() {
		f.name.Set(i.Name)
		f.enabled.Set(i.Enabled)
		f.record.Set(i.Record)
		f.expires.Set(i.KeepDays > 0)
		f.days.Set(float64(max(i.KeepDays, leastDays)))
		f.signed.Set(i.Signed)
		f.origins.Set(i.Origins)
		f.open.Set(true)
	})
}

// fill sets in i what the fields say.
func (f *inputForm) fill(i *Input) {
	i.Name, i.Enabled, i.Record, i.Signed, i.Origins, i.KeepDays = strings.TrimSpace(f.name.Get()), f.enabled.Get(), f.record.Get(), f.signed.Get(), f.origins.Get(), 0
	if f.expires.Get() {
		i.KeepDays = int(f.days.Get())
	}
}

// same reports whether the form has nothing to change in a to make b of it.
func same(a, b Input) bool {
	return a.Name == b.Name && a.Enabled == b.Enabled && a.Record == b.Record && a.Signed == b.Signed && a.KeepDays == b.KeepDays && alike(a.Origins, b.Origins)
}

func (f *inputForm) render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := f.old.Get()
		toggle := func(title, detail string, s *core.Signal[bool], id string) core.Node {
			return ui.FormRow{Title: title, Detail: detail, Control: ui.Switch{Label: title, Checked: s.Get, OnChange: s.Set, TestID: id}}
		}
		var saved Input
		form := kit.Form{Open: f.open, Title: locales.EditInput(cx), TestID: "input-form",
			Reload: func() {
				f.inputs.Refetch()
				if old.ID != "" && f.again != nil {
					f.again()
				}
			},
			Fields: []core.Node{
				kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: true, TestID: "input-name"}),
				toggle(locales.TakesBroadcasts(cx), "", f.enabled, "input-enabled"),
				toggle(locales.Record(cx), locales.RecordText(cx), f.record, "input-record"),
				toggle(locales.DeleteRecordings(cx), "", f.expires, "input-expires"),
				core.Show{When: f.expires.Get, Then: func(cx *core.Scope) core.Node {
					return kit.Field{Label: locales.AfterDays(cx), Control: ui.NumberInput{Label: locales.AfterDays(cx), Value: f.days.Get, OnChange: f.days.Set, Min: leastDays, Max: mostDays, Step: 1, Precision: 1, Style: core.Style{Width: core.Pct(100)}, TestID: "input-days"}}
				}},
				toggle(locales.SignedOnly(cx), locales.SignedText(cx), f.signed, "input-signed"),
				originsField(cx, f.origins, "input-origins"),
			},
			Valid: func() bool {
				next := old
				f.fill(&next)
				return (next.Name != "" || old.Name == "") && !same(old, next)
			},
			Submit: func() func(ctx context.Context) error {
				next := old
				core.Untracked(cx, func() struct{} { f.fill(&next); return struct{}{} })
				elsewhere := errors.New(locales.InputChanged(cx))
				return func(ctx context.Context) (err error) {
					saved, err = f.client.EditInput(ctx, f.AccountID, old.ID, func(now *Input) error {
						if !same(*now, old) {
							return elsewhere
						}
						now.Name, now.Enabled, now.Record, now.Signed, now.Origins, now.KeepDays = next.Name, next.Enabled, next.Record, next.Signed, next.Origins, next.KeepDays
						return nil
					})
					return err
				}
			},
			Done: func() {
				kit.Notify(f.page.cx, locales.InputSaved(f.page.cx))
				if f.saved != nil {
					f.saved(saved)
				}
				f.inputs.Refetch()
			}}
		if old.ID == "" {
			form.Title, form.Action = locales.AddInput(cx), locales.Create(cx)
			form.Valid = func() bool { return strings.TrimSpace(f.name.Get()) != "" }
			form.Submit = func() func(ctx context.Context) error {
				next := old
				core.Untracked(cx, func() struct{} { f.fill(&next); return struct{}{} })
				return func(ctx context.Context) (err error) {
					saved, err = f.client.CreateInput(ctx, f.AccountID, next)
					return err
				}
			}
			form.Done = func() {
				f.inputs.Refetch()
				// Its page has what to broadcast with.
				if saved.ID != "" {
					f.push(route{input: &saved})
				}
			}
		}
		return form
	})
}

// inputPage is a live input's page.
type inputPage struct {
	*page
	cx  *core.Scope
	key int
	id  string
	// title is the page's until the input is here.
	title  string
	input  *core.Resource[Input]
	videos *core.Resource[Page]
	// lists counts the times the videos began anew, and older loads those before the ones here.
	lists  int
	older  *kit.Task
	reveal *core.Signal[bool]
}

func newInputPage(p *page, cx *core.Scope, key int, i Input) *inputPage {
	d := &inputPage{page: p, cx: cx, key: key, id: i.ID, title: inputName(i), older: kit.NewTask(cx), reveal: core.NewSignal(cx, false)}
	load := func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Input, error) {
		return p.client.Input(ctx, p.AccountID, i.ID)
	}
	if i.recording != nil {
		// It was just made, and is all here.
		d.input = core.NewResourceWithValue(cx, i, nil, load)
	} else {
		// The list leaves out how it records and its keys.
		d.input = core.NewResource(cx, nil, load)
	}
	d.videos = kit.NewResource(cx, p.Session, p.AccountID+"/"+i.ID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Page, error) {
		return p.client.List(ctx, p.AccountID, Query{Input: i.ID}, nil)
	})
	cx.Effect(func() {
		if d.videos.Loading() {
			d.lists++
			d.older.Stop()
			d.older.Reset()
		}
	})
	return d
}

func (d *inputPage) now() Input {
	i, _ := d.input.Get()
	return i
}

func (d *inputPage) screen(cx *core.Scope) base.NavPage {
	section, sign, _ := d.addresses(cx, func() watching {
		i := d.now()
		w := watching{id: i.ID, hls: i.HLS, dash: i.DASH, signed: i.Signed, embed: i.Embed}
		if i.Record {
			w.player = i.Player()
		}
		return w
	})
	known := func() bool { _, ok := d.input.Get(); return ok }
	return kit.Page{TitleFunc: func() string {
		if known() {
			return inputName(d.now())
		}
		return d.title
	}, Back: func() { d.nav.Pop(1) }, TestID: "input-page",
		Body: core.Group{kit.Async[Input]{Resource: d.input, Then: func(cx *core.Scope, _ func() Input) core.Node { return d.sections(cx, section) }}, sign},
		Actions: []core.Node{
			kit.Refresh(cx, d.input.Loading, func() {
				d.input.Refetch()
				d.videos.Refetch()
			}),
			kit.More(core.NewSignal(cx, false), locales.More(cx),
				ui.MenuItem{Text: locales.Rotate(cx), Icon: lucide.RefreshCw, Disabled: func() bool { return !known() }, TestID: "rotate", OnSelect: d.rotate},
				kit.InDashboard(cx, kit.DashInputs.In(d.AccountID)),
				ui.MenuItem{Text: locales.DeleteInput(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: d.delete}),
			ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, Disabled: func() bool { return !known() }, TestID: "edit", OnPress: func() {
				d.form.saved, d.form.again = func(i Input) { kit.Settle(d.cx, d.input, i) }, d.input.Refetch
				d.form.show(core.Untracked(cx, d.now))
			}},
		}}.Screen(cx)
}

func (d *inputPage) sections(cx *core.Scope, addresses core.Node) core.Node {
	plain := func(title string, text func(Input) string) core.Node {
		return core.Show{When: func() bool { return text(d.now()) != "" }, Then: func(cx *core.Scope) core.Node {
			return long(cx, title, func() string { return text(d.now()) })
		}}
	}
	secret := func(title string, text func(Input) string, id string) core.Node {
		return core.Show{When: func() bool { return text(d.now()) != "" }, Then: func(cx *core.Scope) core.Node {
			return d.secret(cx, title, func() string { return text(d.now()) }, id)
		}}
	}
	reveal := core.Dynamic(func(cx *core.Scope) core.Node {
		icon, label := lucide.Eye, locales.ShowKeys(cx)
		if d.reveal.Get() {
			icon, label = lucide.EyeOff, locales.HideKeys(cx)
		}
		return ui.IconButton{Icon: icon, Label: label, TestID: "reveal", OnPress: func() { d.reveal.Set(!d.reveal.GetUntracked()) }}
	})
	return kit.Scroll(
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.State(cx), Control: enabledBadge(cx, d.now)},
			ui.FormRow{Title: locales.Connection(cx), Value: func() string { return connectionText(cx, d.now().State) }, TestID: "connection"},
			ui.FormRow{Title: locales.Created(cx), Value: func() string { return kit.Time(cx, d.now().Created) }},
			ui.FormRow{Title: locales.Record(cx), Value: func() string { return kit.OnOff(cx, d.now().Record) }},
			core.Show{When: func() bool { return d.now().KeepDays > 0 }, Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.DeleteRecordings(cx), Value: func() string { return locales.AfterNDays(cx, d.now().KeepDays) }}
			}},
			ui.FormRow{Title: locales.SignedOnly(cx), Value: func() string { return kit.OnOff(cx, d.now().Signed) }},
			ui.FormRow{Title: locales.Origins(cx), DetailFunc: func() string { return originsText(cx, d.now().Origins) }},
			long(cx, locales.Id(cx), func() string { return d.id }),
		}},
		ui.FormSection{Title: locales.Broadcast(cx), TestID: "broadcast", Children: []core.Node{
			ui.FormRow{TitleFunc: func() string {
				if at := d.now().Rotated; !at.IsZero() {
					return locales.KeysFrom(cx, kit.Time(cx, at))
				}
				return locales.Keys(cx)
			}, TitleStyle: core.Style{Color: core.ColorTextMuted}, Control: reveal},
			plain(locales.RtmpsAddress(cx), func(i Input) string { return i.RTMPS.URL }),
			secret(locales.RtmpsKey(cx), func(i Input) string { return i.RTMPS.Key }, "rtmps-key"),
			plain(locales.SrtAddress(cx), func(i Input) string { return i.SRT.URL }),
			plain(locales.SrtStream(cx), func(i Input) string { return i.SRT.StreamID }),
			secret(locales.SrtPassphrase(cx), func(i Input) string { return i.SRT.Passphrase }, "srt-passphrase"),
			secret(locales.WhipAddress(cx), func(i Input) string { return i.WebRTC }, "whip"),
		}},
		addresses,
		core.Show{When: func() bool { return d.now().WebRTCPlay != "" }, Then: func(cx *core.Scope) core.Node {
			return ui.FormSection{Children: []core.Node{long(cx, locales.WhepAddress(cx), func() string { return d.now().WebRTCPlay })}}
		}},
		d.recordings(cx),
	)
}

// secret is a row of a key, hidden until all of them are shown.
func (d *inputPage) secret(cx *core.Scope, title string, text func() string, id string) core.Node {
	return ui.FormRow{Title: title, Below: core.Text{TestID: id, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string {
		if d.reveal.Get() {
			return text()
		}
		return strings.Repeat("•", 16)
	}}, Control: ui.IconButton{Icon: lucide.Copy, Label: locales.CopyKey(cx, title), TestID: "copy-" + id, OnPress: func() {
		cx.SetClipboard(core.Untracked(cx, text), core.ClipboardOptions{Sensitive: true, Expire: keyExpiry})
		kit.Notify(cx, locales.Copied(cx))
	}}}
}

func connectionText(cx *core.Scope, state string) string {
	switch state {
	case "":
		return locales.NeverConnected(cx)
	case "connected", "reconnected":
		return locales.Connected(cx)
	case "reconnecting":
		return locales.Reconnecting(cx)
	case "client_disconnect", "disconnected", "ttl_exceeded":
		return locales.Disconnected(cx)
	}
	// Cloudflare's own word says more than a general one.
	return strings.ReplaceAll(state, "_", " ")
}

func (d *inputPage) recordings(cx *core.Scope) core.Node {
	list := func() []Video { p, _ := d.videos.Get(); return p.Videos }
	return core.Group{
		kit.Trouble(cx, d.videos.Err, d.videos.Refetch),
		core.Show{When: func() bool { return len(list()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.FormSection{Title: locales.Recordings(cx), TestID: "recordings", Children: []core.Node{
				core.Each(list, func(v Video) string { return v.ID }, func(cx *core.Scope, video func() Video, _ func() int) core.Node {
					id := core.Untracked(cx, video).ID
					return kit.Row(ui.FormRow{TitleFunc: func() string { return name(video()) }, DetailFunc: func() string { return kit.Ago(cx, video().Created) }, Value: func() string { return clock(video().Length) }, TestID: "recording-" + id,
						OnPress: func() { v := core.Untracked(cx, video); d.push(route{video: &v}) }})
				}),
				kit.Trouble(cx, d.older.Err, d.loadOlder),
				core.Show{When: func() bool { p, _ := d.videos.Get(); return p.More && d.older.Err() == nil }, Then: func(cx *core.Scope) core.Node {
					return ui.FormRow{Title: locales.ShowOlder(cx), Variant: ui.FormRowAccent, OnPress: d.loadOlder, TestID: "older"}
				}},
			}}
		}},
	}
}

// loadOlder adds the broadcasts before the last ones.
func (d *inputPage) loadOlder() {
	now := core.Untracked(d.cx, func() Page { l, _ := d.videos.Get(); return l })
	if !now.More || core.Untracked(d.cx, d.videos.Loading) {
		return
	}
	list := d.lists
	var next Page
	d.older.RunQuiet(func(ctx context.Context) (err error) {
		next, err = d.client.List(ctx, d.AccountID, Query{Input: d.id}, now.Videos)
		return err
	}, func() {
		// A refresh has begun a new list meanwhile.
		if d.lists == list {
			d.videos.Mutate(Page{Videos: slices.Concat(now.Videos, next.Videos), More: next.More})
		}
	})
}

func (d *inputPage) rotate() {
	i := core.Untracked(d.cx, d.now)
	var next Input
	d.confirm.Ask(locales.RotateTitle(d.cx, inputName(i)), locales.RotateText(d.cx), locales.Rotate(d.cx),
		func(ctx context.Context) (err error) {
			next, err = d.client.RotateKeys(ctx, d.AccountID, i.ID)
			return err
		}, func() {
			kit.Notify(d.page.cx, locales.Rotated(d.page.cx))
			if next.ID == "" || next.recording == nil {
				d.input.Refetch()
				return
			}
			kit.Settle(d.cx, d.input, next)
		})
}

func (d *inputPage) delete() {
	i := core.Untracked(d.cx, d.now)
	i.ID = d.id
	d.confirm.Ask(locales.DeleteTitle(d.cx, inputName(i)), locales.DeleteInputText(d.cx), kit.DeleteLabel(d.cx),
		func(ctx context.Context) error { return d.client.DeleteInput(ctx, d.AccountID, d.id) }, func() {
			kit.Notify(d.page.cx, locales.InputDeleted(d.page.cx))
			d.inputs.Refetch()
			d.drop(d.key)
		})
}
