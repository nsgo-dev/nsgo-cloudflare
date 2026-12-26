package zones

import (
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
)

// keyExpiry is how long a copied private key stays on the clipboard.
const keyExpiry = 5 * time.Minute

// madeKey is a new certificate and the key to it, which nothing else holds. file names both without what a file's name ends in.
type madeKey struct{ file, certificate, key string }

// madeKeys are the certificates just made on this device, each shown with its key until the user is done with it: closing the form and sending it again makes two.
type madeKeys struct {
	cx  *core.Scope
	id  string
	all *core.Signal[[]madeKey]
}

// newMadeKeys returns those whose dialog has a TestID that begins with id.
func newMadeKeys(cx *core.Scope, id string) *madeKeys {
	m := &madeKeys{cx: cx, id: id, all: core.NewSignalFunc[[]madeKey](cx, nil, nil)}
	// The key on screen is the only copy there is.
	kit.Hold(cx, func() bool { return len(m.all.Get()) > 0 })
	return m
}

func (m *madeKeys) add(k madeKey) { m.all.Set(append(slices.Clone(m.all.GetUntracked()), k)) }

// dialog shows a new certificate and its key, with text on what to do with them. Only its button closes it, for a stray Escape would lose the key for good.
func (m *madeKeys) dialog(cx *core.Scope, title, text string) core.Node {
	open := func() bool { return len(m.all.Get()) > 0 }
	kit.Covers(cx, open)
	return ui.Dialog{Open: open, OnOpenChange: func(bool, base.Reason) {}, NoCloseOnEscape: true, NoCloseOnBackdropPress: true, NoGrabber: true, TestID: m.id + "-made", StyleFunc: kit.DialogWidth(cx, pemWidth),
		Title: title, Description: text,
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			all := m.all.Get()
			if len(all) == 0 {
				return core.Group{}
			}
			made := all[0]
			certificate, key := func() string { return made.certificate }, func() string { return made.key }
			return core.VStack(core.Style{Gap: 14},
				pemText(cx, m.cx, locales.Certificate(cx), "made-certificate", made.file+".pem", certificate, kit.CopyButton(cx, locales.Certificate(cx), certificate)),
				pemText(cx, m.cx, locales.PrivateKey(cx), "made-key", made.file+".key", key, ui.IconButton{Icon: lucide.Copy, Label: locales.CopyKey(cx), TestID: "copy-key", OnPress: func() {
					m.cx.SetClipboard(made.key, core.ClipboardOptions{Sensitive: true, Expire: keyExpiry})
					kit.Notify(m.cx, locales.KeyCopied(m.cx))
				}}))
		})},
		Footer: []core.Node{ui.Button{Text: locales.KeySaved(cx), TestID: m.id + "-done", OnPress: func() {
			if all := m.all.GetUntracked(); len(all) > 0 {
				m.all.Set(slices.Clone(all[1:]))
			}
		}}}}
}

// pemText is what goes in a file, with its buttons to copy it and to save it as file. page outlives the dialog that shows it.
func pemText(cx, page *core.Scope, title, testID, file string, text func() string, copy core.Node) core.Node {
	save := func() {
		page.SaveFile(core.SaveOptions{Name: file, MIME: "application/x-pem-file", Data: []byte(core.Untracked(cx, text))}, func(_ bool, _ string, err error) { kit.Fail(page, err) })
	}
	return core.VStack(core.Style{Gap: 4},
		core.HStack(core.Style{Gap: 4, Padding: core.Edges{Left: 12}},
			core.Text{Content: title, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})}, core.Spacer(), copy,
			ui.IconButton{Icon: lucide.Download, Label: locales.SaveNamed(cx, title), OnPress: save, TestID: "save-" + testID}),
		core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusCard, Padding: core.Symmetric(10, 8)}, Children: []core.Node{
			editor.Editor{Value: text, ReadOnly: true, SoftWrap: true, NoLineNumbers: true, NoFolding: true, NoActiveLine: true, NoIndentGuides: true, MinRows: 6, MaxRows: 6, ScrollBeyondLastLine: -1, Label: title, TestID: testID},
		}})
}
