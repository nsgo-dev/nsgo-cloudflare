package firewall

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall/locales"
)

// securityTxtPage is the website's security.txt.
type securityTxtPage struct {
	*page
	cx   *core.Scope
	file *core.Resource[*SecurityTxt]
	open *core.Signal[bool]
	// opened is the file as it was when the dialog opened, nil for none.
	opened    *core.Signal[*SecurityTxt]
	expires   *core.Signal[base.DateValue]
	languages *core.Signal[string]
	contact   *kit.Tags
	links     []securityLinks
}

// securityLinks is a list of links in the dialog, of being the one of a file.
type securityLinks struct {
	id, label string
	of        func(*SecurityTxt) *[]string
	tags      *kit.Tags
}

func newSecurityTxtPage(p *page, cx *core.Scope) *securityTxtPage {
	links := func(id, label string, of func(*SecurityTxt) *[]string) securityLinks {
		return securityLinks{id: id, label: label, of: of, tags: kit.NewTags(cx, nil, cleanLinks)}
	}
	return &securityTxtPage{page: p, cx: cx, open: core.NewSignal(cx, false), opened: core.NewSignal[*SecurityTxt](cx, nil), expires: core.NewSignal(cx, base.DateValue{}), languages: core.NewSignal(cx, ""), contact: kit.NewTags(cx, nil, cleanContacts),
		links: []securityLinks{
			links("policy", locales.SecurityPolicy(cx), func(t *SecurityTxt) *[]string { return &t.Policy }),
			links("encryption", locales.SecurityKeys(cx), func(t *SecurityTxt) *[]string { return &t.Encryption }),
			links("acknowledgments", locales.Acknowledgments(cx), func(t *SecurityTxt) *[]string { return &t.Acknowledgments }),
			links("hiring", locales.Hiring(cx), func(t *SecurityTxt) *[]string { return &t.Hiring }),
			links("canonical", locales.Canonical(cx), func(t *SecurityTxt) *[]string { return &t.Canonical }),
		},
		file: core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (*SecurityTxt, error) {
			return p.client.SecurityTxt(ctx, p.ZoneID)
		})}
}

// cleanLinks are the links typed or pasted, each once, with the scheme that people leave out.
func cleanLinks(tags, _ []string) []string {
	return cleanAddresses(tags, func(a string) string { return "https://" + a })
}

// cleanContacts is cleanLinks for ways to reach somebody, which may be an email address or a telephone number.
func cleanContacts(tags, _ []string) []string {
	return cleanAddresses(tags, func(a string) string {
		switch {
		case strings.Contains(a, "@") && !strings.Contains(a, "/"):
			return "mailto:" + a
		case strings.HasPrefix(a, "+") && !strings.ContainsFunc(a, func(r rune) bool { return !strings.ContainsRune("+-() 0123456789", r) }):
			return "tel:" + strings.Join(strings.FieldsFunc(a, func(r rune) bool { return strings.ContainsRune("-() ", r) }), "-")
		}
		return "https://" + a
	})
}

func cleanAddresses(tags []string, whole func(string) string) []string {
	var list []string
	for _, tag := range tags {
		for _, a := range strings.FieldsFunc(tag, func(r rune) bool { return strings.ContainsRune(",;，；\n", r) }) {
			a = strings.TrimSpace(input.Narrow(a))
			if a == "" {
				continue
			}
			if before, _, ok := strings.Cut(a, ":"); !ok || strings.ContainsAny(before, ".@/") {
				a = whole(a)
			}
			if !slices.Contains(list, a) {
				list = append(list, a)
			}
		}
	}
	return list
}

// securityAddress reports whether a may stand in a security.txt: anything with a scheme, as keys have "dns:" and "openpgp4fpr:", but a page only with HTTPS.
func securityAddress(a string) bool {
	u, err := url.Parse(a)
	return err == nil && u.Scheme != "" && u.Scheme != "http" && (u.Scheme != "https" || u.Hostname() != "") && !strings.ContainsAny(a, " \t")
}

