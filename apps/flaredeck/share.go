package main

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
)

// followShares keeps the files that other apps share until the user says where to.
func (s *state) followShares() {
	mobile.OnShared(s.app, func(items []mobile.SharedItem) {
		files := slices.Clone(s.shared.GetUntracked())
		before := len(files)
		for _, i := range items {
			at, err := os.Stat(i.Path)
			if err != nil || at.IsDir() {
				continue
			}
			files = append(files, core.File{Name: cmp.Or(i.Name, filepath.Base(i.Path)), MIME: i.MIME, Size: at.Size(), Modified: at.ModTime(), Path: i.Path, Temporary: true})
		}
		if len(files) == before {
			s.notice.Set(locales.SharedNoFile(s.app))
			return
		}
		s.shared.Set(files)
	})
}

// sharing asks where shared files go, once somebody is signed in. A lock that comes meanwhile covers it.
func (w *window) sharing(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	cx.Effect(func() {
		if len(w.shared.Get()) == 0 || w.session.Get() == nil {
			open.Set(false)
		} else if !w.lock.locked.Get() {
			open.Set(true)
		}
	})
	return core.Show{When: open.Get, Then: w.shareForm}
}

func bucketKey(b r2.Bucket) string { return b.Jurisdiction + "/" + b.Name }

