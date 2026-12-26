package workers

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// history is the script's deployments and versions, going back to an older version and uploading another.
func (s *scriptPage) history(cx *core.Scope) core.Node {
	h := &history{scriptPage: s, form: newDeployForm(s, cx), versions: core.NewSignal(cx, false), open: core.NewSignal(cx, false), version: core.NewSignal(cx, ""),
		uploading: core.NewSignal(cx, false), module: core.NewSignal(cx, ""), note: core.NewSignal(cx, ""), deploymentOpen: core.NewSignal(cx, false), deployment: core.NewSignalFunc(cx, Deployment{}, nil)}
	h.details = core.NewResource(cx, func() (string, bool) { return h.version.Get(), h.version.Get() != "" }, func(ctx context.Context, id string, _ core.ResourceInfo) (VersionDetails, error) {
		return s.client.Version(ctx, s.AccountID, s.name, id)
	})
	return core.Group{
		kit.Bar(ui.Tabs[bool]{Label: locales.Deployments(cx), Value: h.versions.Get, OnChange: h.versions.Set, TestID: "history", Options: []ui.Option[bool]{
			{Label: locales.Deployments(cx), TestID: "show-deployments"}, {Value: true, Label: locales.Versions(cx), TestID: "show-versions"}}},
			core.Spacer(), kit.New(ui.Button{Text: locales.Upload(cx), Label: locales.UploadVersion(cx), Icon: lucide.Upload, Variant: ui.ButtonSecondary, OnPress: h.pick, TestID: "upload-version"})),
		core.Show{When: h.versions.Get, Then: h.versionTable, Else: h.deploymentTable},
		h.deploymentDialog(cx), h.versionDialog(cx), h.form.dialog(cx), h.uploadDialog(cx),
	}
}

type history struct {
	*scriptPage
	form *deployForm
	// versions shows the versions in place of the deployments.
	versions *core.Signal[bool]

	// A dialog shows version by its ID, another deployment.
	open           *core.Signal[bool]
	version        *core.Signal[string]
	details        *core.Resource[VersionDetails]
	deploymentOpen *core.Signal[bool]
	deployment     *core.Signal[Deployment]

	// Another uploads source, the file named module, with a note as the version's message.
	uploading    *core.Signal[bool]
	module, note *core.Signal[string]
	source       []byte
}

// current is the deployment that takes the traffic now.
func (s *scriptPage) current() Deployment {
	if d := s.deployments.items(); len(d) > 0 {
		return d[0]
	}
	return Deployment{}
}

// share is how much of the traffic the version id takes now, in percent.
func (s *scriptPage) share(id string) float64 {
	for _, v := range s.current().Shares {
		if v.VersionID == id {
			return v.Percentage
		}
	}
	return 0
}

func (h *history) deploymentTable(cx *core.Scope) core.Node {
	split := func(d Deployment) string {
		parts := make([]string, len(d.Shares))
		for i, v := range d.Shares {
			if parts[i] = h.versionName(v.VersionID); len(d.Shares) > 1 {
				parts[i] += " " + percent(cx, v.Percentage)
			}
		}
		return strings.Join(parts, " · ")
	}
	versions := h.scriptPage.versions
	loaded := func() chunk[Version] { c, _ := versions.first.Get(); return c }
	// The deployments' numbers come from the versions, which are about as many, so each further page of the one takes one of the other: wanted is how many. The end can be reached before the versions are there.
	wanted := core.NewSignal(cx, 1)
	cx.Effect(func() {
		if c := loaded(); c.more && c.pages < wanted.Get() && !versions.busy() && versions.failure() == nil {
			cx.Untrack(versions.more)
		}
	})
	more := func() {
		h.deployments.more()
		wanted.Set(max(core.Untracked(cx, loaded).pages, 1) + 1)
	}
	return kit.Async[chunk[Deployment]]{Resource: h.deployments.first, IsEmpty: func(c chunk[Deployment]) bool { return len(c.items) == 0 },
		Empty: kit.Blank{Icon: lucide.Rocket, Title: locales.NoDeployments(cx), TestID: "no-deployments"},
		Then: func(cx *core.Scope, get func() chunk[Deployment]) core.Node {
			active := func(d Deployment) string {
				if d.ID == h.current().ID {
					return locales.Active(cx)
				}
				return ""
			}
			return core.Group{kit.Table[Deployment]{TestID: "deployment", Label: locales.Deployments(cx), Rows: func() []Deployment { return get().items }, Key: func(d Deployment) string { return d.ID }, OnLoadMore: more,
				Name: func(d Deployment) string {
					if badge := active(d); badge != "" {
						return split(d) + ", " + badge
					}
					return split(d)
				},
				OnOpen: func(d Deployment) {
					h.deployment.Set(d)
					h.deploymentOpen.Set(true)
				},
				Columns: []kit.Column[Deployment]{
					{Title: locales.Version(cx), Width: 232, Text: split, Cell: func(cx *core.Scope, row func() Deployment) core.Node {
						return named(cx, func() string { return split(row()) }, func() string { return active(row()) })
					}},
					{Title: locales.Message(cx), Flex: 3, Text: func(d Deployment) string { return h.deploymentMessage(cx, d) }},
					{Title: locales.Author(cx), Flex: 2, Wide: true, Text: func(d Deployment) string { return d.Author }},
					{Title: locales.Created(cx), Width: 110, Trailing: true, End: true, Text: func(d Deployment) string { return kit.Ago(cx, d.Created) }},
				}}, foot(cx, rest[Deployment]{h.deployments}, h.scriptPage.versions)}
		}}
}