// pickerDay is the date of t as a picker shows it, which knows days of the user's time zone alone: the file expires at the end of a day of UTC's.
func pickerDay(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

func (f *securityTxtPage) now() *SecurityTxt { t, _ := f.file.Get(); return t }

func (f *securityTxtPage) edit() {
	was := core.Untracked(f.cx, f.now)
	f.opened.Set(was)
	now := SecurityTxt{Enabled: true, Expires: f.cx.Now().AddDate(1, 0, -1)}
	if was != nil {
		now = *was
	}
	f.contact.Set(now.Contact)
	f.expires.Set(base.DateValue{Start: pickerDay(now.Expires)})
	f.languages.Set(now.Languages)
	for _, l := range f.links {
		l.tags.Set(*l.of(&now))
	}
	f.open.Set(true)
}

// next is the file the dialog holds.
func (f *securityTxtPage) next() SecurityTxt {
	next := SecurityTxt{Enabled: true}
	was := f.opened.Get()
	if was != nil {
		next = *was
	}
	next.Contact, next.Languages = f.contact.Get(), strings.TrimSpace(f.languages.Get())
	if d := f.expires.Get().Start; !d.IsZero() && (was == nil || !d.Equal(pickerDay(was.Expires))) {
		next.Expires = time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 59, 0, time.UTC)
	}
	for _, l := range f.links {
		*l.of(&next) = l.tags.Get()
	}
	return next
}

func (f *securityTxtPage) valid() bool {
	next := f.next()
	for _, list := range next.lists() {
		if slices.ContainsFunc(*list, func(a string) bool { return !securityAddress(a) }) {
			return false
		}
	}
	return len(next.Contact) > 0 && !next.Expires.IsZero()
}

func (f *securityTxtPage) unsaved() bool {
	if was := f.opened.Get(); was != nil {
		return !f.next().Same(*was)
	}
	next := f.next()
	for _, list := range next.lists() {
		if len(*list) > 0 {
			return true
		}
	}
	return next.Languages != ""
}

// set puts next in the place of was, and says in words that someone else was faster.
func (f *securityTxtPage) set(was *SecurityTxt, next SecurityTxt) func(ctx context.Context) error {
	changed := errors.New(locales.SecurityTxtChanged(f.cx))
	return func(ctx context.Context) error {
		err := f.client.SetSecurityTxt(ctx, f.ZoneID, was, next)
		if errors.Is(err, ErrSecurityTxtChanged) {
			return changed
		}
		return err
	}
}

func (f *securityTxtPage) screen(cx *core.Scope) base.NavPage {
	body := kit.Async[*SecurityTxt]{Resource: f.file, IsEmpty: func(t *SecurityTxt) bool { return t == nil },
		Empty: kit.Blank{Icon: lucide.FileText, Title: locales.NoSecurityTxt(cx), TestID: "no-security-txt", Action: kit.New(ui.Button{Text: locales.SetUp(cx), OnPress: f.edit, TestID: "security-txt-new"})},
		Then:  f.view}
	there := func() bool { return f.now() != nil }
	return kit.Page{Title: locales.SecurityTxt(cx), TestID: "security-txt", Back: func() { f.nav.Pop(1) }, Body: core.VStack(ui.FillRest, body, f.dialog(cx)), Actions: []core.Node{
		kit.Refresh(cx, f.file.Loading, f.file.Refetch),
		kit.More(core.NewSignal(cx, false), locales.More(cx),
			core.Show{When: there, Then: func(cx *core.Scope) core.Node {
				return ui.MenuItem{Text: locales.DeleteSecurityTxt(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "security-txt-delete", OnSelect: f.remove}
			}},
			kit.InDashboard(cx, kit.DashSecurity.In(f.AccountID, f.ZoneName))),
		core.Show{When: there, Then: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.Edit(cx), Icon: lucide.Pencil, Variant: ui.ButtonSecondary, OnPress: f.edit, TestID: "security-txt-edit"}
		}},
	}}.Screen(cx)
}

func (f *securityTxtPage) remove() {
	f.confirm.Ask(locales.DeleteSecurityTxtTitle(f.cx), locales.DeleteSecurityTxtText(f.cx), locales.DeleteSecurityTxt(f.cx), func(ctx context.Context) error {
		return f.client.DeleteSecurityTxt(ctx, f.ZoneID)
	}, func() { kit.Settle(f.cx, f.file, nil) })
}

// turn has Cloudflare answer with the file, or leave requests for it to the origin.
func (f *securityTxtPage) turn(on bool) {
	was := core.Untracked(f.cx, f.now)
	if was == nil {
		return
	}
	next := *was
	next.Enabled = on
	f.file.Mutate(&next)
	work := f.set(was, next)
	f.task.Run(func(ctx context.Context) error {
		err := work(ctx)
		if err != nil {
			f.page.cx.Post(func() { f.file.Mutate(was); f.file.Refetch() })
		}
		return err
	}, func() { kit.Settle(f.page.cx, f.file, &next) })
}

