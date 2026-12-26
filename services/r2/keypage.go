package r2

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	// maxKeyName is the longest name Cloudflare takes for a token.
	maxKeyName = 120
	// secretExpiry is how long a copied secret stays on the clipboard.
	secretExpiry = 5 * time.Minute
	// codeUnauthorized is Cloudflare's code for a request that credentials it knows may not make.
	codeUnauthorized = 9109
)

// keyDays are how many days the form lets a key work, 0 for until it is revoked.
var keyDays = []int{0, 7, 30, 90, 365}

// issued is a key just made, which only the dialog that shows it holds.
type issued struct {
	name string
	key  S3Key
	// jurisdictions are those of the buckets it is for, each with an endpoint of its own.
	jurisdictions []string
}

// keyError returns what puts before a refusal for want of permission the one it takes: Cloudflare's own words do not name it. It runs off the engine's goroutine, so the words are read before.
func keyError(cx *core.Scope) func(err error) error {
	words := locales.KeyPermission(cx)
	return func(err error) error {
		if err == nil {
			return nil
		}
		kind := session.KindOf(err)
		e, ok := session.AsAPIError(err)
		if errors.Is(err, ErrNoGrant) {
			return errors.New(words)
		}
		if kind == session.KindForbidden || kind == session.KindSignedOut && ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool {
			return p.Code == session.CodeAuthentication || p.Code == codeUnauthorized
		}) {
			return fmt.Errorf("%s %s", words, session.Message(err))
		}
		return err
	}
}

// keysPage lists the account's keys for the S3 API. A new one is for near first, when that names a bucket.
func (v *view) keysPage(cx *core.Scope, near Ref) base.NavPage {
	explained := keyError(cx)
	keys := resource(cx, func(ctx context.Context) ([]Key, error) {
		list, err := v.client.Keys(ctx, v.AccountID)
		return list, explained(err)
	})
	making, open, about, confirm := core.NewSignal(cx, false), core.NewSignal(cx, false), core.NewSignalFunc(cx, Key{}, nil), kit.NewConfirm(cx)
	width := core.NewSignal(cx, core.Points(0))
	// The table stacks its rows below this width too, where no title says what a time is of.
	narrow := core.NewMemo(cx, func() bool {
		w := width.Get()
		if w == 0 {
			w = cx.Env().Window().Width
		}
		return w < kit.CompactWidth
	})
	expires := func(k Key) string {
		text, stopped := validity(cx, k)
		switch {
		case stopped || !narrow.Get():
			return text
		case k.Expires.IsZero():
			return locales.NeverExpires(cx)
		}
		return locales.ExpiresIn(cx, text)
	}
	list := core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{kit.Async[[]Key]{Resource: keys, IsEmpty: func(l []Key) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.KeyRound, Title: locales.NoKeys(cx), TestID: "no-keys"},
		Then: func(cx *core.Scope, get func() []Key) core.Node {
			return kit.Table[Key]{TestID: "key", Label: locales.AccessKeys(cx), Rows: get, Key: func(k Key) string { return k.ID }, OnOpen: func(k Key) {
				about.Set(k)
				open.Set(true)
			}, Columns: []kit.Column[Key]{
				{Title: locales.Name(cx), Flex: 3, Text: func(k Key) string { return k.Name }},
				{Title: locales.Permission(cx), Width: 150, Text: func(k Key) string { return grantsText(k, func(g KeyGrant) string { return grantName(cx, g) }) }},
				{Title: locales.Buckets(cx), Flex: 3, Text: func(k Key) string { return grantsText(k, func(g KeyGrant) string { return bucketsText(cx, g) }) }},
				{Title: locales.LastUsed(cx), Width: 110, Wide: true, Text: func(k Key) string { return usedText(cx, k) }},
				{Title: locales.Expires(cx), Width: 104, Trailing: true, Text: expires, Cell: func(cx *core.Scope, row func() Key) core.Node {
					return validityCell(cx, row, func() string { return expires(row()) })
				}},
			}}
		}}}}
	revoke := func(k Key) {
		explained := keyError(v.cx)
		confirm.Ask(locales.RevokeTitle(v.cx, k.Name), locales.RevokeText(v.cx), locales.Revoke(v.cx), func(ctx context.Context) error {
			return explained(v.client.DeleteKey(ctx, v.AccountID, k.ID))
		}, func() {
			kit.Notify(v.cx, locales.Revoked(v.cx, k.Name))
			keys.Refetch()
		})
	}
	return kit.Page{Title: locales.AccessKeys(cx), Back: v.back, TestID: "keys",
		Body: core.Group{list, v.keyForm(cx, making, near, keys.Refetch), v.keyInfo(cx, open, about, revoke), confirm},
		Actions: []core.Node{kit.Refresh(cx, keys.Loading, keys.Refetch),
			ui.Button{Text: locales.CreateKey(cx), Icon: lucide.Plus, OnPress: func() { making.Set(true) }, TestID: "add-key"}}}.Screen(cx)
}

