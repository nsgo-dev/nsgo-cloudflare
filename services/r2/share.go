package r2

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2/locales"
)

// linkLives are how long the form lets a link work.
var linkLives = []time.Duration{15 * time.Minute, time.Hour, 24 * time.Hour, MaxLinkLife}

// isHex reports whether s is n digits of a hexadecimal number as Cloudflare writes them.
func isHex(s string, n int) bool {
	return len(s) == n && strings.Trim(s, "0123456789abcdef") == ""
}

// inset is a text to read and to copy on a ground of its own.
func inset(text func() string, label, testID string, copy core.Node) core.Node {
	return core.HStack(core.Style{Gap: 8, Padding: core.Edges{Left: 10, Right: 4, Top: 4, Bottom: 4}, Background: ui.ColorInset, CornerRadius: ui.RadiusControl},
		core.Text{ContentFunc: text, Label: label, Selectable: core.SelectableOn, TestID: testID, Style: ui.TypeCode.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}, copy)
}

// linkDialogs make a link that works for a while without credentials: to download the object at the key that ask opens them for or, with upload, to put one into the folder under a name that is typed.
func (p *folder) linkDialogs(cx *core.Scope, upload bool) (dialogs core.Node, ask func(key string)) {
	// signed is a link that was made, and what it is for.
	type signed struct {
		url, name string
		until     time.Time
	}
	open, shown, made := core.NewSignal(cx, false), core.NewSignal(cx, false), core.NewSignal(cx, signed{})
	key, life := core.NewSignal(cx, ""), core.NewSignal(cx, time.Hour)
	id, secret := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	keyNow := func() string {
		if upload {
			return p.prefix + strings.TrimSpace(key.Get())
		}
		return key.Get()
	}
	pair := func() S3Key { return S3Key{ID: strings.TrimSpace(id.Get()), Secret: strings.TrimSpace(secret.Get())} }
	badID, badSecret := func() bool { return !isHex(pair().ID, 32) }, func() bool { return !isHex(pair().Secret, 64) }
	badName := func() bool {
		_, err := linkPath(keyNow())
		// Without a name the link would put an object at the folder's own key.
		return err != nil || upload && strings.TrimSpace(key.Get()) == ""
	}
	field := func(label, rule string, value *core.Signal[string], bad func() bool, in ui.Input) kit.Field {
		in.Invalid = func() bool { return value.Get() != "" && bad() }
		f := kit.TextField(label, value, in)
		f.Rule = rule
		return f
	}
	lives := make([]ui.Option[time.Duration], len(linkLives))
	for i, l := range linkLives {
		lives[i] = ui.Option[time.Duration]{Value: l, Label: kit.Length(cx, l)}
	}
	method, title, testID := http.MethodGet, locales.LinkTitle(cx), "link"
	var fields []core.Node
	if upload {
		method, title, testID = http.MethodPut, locales.UploadLinkTitle(cx), "upload-link"
		fields = append(fields, field(locales.Name(cx), locales.NoLink(cx), key, badName, ui.Input{Placeholder: "photo.jpg", AutoFocus: true, TestID: "upload-link-name"}))
	}
	fields = append(fields,
		kit.Field{Label: locales.LinkLife(cx), Control: ui.Select[time.Duration]{Options: lives, Value: life.Get, OnChange: life.Set, Label: locales.LinkLife(cx), Style: core.Style{Width: core.Pct(100)}, TestID: testID + "-life"}},
		field(locales.AccessKeyId(cx), locales.AccessKeyIdRule(cx), id, badID, ui.Input{AutoFocus: !upload, TestID: testID + "-id"}),
		field(locales.SecretAccessKey(cx), locales.SecretAccessKeyRule(cx), secret, badSecret, ui.Input{Masked: true, AutoComplete: core.AutoCompleteOff, TestID: testID + "-secret"}),
	)
	var next signed
	var with S3Key
	form := kit.Form{Open: open, Title: title, Action: locales.CreateLink(cx), TestID: testID + "-form", Fields: fields, Reads: !upload,
		Valid: func() bool { return !badID() && !badSecret() && !badName() },
		Submit: func() func(ctx context.Context) error {
			with = core.Untracked(cx, pair)
			k, l := with, Link{Bucket: p.bucket.Ref, Key: core.Untracked(cx, keyNow), Method: method, Life: life.GetUntracked()}
			return func(context.Context) (err error) {
				next = signed{name: displayName(l.Key), until: time.Now().Add(l.Life)}
				next.url, err = SignLink(k, p.AccountID, l)
				return err
			}
		},
		Done: func() {
			p.s3 = with
			made.Set(next)
			shown.Set(true)
		}}
	core.Watch(cx, open.Get, func(o bool) {
		if !o {
			secret.Set("")
		}
	})
	url := func() string { return made.Get().url }
	link := kit.Info{Open: shown, Title: locales.LinkMade(cx), TestID: testID + "-made", Children: []core.Node{
		core.Text{TestID: testID + "-until", Style: ui.TypeBody, ContentFunc: func() string {
			m := made.Get()
			if upload {
				return locales.UploadLinkUntil(cx, m.name, kit.Time(cx, m.until))
			}
			return locales.LinkUntil(cx, m.name, kit.Time(cx, m.until))
		}},
		inset(url, locales.Link(cx), testID+"-url", kit.Shared(cx, locales.Link(cx), url)),
	}}
	return core.Group{form, link}, func(k string) {
		key.Set(k)
		id.Set(p.s3.ID)
		secret.Set(p.s3.Secret)
		open.Set(true)
	}
}

// publicRow is the address anyone can read the object at, or why there is none.
func (p *folder) publicRow(cx *core.Scope, o Object, row func(value ...core.Node) core.Node) core.Node {
	host := core.NewResource(cx, func() (struct{}, bool) { return struct{}{}, p.open.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (string, error) {
		return p.client.PublicHost(ctx, p.AccountID, p.bucket.Ref)
	})
	say := func(text string, color core.Color) core.Node {
		return core.Text{Content: text, TestID: "public-none", Style: ui.TypeBody.Merge(core.Style{Color: color, Margin: core.Symmetric(besideButton, 0), FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if err := host.Err(); err != nil {
			return row(say(kit.Explain(cx, err), core.ColorDanger), ui.Button{Text: locales.TryAgain(cx), Variant: ui.ButtonSecondary, Size: ui.SizeSmall, OnPress: host.Refetch, TestID: "public-retry"})
		}
		at, ok := host.Get()
		switch {
		case !ok:
			return row(ui.Skeleton{Lines: 1, Style: core.Style{FlexGrow: 1, AlignSelf: core.AlignCenter}})
		case at == "":
			return row(say(locales.NotPublic(cx), core.ColorTextMuted))
		}
		link, err := PublicURL(at, o.Key)
		if err != nil {
			return row(say(locales.NoLink(cx), core.ColorTextMuted))
		}
		return row(core.Text{Content: link, Selectable: core.SelectableOn, TestID: "public-url", Style: ui.TypeCode.Merge(core.Style{Margin: core.Symmetric(besideButton, 0), FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
			kit.Shared(cx, locales.PublicLink(cx), func() string { return link }))
	})
}
