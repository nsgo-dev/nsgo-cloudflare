package pages

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages/locales"
)

// projectName is what a project can be called, as its host begins with it.
var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// creation returns the button that makes a project, and its dialog.
func (s *service) creation(cx *core.Scope) (button, dialog core.Node) {
	open, name, branch := core.NewSignal(cx, false), core.NewSignal(cx, ""), core.NewSignal(cx, "")
	button = ui.Button{Text: locales.Create(cx), Icon: lucide.Plus, TestID: "create", OnPress: func() {
		name.Set("")
		branch.Set("main")
		open.Set(true)
	}}
	called := kit.TextField(locales.Name(cx), name, ui.Input{Placeholder: "my-site", AutoFocus: true, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "create-name",
		Invalid: func() bool { n := strings.TrimSpace(name.Get()); return n != "" && !projectName.MatchString(n) }})
	called.Rule = locales.NameRule(cx)
	var made string
	return button, kit.Form{Open: open, Title: locales.Create(cx), Action: locales.CreateShort(cx), TestID: "create-form", Reload: s.projects.Refetch,
		Fields: []core.Node{called, kit.TextField(locales.ProductionBranch(cx), branch, ui.Input{Placeholder: "main", TestID: "create-branch", Style: core.Style{FontFamily: ui.Mono, FontSize: 12}}),
			note(locales.CreateNote(cx), "create-note")},
		Valid: func() bool {
			return projectName.MatchString(strings.TrimSpace(name.Get())) && strings.TrimSpace(branch.Get()) != ""
		},
		Submit: func() func(ctx context.Context) error {
			name, branch := strings.TrimSpace(name.GetUntracked()), strings.TrimSpace(branch.GetUntracked())
			// The field may say something else by the time the answer comes.
			made = name
			return func(ctx context.Context) error {
				_, err := s.client.CreateProject(ctx, s.AccountID, name, branch)
				return err
			}
		},
		Done: func() {
			kit.Notify(s.cx, locales.ProjectCreated(s.cx))
			s.projects.Refetch()
			s.nav.Push(route{Project: made})
		}}
}

func note(text, id string) core.Node {
	return core.Text{Content: text, TestID: id, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})}
}

// uploadForm is the dialog that deploys a folder.
type uploadForm struct {
	*projectPage
	open *core.Signal[bool]
	// picked is the folder, nil until there is one.
	picked *core.Signal[*core.Directory]
	branch *core.Signal[string]
	site   *core.Resource[site]
	// sent of total files are uploaded, while total is not zero.
	sent, total *core.Signal[int]
	// going counts the uploads under way, where one that was given up may still end while the next goes.
	going *core.Signal[int]
}

func newUploadForm(p *projectPage) *uploadForm {
	cx := p.cx
	f := &uploadForm{projectPage: p, open: core.NewSignal(cx, false), picked: core.NewSignal[*core.Directory](cx, nil), branch: core.NewSignal(cx, ""), sent: core.NewSignal(cx, 0), total: core.NewSignal(cx, 0), going: core.NewSignal(cx, 0)}
	kit.Hold(cx, func() bool { return f.going.Get() > 0 })
	f.site = core.NewResource(cx, func() (*core.Directory, bool) { d := f.picked.Get(); return d, d != nil && f.open.Get() }, func(ctx context.Context, d *core.Directory, _ core.ResourceInfo) (site, error) {
		return readSite(ctx, d)
	})
	return f
}

func (f *uploadForm) show() {
	v, _ := now(f.cx, f.project)
	f.picked.Set(nil)
	f.branch.Set(v.ProductionBranch)
	f.total.Set(0)
	f.open.Set(true)
}

func (f *uploadForm) pick() {
	f.cx.PickDirectories(core.PickDirectoriesOptions{Title: locales.ChooseFolder(f.cx)}, func(dirs []core.Directory, err error) {
		kit.Fail(f.cx, err)
		if len(dirs) > 0 {
			f.picked.Set(&dirs[0])
		}
	})
}

