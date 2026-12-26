package kit

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Grant is what a console knows of the permissions of a service in it, for a page that Cloudflare refuses.
type Grant struct {
	// Needs are the permissions the service's pages use, by the names Cloudflare's token form has.
	Needs []string
	// Change opens where the credentials get another permission.
	Change func()
	// Shown, unless nil, hears of each part of a page that shows, and of each that is refused instead.
	Shown func(refused bool)
}

var grantKey = core.NewKey[*Grant]("nsgo-cloudflare grant", nil)

// ProvideGrant gives g to the pages under cx.
func ProvideGrant(cx *core.Scope, g *Grant) { grantKey.Provide(cx, g) }

// Needing is view, whose pages use other permissions than the service that opens it.
func Needing(needs []string, view core.Node) core.Node { return needing{needs, view} }

type needing struct {
	needs []string
	view  core.Node
}

// Render implements core.Node.
func (n needing) Render(cx *core.Scope) core.Node {
	if g := grantKey.Use(cx); g != nil {
		own := *g
		own.Needs = n.needs
		ProvideGrant(cx, &own)
	}
	return n.view
}

// Denied reports whether Cloudflare refused a request for want of a permission, as far as it tells: some of its services answer credentials that are good as they do those they do not know.
func Denied(err error) bool {
	switch session.KindOf(err) {
	case session.KindForbidden:
		return true
	case session.KindSignedOut:
		e, ok := session.AsAPIError(err)
		return ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == session.CodeAuthentication })
	}
	return false
}

// EditToken is a button that opens where the credentials get another permission, and nothing where no console knows that.
func EditToken(cx *core.Scope) core.Node {
	g := grantKey.Use(cx)
	if g == nil {
		return nil
	}
	return ui.Button{Text: locales.EditToken(cx), Icon: externalIcon, Variant: ui.ButtonGhost, OnPress: g.Change, TestID: "edit-token"}
}

// needs is what a page that was refused uses, with a way to the credentials, and nothing after any other failure.
func needs(cx *core.Scope, err func() error) core.Node {
	g := grantKey.Use(cx)
	if g == nil {
		return nil
	}
	return core.Show{When: func() bool { return Denied(err()) }, Then: func(cx *core.Scope) core.Node {
		var list core.Node
		if len(g.Needs) > 0 {
			list = core.Text{Content: locales.Needs(cx, strings.Join(g.Needs, locales.Comma(cx))), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, TextAlign: core.TextAlignCenter, MaxWidth: core.Pt(420)}), TestID: "needs"}
		}
		return core.Group{list, EditToken(cx)}
	}}
}