func (f *securityTxtPage) view(cx *core.Scope, get func() *SecurityTxt) core.Node {
	now := func() SecurityTxt {
		if t := get(); t != nil {
			return *t
		}
		return SecurityTxt{}
	}
	rows := []core.Node{ui.FormRow{Title: locales.SecurityTxtOn(cx), TestID: "security-txt-on-row", Control: ui.Switch{Label: locales.SecurityTxtOn(cx), Checked: func() bool { return now().Enabled }, Disabled: func() bool { return f.task.Busy() || f.file.Loading() }, OnChange: f.turn, TestID: "security-txt-on"}}}
	if f.ZoneName != "" {
		address := "https://" + f.ZoneName + "/.well-known/security.txt"
		rows = append(rows, kit.Value(cx, locales.SecurityAddress(cx), func() string { return address }))
	}
	rows = append(rows,
		core.Show{When: func() bool { return now().Expires.Before(cx.Now()) }, Then: func(cx *core.Scope) core.Node {
			return ui.FormRow{Title: locales.SecurityExpires(cx), Detail: kit.Date(cx, now().Expires.UTC(), "yMMMd"), Control: ui.Badge{Text: locales.Expired(cx), Variant: ui.BadgeDanger}, TestID: "security-expired"}
		}, Else: func(cx *core.Scope) core.Node {
			return ui.FormRow{Title: locales.SecurityExpires(cx), Value: func() string { return kit.Date(cx, now().Expires.UTC(), "yMMMd") }, TestID: "security-expires"}
		}},
		core.Show{When: func() bool { return now().Languages != "" }, Then: func(cx *core.Scope) core.Node {
			return ui.FormRow{Title: locales.SecurityLanguages(cx), Value: func() string { return now().Languages }}
		}})
	list := func(id, title string, of func(*SecurityTxt) *[]string) core.Node {
		all := func() []string {
			t := now()
			var list []string
			for _, a := range *of(&t) {
				// Nothing keeps a file written elsewhere from saying the same twice.
				if !slices.Contains(list, a) {
					list = append(list, a)
				}
			}
			return list
		}
		return core.Show{When: func() bool { return len(all()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.FormSection{Title: title, TestID: "security-" + id, Children: []core.Node{core.Each(all, func(a string) string { return a }, func(cx *core.Scope, item func() string, _ func() int) core.Node {
				a := core.Untracked(cx, item)
				return ui.FormRow{Title: a, Control: kit.CopyButton(cx, a, func() string { return a })}
			})}}
		}}
	}
	sections := []core.Node{ui.FormSection{Children: rows}, list("contact", locales.SecurityContact(cx), func(t *SecurityTxt) *[]string { return &t.Contact })}
	for _, l := range f.links {
		sections = append(sections, list(l.id, l.label, l.of))
	}
	return kit.Scroll(sections...)
}

func (f *securityTxtPage) dialog(cx *core.Scope) core.Node {
	full := core.Style{Width: core.Pct(100)}
	tags := func(id, label, placeholder, rule string, list *kit.Tags) core.Node {
		bad := func() bool {
			return slices.ContainsFunc(list.Entered(), func(a string) bool { return !securityAddress(a) })
		}
		return kit.Field{Label: label, Invalid: bad, Rule: rule, Control: list.Input(ui.TagInput{Placeholder: placeholder, Label: label, Style: full, TestID: "form-" + id, RemoveLabel: func(a string) string { return locales.RemoveRule(cx, a) }})}
	}
	fields := []core.Node{
		tags("contact", locales.SecurityContact(cx), "security@"+f.zone(), locales.SecurityContactRule(cx), f.contact),
		kit.Field{Label: locales.SecurityExpires(cx), Control: ui.DatePicker{Label: locales.SecurityExpires(cx), Value: f.expires.Get, OnChange: f.expires.Set, Style: full, TestID: "form-expires", DisabledMatcher: func(d time.Time) bool { return d.Before(cx.Now()) }}},
		kit.TextField(locales.SecurityLanguages(cx), f.languages, ui.Input{Placeholder: "en, ja", NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "form-languages"}),
	}
	for _, l := range f.links {
		example := "https://" + f.zone() + "/" + map[string]string{"policy": "disclosure", "encryption": "pgp-key.txt", "acknowledgments": "thanks", "hiring": "jobs", "canonical": ".well-known/security.txt"}[l.id]
		fields = append(fields, tags(l.id, l.label, example, locales.SecurityLinkRule(cx), l.tags))
	}
	return kit.Form{Open: f.open, Title: locales.SecurityTxt(cx), TestID: "security-txt-form", Fields: fields, Valid: f.valid, Unsaved: f.unsaved, Reload: f.file.Refetch,
		Submit: func() func(ctx context.Context) error {
			return f.set(f.opened.GetUntracked(), core.Untracked(cx, f.next))
		},
		Done: func() {
			kit.Notify(f.page.cx, locales.SecurityTxtSaved(f.page.cx))
			f.file.Refetch()
		}}
}