func (w *window) shareForm(cx *core.Scope) core.Node {
	ses := w.session.GetUntracked()
	open, folder := core.NewSignal(cx, true), core.NewSignal(cx, "")
	account := core.NewLinkedSignal(cx, func() string { a, _ := w.state.account(); return a.ID })
	buckets := core.NewResource(cx, func() (string, bool) { return account.Get(), true }, func(ctx context.Context, id string, _ core.ResourceInfo) ([]r2.Bucket, error) {
		if id != "" {
			return r2.NewClient(ses).Buckets(ctx, id)
		}
		// Cloudflare has not told which accounts there are, or could not, as without a network.
		accounts, err := ses.Accounts(ctx)
		w.app.Post(func() {
			if err == nil && w.session.GetUntracked() == ses {
				w.reach.Set(accounts)
			}
		})
		return nil, err
	})
	list := func() []r2.Bucket {
		if all, ok := buckets.Get(); ok && !buckets.Loading() && buckets.Err() == nil {
			return all
		}
		return nil
	}
	chosen := core.NewLinkedSignal(cx, func() string {
		if all := list(); len(all) == 1 {
			return bucketKey(all[0])
		}
		return ""
	})
	picked := func(b r2.Bucket) bool { return bucketKey(b) == chosen.Get() }
	// asked is what the form was sent with, and drop the same once it closed for that.
	var asked, drop *r2.Drop
	// again shows the form for the files that are still here: the user stayed on a page that would lose something, or they came meanwhile.
	again := func() {
		if len(w.shared.GetUntracked()) > 0 && !core.Untracked(cx, w.confirm.Asking) {
			open.Set(true)
		}
	}
	core.Watch(cx, open.Get, func(open bool) {
		if open {
			return
		}
		files := w.shared.GetUntracked()
		// By then Done has run, if the form did not close for want of an answer.
		w.app.Post(func() {
			if d := drop; d != nil {
				drop = nil
				w.give(d)
			} else {
				w.taken(files)
				for _, f := range files {
					_ = os.Remove(f.Path)
				}
			}
			again()
		})
	})
	core.Watch(cx, w.confirm.Asking, func(asking bool) {
		if !asking && !open.GetUntracked() {
			again()
		}
	})
	wide := core.Style{Width: core.Pct(100)}
	return kit.Form{Open: open, Title: locales.ShareTitle(cx), Action: locales.ShareAction(cx), TestID: "share",
		Valid: func() bool { return slices.ContainsFunc(list(), picked) },
		Submit: func() func(context.Context) error {
			b := core.Untracked(cx, func() r2.Bucket { all := list(); return all[slices.IndexFunc(all, picked)] })
			asked = &r2.Drop{AccountID: account.GetUntracked(), Bucket: b, Prefix: prefixOf(folder.GetUntracked()), Files: w.shared.GetUntracked()}
			return func(context.Context) error { return nil }
		},
		Done: func() { drop = asked },
		Fields: []core.Node{
			core.Text{ContentFunc: func() string {
				var names []string
				for _, f := range w.shared.Get() {
					names = append(names, f.Name)
				}
				return strings.Join(names, ", ")
			}, MaxLines: 3, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "share-files"},
			core.Show{When: func() bool { return len(w.reach.Get()) > 1 }, Then: func(cx *core.Scope) core.Node {
				return kit.Field{Label: locales.Account(cx), Control: ui.Select[string]{Label: locales.Account(cx), Value: account.Get, OnChange: account.Set, Style: wide, TestID: "share-account", OptionsFunc: func() []ui.Option[string] {
					var options []ui.Option[string]
					for _, a := range w.reach.Get() {
						options = append(options, ui.Option[string]{Value: a.ID, Label: a.Name})
					}
					return options
				}}}
			}},
			kit.Field{Label: locales.Bucket(cx), Control: ui.Select[string]{Label: locales.Bucket(cx), Value: chosen.Get, OnChange: chosen.Set, Style: wide, TestID: "share-bucket", Disabled: func() bool { return len(list()) == 0 },
				PlaceholderFunc: func() string {
					switch _, ok := buckets.Get(); {
					case buckets.Err() != nil:
						return ""
					case !ok || buckets.Loading():
						return locales.LoadingBuckets(cx)
					case len(list()) == 0:
						return locales.NoBuckets(cx)
					}
					return locales.Choose(cx)
				}, OptionsFunc: func() []ui.Option[string] {
					var options []ui.Option[string]
					for _, b := range list() {
						options = append(options, ui.Option[string]{Value: bucketKey(b), Label: strings.TrimPrefix(bucketKey(b), "/")})
					}
					return options
				}}},
			core.Show{When: func() bool { return buckets.Err() != nil }, Then: func(cx *core.Scope) core.Node {
				return core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter},
					core.Text{ContentFunc: func() string {
						if err := buckets.Err(); err != nil {
							return kit.Explain(cx, err)
						}
						return ""
					}, Role: core.RoleAlert, TestID: "share-failed", Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger, FlexGrow: 1, FlexShrink: core.Shrink(1)})},
					ui.Button{Text: locales.Retry(cx), Variant: ui.ButtonSecondary, OnPress: buckets.Refetch, TestID: "share-retry"})
			}},
			kit.TextField(locales.Folder(cx), folder, ui.Input{Placeholder: "photos/2026", TestID: "share-folder"}),
		}}
}

// prefixOf is the folder that the user typed as what its objects' keys start with.
func prefixOf(folder string) string {
	folder = strings.Trim(strings.TrimSpace(folder), r2.Delimiter)
	if folder == "" {
		return ""
	}
	return folder + r2.Delimiter
}

// taken leaves out of the shared files those that are somewhere else now, or given up.
func (s *state) taken(files []core.File) {
	s.shared.Set(slices.DeleteFunc(slices.Clone(s.shared.GetUntracked()), func(f core.File) bool {
		return slices.ContainsFunc(files, func(o core.File) bool { return o.Path == f.Path })
	}))
}

// give has the page of R2 take the files of d, which goes on with its uploads where it shows the account already.
func (w *window) give(d *r2.Drop) {
	here := core.Untracked(w.app, func() string { a, _ := w.state.account(); return a.ID })
	if w.place.GetUntracked().Service == "r2" && here == d.AccountID {
		w.settingsOpen.Set(false)
		w.drops.Set(d)
		w.taken(d.Files)
		w.app.Post(func() { w.visit("r2") })
		return
	}
	w.lead(link{account: d.AccountID, place: console.Place{Service: "r2"}, drop: d})
}
