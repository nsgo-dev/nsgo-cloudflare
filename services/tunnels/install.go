package tunnels

import (
	"context"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels/locales"
)

// Command returns what runs a connector of a tunnel with its token on platform: "unix" for macOS and Linux, "windows" or "docker".
func Command(platform, token string) string {
	switch platform {
	case "windows":
		return "cloudflared.exe service install " + token
	case "docker":
		return "docker run cloudflare/cloudflared:latest tunnel --no-autoupdate run --token " + token
	}
	return "sudo cloudflared service install " + token
}

// downloads is where cloudflared comes from.
const downloads = "https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/downloads/"

// tokenExpiry is how long a copied token stays on the clipboard.
const tokenExpiry = 5 * time.Minute

// install is the dialog with the command that runs a tunnel's connector. It holds the token only while it is open.
type install struct {
	p *page
	// id is the tunnel the dialog is open for, empty while it is closed.
	id       *core.Signal[string]
	token    *core.Resource[string]
	platform *core.Signal[string]
}

func newInstall(p *page) *install {
	i := &install{p: p, id: core.NewSignal(p.cx, ""), platform: core.NewSignal(p.cx, "unix")}
	i.token = core.NewResource(p.cx, func() (string, bool) { id := i.id.Get(); return id, id != "" }, func(ctx context.Context, id string, _ core.ResourceInfo) (string, error) {
		return p.client.Token(ctx, p.AccountID, id)
	})
	return i
}

// show opens the dialog and asks for the token of the tunnel id.
func (i *install) show(id string) {
	i.token.Mutate("")
	i.id.Set(id)
}

func (i *install) close() {
	i.id.Set("")
	i.token.Mutate("")
}

func (i *install) copy(text string) {
	i.p.cx.SetClipboard(text, core.ClipboardOptions{Sensitive: true, Expire: tokenExpiry})
	kit.Notify(i.p.cx, locales.Copied(i.p.cx))
}

// Render implements core.Node.
func (i *install) Render(cx *core.Scope) core.Node {
	token := func() string { t, _ := i.token.Get(); return t }
	ready := func() bool { return token() != "" }
	command := func() string { return Command(i.platform.Get(), token()) }
	code := core.Show{When: ready, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{Padding: core.All(12), Overflow: core.Hidden, Background: ui.ColorInset, CornerRadius: ui.RadiusControl, BorderWidth: 1, BorderColor: ui.ColorLine}, Children: []core.Node{
			core.Text{ContentFunc: command, Selectable: core.SelectableOn, Style: ui.TypeCode, TestID: "install-command"},
		}}
	}, Else: func(cx *core.Scope) core.Node {
		return core.Show{When: func() bool { return i.token.Err() != nil && !i.token.Loading() }, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{MinHeight: core.Pt(120)}, Children: []core.Node{kit.Failure(cx, i.token.Err, i.token.Refetch)}}
		}, Else: func(*core.Scope) core.Node { return ui.Skeleton{Lines: 4, TestID: "install-loading"} }}
	}}
	waits := func() bool { return !ready() }
	kit.Covers(cx, func() bool { return i.id.Get() != "" })
	return ui.Dialog{Open: func() bool { return i.id.Get() != "" }, Title: locales.InstallTitle(cx), Description: locales.InstallText(cx), TestID: "install", StyleFunc: kit.DialogWidth(cx, 560),
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				i.close()
			}
		},
		Children: []core.Node{
			ui.Tabs[string]{Options: []ui.Option[string]{{Value: "unix", Label: "macOS, Linux"}, {Value: "windows", Label: "Windows"}, {Value: "docker", Label: locales.Docker(cx)}},
				Value: i.platform.Get, OnChange: i.platform.Set, Label: locales.Platform(cx), TestID: "platform"},
			code,
			core.HStack(core.Style{JustifyContent: core.JustifySpaceBetween},
				ui.Button{Text: locales.CopyToken(cx), Variant: ui.ButtonGhost, Size: ui.SizeSmall, Disabled: waits, OnPress: func() { i.copy(core.Untracked(i.p.cx, token)) }, TestID: "copy-token", Style: core.Style{Margin: core.Edges{Left: -10}}},
				core.Show{When: func() bool { return i.platform.Get() != "docker" }, Then: func(cx *core.Scope) core.Node {
					return ui.Link{Text: locales.Download(cx), Href: downloads, Style: core.Style{AlignSelf: core.AlignCenter}}
				}}),
		},
		Footer: []core.Node{
			ui.Button{Text: locales.Done(cx), Variant: ui.ButtonSecondary, OnPress: i.close, TestID: "install-done"},
			ui.Button{Text: locales.CopyCommand(cx), Icon: lucide.Copy, Disabled: waits, OnPress: func() { i.copy(core.Untracked(i.p.cx, command)) }, TestID: "copy-command"},
		}}
}