func (h *history) versionTable(cx *core.Scope) core.Node {
	feed := h.scriptPage.versions
	return kit.Async[chunk[Version]]{Resource: feed.first, IsEmpty: func(c chunk[Version]) bool { return len(c.items) == 0 },
		Empty: kit.Blank{Icon: lucide.Layers, Title: locales.NoVersions(cx), TestID: "no-versions"},
		Then: func(cx *core.Scope, get func() chunk[Version]) core.Node {
			serves := func(v Version) string {
				if n := h.share(v.ID); n > 0 {
					return percent(cx, n)
				}
				return ""
			}
			return core.Group{kit.Table[Version]{TestID: "version", Label: locales.Versions(cx), Rows: func() []Version { return get().items }, Key: func(v Version) string { return v.ID }, OnLoadMore: feed.more,
				Name: func(v Version) string {
					if badge := serves(v); badge != "" {
						return h.versionName(v.ID) + ", " + badge
					}
					return h.versionName(v.ID)
				},
				OnOpen: func(v Version) { h.show(v.ID) },
				Columns: []kit.Column[Version]{
					{Title: locales.Version(cx), Width: 176, Text: func(v Version) string { return h.versionName(v.ID) }, Cell: func(cx *core.Scope, row func() Version) core.Node {
						return named(cx, func() string { return h.versionName(row().ID) }, func() string { return serves(row()) })
					}},
					{Title: locales.Message(cx), Flex: 3, Text: func(v Version) string { return describe(cx, v) }},
					{Title: locales.Author(cx), Flex: 2, Wide: true, Text: func(v Version) string { return v.Author }},
					{Title: locales.Created(cx), Width: 110, Trailing: true, End: true, Text: func(v Version) string { return kit.Ago(cx, v.Created) }},
				}}, foot(cx, rest[Version]{feed})}
		}}
}

// deploymentMessage is d's own message, or its version's when it has none.
func (h *history) deploymentMessage(cx *core.Scope, d Deployment) string {
	if d.Message == "" && len(d.Shares) == 1 {
		for _, v := range h.scriptPage.versions.items() {
			if v.ID == d.Shares[0].VersionID {
				return describe(cx, v)
			}
		}
	}
	return d.Message
}

// named is a cell of a name with a badge behind it, which stays away while its text is empty.
func named(cx *core.Scope, name, badge func() string) core.Node {
	return core.HStack(core.Style{Gap: 8, MinWidth: core.Pt(0), AlignItems: core.AlignCenter},
		core.Text{ContentFunc: name, MaxLines: 1, Style: ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
		core.Show{When: func() bool { return badge() != "" }, Then: func(*core.Scope) core.Node { return ui.Badge{TextFunc: badge, Variant: ui.BadgeSuccess} }})
}

// describe is the author's message on v, or what made it when that says more than an upload.
func describe(cx *core.Scope, v Version) string {
	switch {
	case v.Message != "":
		return v.Message
	case v.Tag != "":
		return v.Tag
	case v.TriggeredBy == "secret":
		return locales.SecretChange(cx)
	}
	return ""
}

// show opens the dialog of the version id.
func (h *history) show(id string) {
	h.deploymentOpen.Set(false)
	h.version.Set(id)
	h.open.Set(true)
}

// about is the rows of what is known of a version or a deployment, without those that have nothing.
func about(rows ...[2]string) core.Group {
	var out core.Group
	for _, row := range rows {
		if row[1] != "" {
			out = append(out, ui.FormRow{Title: row[0], Value: func() string { return row[1] }})
		}
	}
	return out
}

// scrolled is what a dialog shows of content that may be taller than the window, whose buttons it would push out.
func scrolled(children ...core.Node) core.Node {
	return core.Scroll{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{core.VStack(core.Style{Gap: 16}, children...)}}
}

// identity is the row of an ID, shortened where it does not fit and copied whole.
func identity(cx *core.Scope, id string) core.Node {
	return ui.FormRow{Title: locales.Id(cx), Value: func() string { return id }, Control: kit.CopyButton(cx, locales.Id(cx), func() string { return id })}
}

func (h *history) deploymentDialog(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		d := h.deployment.Get()
		versions := core.Group{}
		for _, v := range d.Shares {
			share := func() string { return percent(cx, v.Percentage) }
			versions = append(versions, kit.Row(ui.FormRow{TitleFunc: func() string { return h.versionName(v.VersionID) }, DetailFunc: func() string { return h.versionMessage(v.VersionID) },
				Value: share, OnPress: func() { h.show(v.VersionID) }, TestID: "deployed-version"}))
		}
		return kit.Info{Open: h.deploymentOpen, Title: locales.Deployment(cx), Text: d.Message, TestID: "deployment-info", Children: []core.Node{
			ui.FormSection{Children: versions},
			ui.FormSection{Children: append(about([2]string{locales.Deployed(cx), kit.Time(cx, d.Created)}, [2]string{locales.Author(cx), d.Author}, [2]string{locales.Origin(cx), d.Source}), identity(cx, d.ID))},
		}}
	})
}