// grantName is a grant's permission by the name Cloudflare's dashboard gives it.
func grantName(cx *core.Scope, g KeyGrant) string {
	switch {
	case g.Admin && g.Write:
		return locales.AdminWrite(cx)
	case g.Admin:
		return locales.AdminRead(cx)
	case g.Write:
		return locales.ObjectWrite(cx)
	}
	return locales.ObjectRead(cx)
}

func bucketsText(cx *core.Scope, g KeyGrant) string {
	if g.All {
		return locales.AllBuckets(cx)
	}
	names := make([]string, len(g.Buckets))
	for i, b := range g.Buckets {
		names[i] = refText(cx, b)
	}
	return strings.Join(names, ", ")
}

// refText names a bucket, with the jurisdiction another of its name may lack.
func refText(cx *core.Scope, b Ref) string {
	if b.Jurisdiction == "" {
		return b.Name
	}
	return b.Name + " (" + jurisdictionName(cx, b.Jurisdiction) + ")"
}

// grantsText is what the grants of a key say, each thing once.
func grantsText(k Key, say func(KeyGrant) string) string {
	var said []string
	for _, g := range k.Grants {
		if s := say(g); !slices.Contains(said, s) {
			said = append(said, s)
		}
	}
	return strings.Join(said, ", ")
}

func usedText(cx *core.Scope, k Key) string {
	if k.LastUsed.IsZero() {
		return locales.NeverUsed(cx)
	}
	return kit.Ago(cx, k.LastUsed)
}

// validity is when a key stops working, or that it did.
func validity(cx *core.Scope, k Key) (text string, stopped bool) {
	switch {
	case k.Status == tokens.Disabled:
		return locales.Disabled(cx), true
	case k.Status == tokens.Expired:
		return locales.Expired(cx), true
	case k.Expires.IsZero():
		return locales.Never(cx), false
	}
	return kit.FromNow(cx, k.Expires), false
}

func validityCell(cx *core.Scope, row func() Key, text func() string) core.Node {
	return core.Show{When: func() bool { _, stopped := validity(cx, row()); return stopped }, Then: func(*core.Scope) core.Node {
		return ui.Badge{TextFunc: text}
	}, Else: func(*core.Scope) core.Node {
		return core.Text{ContentFunc: text, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})}
	}}
}

// keyInfo shows what is known of a key, which its secret is not.
func (v *view) keyInfo(cx *core.Scope, open *core.Signal[bool], about *core.Signal[Key], revoke func(Key)) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		k := about.Get()
		rows := []core.Node{longRow(cx, locales.AccessKeyId(cx), k.ID, "key-id")}
		for _, g := range k.Grants {
			rows = append(rows, ui.FormRow{Title: grantName(cx, g), Detail: bucketsText(cx, g), TestID: "key-grant"})
		}
		for _, j := range v.jurisdictions(k.Grants...) {
			rows = append(rows, longRow(cx, endpointName(cx, j), Endpoint(v.AccountID, j), "key-endpoint"))
		}
		row := func(title, value string) {
			if value != "" {
				rows = append(rows, ui.FormRow{Title: title, Value: func() string { return value }})
			}
		}
		row(locales.LastUsed(cx), usedText(cx, k))
		row(locales.Created(cx), kit.Time(cx, k.Created))
		if text, stopped := validity(cx, k); stopped {
			row(locales.Status(cx), text)
		}
		row(locales.Expires(cx), kit.Time(cx, k.Expires))
		return kit.Info{Open: open, Title: k.Name, TestID: "key-info", Children: []core.Node{ui.FormSection{Children: rows}},
			Danger: ui.Button{Text: locales.RevokeKey(cx), Variant: ui.ButtonDanger, TestID: "revoke-key", OnPress: func() {
				open.Set(false)
				revoke(k)
			}}}
	})
}