// uploadError is err in the user's words where this package made it.
func uploadError(cx *core.Scope, err error) string {
	if large, ok := errors.AsType[*TooLargeError](err); ok {
		return locales.FileTooLarge(cx, large.Name)
	}
	for known, text := range map[error]string{ErrNoFiles: locales.NoFiles(cx), ErrTooManyFiles: locales.TooManyFiles(cx, kit.Count(cx, MaxFiles)), ErrWorkerFolder: locales.WorkerFolder(cx)} {
		if errors.Is(err, known) {
			return text
		}
	}
	return kit.Explain(cx, err)
}

// about says what is in the folder, and what to know before all of it is public.
func (f *uploadForm) about(cx *core.Scope) core.Node {
	if f.picked.Get() == nil {
		return nil
	}
	if err := f.site.Err(); err != nil && !f.site.Loading() {
		return core.Text{Content: uploadError(cx, err), Role: core.RoleAlert, TestID: "upload-problem", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger})}
	}
	s, ok := f.site.Get()
	if !ok || f.site.Loading() {
		return note(locales.ReadingFolder(cx), "upload-reading")
	}
	list := core.Group{note(locales.FolderHas(cx, len(s.names)+len(s.parts), kit.Bytes(cx, float64(s.size))), "upload-size")}
	if !s.index && len(s.names) > 0 {
		list = append(list, note(locales.NoIndex(cx), "upload-no-index"))
	}
	if s.functions {
		list = append(list, note(locales.FunctionsLeft(cx), "upload-functions"))
	}
	if s.linked != "" {
		list = append(list, note(locales.LinksLeft(cx, s.linked), "upload-linked"))
	}
	if s.hidden != "" {
		list = append(list, note(locales.HiddenFiles(cx, s.hidden), "upload-hidden"))
	}
	return core.VStack(core.Style{Gap: 6}, list...)
}

func (f *uploadForm) dialog(cx *core.Scope) core.Node {
	var started Deployment
	return kit.Form{Open: f.open, Title: locales.Deploy(cx), Action: locales.Deploy(cx), TestID: "upload-form", Reload: f.changed, Ends: kit.TellEnd(cx, kit.Uploading, func() string { return f.name }),
		Fields: []core.Node{
			kit.Field{Label: locales.Folder(cx), Control: ui.Button{Icon: lucide.FolderOpen, Variant: ui.ButtonSecondary, OnPress: f.pick, TestID: "upload-folder", TextFunc: func() string {
				if d := f.picked.Get(); d != nil {
					return d.Name
				}
				return locales.ChooseFolder(cx)
			}, LabelFunc: func() string {
				if d := f.picked.Get(); d != nil {
					return locales.Folder(cx) + ", " + d.Name
				}
				return locales.ChooseFolder(cx)
			}}},
			core.Dynamic(f.about),
			kit.TextField(locales.Branch(cx), f.branch, ui.Input{TestID: "upload-branch", Style: core.Style{FontFamily: ui.Mono, FontSize: 12}}),
			core.Show{When: func() bool { return f.total.Get() > 0 }, Then: func(cx *core.Scope) core.Node {
				return core.VStack(core.Style{Gap: 6}, core.Text{TestID: "upload-progress", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string {
					return locales.UploadedOf(cx, kit.Count(cx, float64(f.sent.Get())), kit.Count(cx, float64(f.total.Get())))
				}},
					ui.Progress{Label: locales.Deploy(cx), Value: func() float32 { return 100 * float32(f.sent.Get()) / float32(max(1, f.total.Get())) }})
			}},
		},
		Valid: func() bool {
			_, ok := f.site.Get()
			return f.picked.Get() != nil && ok && !f.site.Loading() && f.site.Err() == nil && strings.TrimSpace(f.branch.Get()) != ""
		},
		Submit: func() func(ctx context.Context) error {
			f.total.Set(0)
			count := func(by int) { f.going.Update(func(n int) int { return n + by }) }
			count(1)
			u := Upload{Files: *f.picked.GetUntracked(), Branch: strings.TrimSpace(f.branch.GetUntracked()), Progress: func(sent, total int) {
				f.cx.Post(func() {
					f.sent.Set(sent)
					f.total.Set(total)
				})
			}}
			return func(ctx context.Context) (err error) {
				defer f.cx.Post(func() { count(-1) })
				started, err = f.client.Upload(ctx, f.AccountID, f.name, u)
				return err
			}
		},
		Done: func() { f.started(started) }}
}