func (h *history) versionDialog(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		id := h.version.Get()
		return kit.Info{Open: h.open, Title: core.Untracked(cx, func() string { return h.versionName(id) }), TestID: "version-info",
			Danger: core.Show{When: func() bool { v, ok := h.details.Get(); return ok && v.ID == id && h.share(id) < 100 }, Then: func(cx *core.Scope) core.Node {
				return ui.Button{TextFunc: func() string { v, _ := h.details.Get(); return h.deployVerb(cx, v.Version) }, Variant: ui.ButtonTinted, TestID: "deploy", OnPress: func() {
					v, _ := h.details.Get()
					h.open.Set(false)
					h.form.edit(v.Version)
				}}
			}},
			Children: []core.Node{kit.Async[VersionDetails]{Resource: h.details, Style: core.Style{MinHeight: core.Pt(200)}, Then: func(cx *core.Scope, get func() VersionDetails) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					v := get()
					if v.ID != id {
						// The version shown before stays until this one's answer comes.
						return core.VStack(core.Style{Padding: core.All(kit.Gutter), MinHeight: core.Pt(200)}, ui.Skeleton{Lines: 5, Label: locales.Loading(cx), TestID: "loading"})
					}
					sections := core.Group{ui.FormSection{Children: append(about([2]string{locales.Message(cx), describe(cx, v.Version)}, [2]string{locales.Created(cx), kit.Time(cx, v.Created)}, [2]string{locales.Author(cx), v.Author},
						[2]string{locales.Origin(cx), v.Source}, [2]string{locales.CompatibilityDate(cx), v.CompatibilityDate}, [2]string{locales.Handlers(cx), strings.Join(v.Handlers, ", ")}), h.address(cx, v.Version), identity(cx, v.ID))}}
					if len(v.Bindings) > 0 {
						sections = append(sections, ui.FormSection{Title: locales.Bindings(cx), Children: []core.Node{bindingRows(cx, v.Bindings, nil)}})
					}
					return scrolled(sections...)
				})
			}}}}
	})
}

// address is the row of v's own URL, while it has one.
func (h *history) address(cx *core.Scope, v Version) core.Node {
	host := func() string {
		if dev, ok := h.dev.Get(); ok && dev.Previews && v.Preview {
			return dev.VersionHost(h.name, v.ID)
		}
		return ""
	}
	return core.Show{When: func() bool { return host() != "" }, Then: func(cx *core.Scope) core.Node {
		return ui.FormRow{Title: locales.Url(cx), DetailFunc: host, TestID: "version-url",
			Control: core.HStack(core.Style{Gap: 2}, kit.Shared(cx, locales.Url(cx), func() string { return "https://" + host() }), visit(cx, host))}
	}}
}

// pick asks for the module of another version, then for its message.
func (h *history) pick() {
	h.pickModule(func(name string, source []byte) {
		h.source = source
		h.module.Set(name)
		h.note.Set("")
		h.uploading.Set(true)
	})
}

// uploadDialog uploads the picked file, and shows the version it made.
func (h *history) uploadDialog(cx *core.Scope) core.Node {
	var made Version
	return kit.Form{Open: h.uploading, Title: locales.UploadVersion(cx), Action: locales.Upload(cx), TestID: "upload", Reload: h.changed, Ends: kit.TellEnd(cx, kit.Uploading, func() string { return h.name }),
		Fields: []core.Node{
			core.Text{Content: locales.UploadText(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})},
			moduleField(cx, h.module.Get),
			kit.TextField(locales.Message(cx), h.note, ui.Input{AutoFocus: true, TestID: "upload-message"}),
		},
		Submit: func() func(ctx context.Context) error {
			u, note := Upload{Name: h.name, File: h.module.GetUntracked(), Source: h.source, KeepAssets: true}, strings.TrimSpace(h.note.GetUntracked())
			return func(ctx context.Context) (err error) {
				made, err = h.client.UploadVersion(ctx, h.AccountID, u, note)
				return err
			}
		},
		Done: func() {
			feed := h.scriptPage.versions
			if c := core.Untracked(cx, func() chunk[Version] { c, _ := feed.first.Get(); return c }); made.ID != "" {
				// The list knows the version's number before it loads again.
				c.items = append([]Version{made}, c.items...)
				feed.first.Mutate(c)
				h.show(made.ID)
			}
			kit.Notify(h.page.cx, locales.VersionUploaded(h.cx))
			h.versions.Set(true)
			h.changed()
		}}
}