// endpointName names the endpoint of a jurisdiction.
func endpointName(cx *core.Scope, jurisdiction string) string {
	if jurisdiction == "" {
		return locales.Endpoint(cx)
	}
	return locales.EndpointOf(cx, jurisdictionName(cx, jurisdiction))
}

// longRow is something long to read and copy, under its title.
func longRow(cx *core.Scope, title, value, testID string) core.Node {
	return ui.FormRow{Title: title, Detail: value, DetailStyle: core.Style{FontFamily: ui.Mono}, TestID: testID, Control: kit.CopyButton(cx, title, func() string { return value })}
}

// jurisdictions are those grants reach, each with an endpoint of its own: for a grant on all buckets, those the account has buckets in.
func (v *view) jurisdictions(grants ...KeyGrant) []string {
	var out []string
	add := func(j string) {
		if !slices.Contains(out, j) {
			out = append(out, j)
		}
	}
	for _, g := range grants {
		for _, b := range g.Buckets {
			add(b.Jurisdiction)
		}
		if g.All {
			add("")
			all, _ := v.buckets.Get()
			for _, b := range all {
				add(b.Jurisdiction)
			}
		}
	}
	slices.Sort(out)
	return out
}

// keyForm makes a key for near, or for what else is chosen.
func (v *view) keyForm(cx *core.Scope, open *core.Signal[bool], near Ref, reload func()) core.Node {
	name, write, all, days := core.NewSignal(cx, ""), core.NewSignal(cx, false), core.NewSignal(cx, false), core.NewSignal(cx, 0)
	chosen := core.NewSignalFunc[[]Ref](cx, nil, nil)
	core.Watch(cx, open.Get, func(o bool) {
		if !o {
			return
		}
		name.Set("")
		write.Set(false)
		all.Set(false)
		days.Set(0)
		chosen.Set(nil)
		if near.Name != "" {
			chosen.Set([]Ref{near})
		}
	})
	buckets := func() []ui.Option[Ref] {
		list, _ := v.buckets.Get()
		options := make([]ui.Option[Ref], len(list))
		for i, b := range list {
			options[i] = ui.Option[Ref]{Value: b.Ref, Label: refText(cx, b.Ref)}
		}
		return options
	}
	lives := make([]ui.Option[int], len(keyDays))
	for i, d := range keyDays {
		lives[i] = ui.Option[int]{Value: d, Label: locales.UntilRevoked(cx), TestID: "key-life-" + strconv.Itoa(d)}
		if d > 0 {
			lives[i].Label = kit.Length(cx, time.Duration(d)*24*time.Hour)
		}
	}
	full := core.Style{Width: core.Pct(100)}
	pick := func(label, testID string, value *core.Signal[bool], off, on string) core.Node {
		return kit.Field{Label: label, Control: ui.Select[bool]{Options: []ui.Option[bool]{{Value: false, Label: off}, {Value: true, Label: on, TestID: testID + "-on"}}, Value: value.Get, OnChange: value.Set, Label: label, Style: full, TestID: testID}}
	}
	next := func() NewKey {
		k := NewKey{Name: strings.TrimSpace(name.Get()), KeyGrant: KeyGrant{Write: write.Get(), All: all.Get()}}
		if !k.All {
			k.Buckets = chosen.Get()
		}
		if d := days.Get(); d > 0 {
			k.Expires = time.Now().AddDate(0, 0, d)
		}
		return k
	}
	var made issued
	return kit.Form{Open: open, Title: locales.CreateKey(cx), Action: locales.Make(cx), TestID: "key-form",
		Valid: func() bool {
			k := next()
			return k.Name != "" && utf8.RuneCountInString(k.Name) <= maxKeyName && (k.All || len(k.Buckets) > 0)
		},
		Submit: func() func(ctx context.Context) error {
			k, explained := core.Untracked(cx, next), keyError(cx)
			made = issued{name: k.Name, jurisdictions: core.Untracked(cx, func() []string { return v.jurisdictions(k.KeyGrant) })}
			return func(ctx context.Context) (err error) {
				_, made.key, err = v.client.CreateKey(ctx, v.AccountID, k)
				if err != nil {
					// The key may be there all the same, when only the answer was lost.
					cx.Post(reload)
				}
				return explained(err)
			}
		},
		Done: func() {
			v.made.Set(made)
			v.revealing.Set(true)
			made = issued{}
			reload()
		},
		Fields: []core.Node{
			kit.TextField(locales.Name(cx), name, ui.Input{Placeholder: "backups", AutoFocus: true, TestID: "key-name"}),
			pick(locales.Permission(cx), "key-write", write, locales.ObjectRead(cx), locales.ObjectWrite(cx)),
			pick(locales.Buckets(cx), "key-all", all, locales.ChosenBuckets(cx), locales.AllBuckets(cx)),
			core.Show{When: func() bool { return !all.Get() }, Then: func(cx *core.Scope) core.Node {
				return core.VStack(core.Style{Gap: 6},
					ui.Combobox[Ref]{Multiple: true, Value: chosen.Get, OnChange: chosen.Set, OptionsFunc: buckets, Loading: v.buckets.Loading, Placeholder: locales.ChooseBuckets(cx), Empty: locales.NoBucketMatch(cx), Label: locales.ChooseBuckets(cx), Style: full, TestID: "key-buckets"},
					// The field itself does not say what it has.
					core.Show{When: func() bool { return len(chosen.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
						return core.Text{TestID: "key-chosen", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string { return bucketsText(cx, KeyGrant{Buckets: chosen.Get()}) }}
					}},
					core.Show{When: func() bool { return v.buckets.Err() != nil }, Then: func(cx *core.Scope) core.Node { return kit.Trouble(cx, v.buckets.Err, v.buckets.Refetch) }})
			}},
			kit.Field{Label: locales.LinkLife(cx), Control: ui.Select[int]{Options: lives, Value: days.Get, OnChange: days.Set, Label: locales.LinkLife(cx), Style: full, TestID: "key-life"}},
		}}
}

// issuedDialog shows a new key until the user is done with it, and forgets it then. Only its button closes it, for a stray Escape would lose the secret for good.
func (v *view) issuedDialog(cx *core.Scope) core.Node {
	line := func(label, testID string, text func() string, copy core.Node) core.Node {
		return kit.Field{Label: label, Control: inset(text, label, testID, copy)}
	}
	id, secret := func() string { return v.made.Get().key.ID }, func() string { return v.made.Get().key.Secret }
	kit.Covers(cx, v.revealing.Get)
	return ui.Dialog{Open: v.revealing.Get, OnOpenChange: func(bool, base.Reason) {}, NoCloseOnEscape: true, NoCloseOnBackdropPress: true, NoGrabber: true, TestID: "key-made", StyleFunc: kit.DialogWidth(cx, 520),
		TitleFunc: func() string { return v.made.Get().name }, Description: locales.SecretOnce(cx),
		Children: []core.Node{
			line(locales.AccessKeyId(cx), "made-id", id, kit.CopyButton(cx, locales.AccessKeyId(cx), id)),
			line(locales.SecretAccessKey(cx), "made-secret", secret, ui.IconButton{Icon: lucide.Copy, Label: locales.CopySecret(cx), TestID: "copy-secret", OnPress: func() {
				cx.SetClipboard(v.made.GetUntracked().key.Secret, core.ClipboardOptions{Sensitive: true, Expire: secretExpiry})
				kit.Notify(cx, locales.Copied(cx))
			}}),
			core.Dynamic(func(cx *core.Scope) core.Node {
				var lines core.Group
				for _, j := range v.made.Get().jurisdictions {
					address, name := func() string { return Endpoint(v.AccountID, j) }, endpointName(cx, j)
					lines = append(lines, line(name, "made-endpoint", address, kit.CopyButton(cx, name, address)))
				}
				return lines
			}),
		},
		Footer: []core.Node{ui.Button{Text: locales.Done(cx), TestID: "key-made-done", OnPress: func() {
			v.revealing.Set(false)
			v.made.Set(issued{})
		}}}}
}
