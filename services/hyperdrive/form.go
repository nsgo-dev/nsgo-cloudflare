package hyperdrive

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/hyperdrive/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vpc"
)

// How the form gets to the database.
const (
	reachPublic = "public"
	reachAccess = "access"
	reachVPC    = "vpc"
)

// maxStale is the most seconds the form takes for Caching.Stale: Cloudflare documents no limit, and a time.Duration has one.
const maxStale = math.MaxInt32

// form is the page that creates a configuration, or edits old when it has an ID. What it has of passwords lives in its signals, and ends with the page.
type form struct {
	*page
	cx     *core.Scope
	old    Config
	from   *detail
	saving *kit.Task
	// confirm hides the page's: a question of the form's goes away with it, as when a save ends while it asks.
	confirm *kit.Confirm

	// text is a connection string to read, which fills the fields.
	text                                   *core.Signal[string]
	name, kind, reach                      *core.Signal[string]
	host, port, accessID, service          *core.Signal[string]
	database, user, password, accessSecret *core.Signal[string]
	cached                                 *core.Signal[bool]
	maxAge, stale, limit                   *core.Signal[string]
	mode, ca, clientCert                   *core.Signal[string]
	certificates                           *core.Resource[[]Certificate]
	services                               *core.Resource[[]vpc.Service]
}

func newForm(p *page, cx *core.Scope, r route) *form {
	c := r.config
	text := func(s string) *core.Signal[string] { return core.NewSignal(cx, s) }
	number := func(n int) *core.Signal[string] {
		if n == 0 {
			return text("")
		}
		return text(strconv.Itoa(n))
	}
	port := c.Origin.Port
	if port == 0 {
		port = c.Kind.Port()
	}
	reach := reachPublic
	switch {
	case c.Origin.Service != "":
		reach = reachVPC
	case c.Origin.AccessClientID != "":
		reach = reachAccess
	}
	f := &form{page: p, cx: cx, old: c, from: r.from, saving: kit.NewTask(cx), confirm: kit.NewConfirm(cx), text: text(""), name: text(c.Name), kind: text(string(c.Kind)), reach: text(reach),
		host: text(c.Origin.Host), port: number(port), accessID: text(c.Origin.AccessClientID), service: text(c.Origin.Service), database: text(c.Database), user: text(c.User), password: text(""), accessSecret: text(""),
		cached: core.NewSignal(cx, !c.Caching.Off), maxAge: text(strconv.FormatInt(seconds(c.Caching.MaxAge), 10)), stale: text(strconv.FormatInt(seconds(c.Caching.Stale), 10)), limit: number(c.ConnectionLimit),
		mode: text(string(c.TLS.Mode)), ca: text(c.TLS.CA), clientCert: text(c.TLS.Client)}
	f.certificates = kit.NewResource(cx, p.Session, p.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Certificate, error) {
		return p.client.Certificates(ctx, p.AccountID)
	})
	f.services = kit.NewResource(cx, p.Session, p.AccountID, func() (struct{}, bool) { return struct{}{}, f.reach.Get() == reachVPC }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]vpc.Service, error) {
		return vpc.NewClient(p.Session).List(ctx, p.AccountID)
	})
	return f
}

// fresh reports whether the form makes a new configuration.
func (f *form) fresh() bool { return f.old.ID == "" }

// whole reads a whole number of at least low, and at most high when that is above low.
func whole(s string, low, high int) (int, bool) {
	n, ok := input.Number(s)
	return n, ok && n >= low && (high <= low || n <= high)
}

// filled is the configuration the fields say, with the secrets typed.
func (f *form) filled() (Config, Secrets) {
	c, secrets := f.old, Secrets{Password: f.password.Get()}
	c.Name = strings.TrimSpace(f.name.Get())
	if !f.old.Managed() {
		c.Kind, c.Database, c.User = Kind(f.kind.Get()), strings.TrimSpace(f.database.Get()), strings.TrimSpace(f.user.Get())
		host := strings.TrimSpace(f.host.Get())
		switch f.reach.Get() {
		case reachVPC:
			c.Origin = Origin{Service: strings.TrimSpace(f.service.Get())}
		case reachAccess:
			c.Origin, secrets.AccessClientSecret = Origin{Host: host, AccessClientID: strings.TrimSpace(f.accessID.Get())}, strings.TrimSpace(f.accessSecret.Get())
		default:
			port, _ := whole(f.port.Get(), 1, MaxPort)
			c.Origin = Origin{Host: host, Port: port}
		}
	}
	c.Caching.Off = !f.cached.Get()
	if !c.Caching.Off {
		age, _ := whole(f.maxAge.Get(), 1, int(seconds(MaxAge)))
		stale, _ := whole(f.stale.Get(), 0, maxStale)
		c.Caching.MaxAge, c.Caching.Stale = time.Duration(age)*time.Second, time.Duration(stale)*time.Second
	}
	c.ConnectionLimit, _ = whole(f.limit.Get(), MinConnections, 0)
	if c.Origin.Service == "" {
		c.TLS = TLS{Mode: TLSMode(f.mode.Get()), Client: strings.TrimSpace(f.clientCert.Get())}
		if c.TLS.Mode.NeedsCA() {
			c.TLS.CA = strings.TrimSpace(f.ca.Get())
		}
	}
	return c, secrets
}

func (f *form) changed() bool {
	c, secrets := f.filled()
	return c != f.old || secrets != Secrets{}
}

// secretNeeded reports whether the Access secret has to be typed: Cloudflare takes a tunnel's hostname and client ID only together with it.
func (f *form) secretNeeded() bool {
	c, _ := f.filled()
	return c.Origin.AccessClientID != "" && (f.fresh() || c.Origin != f.old.Origin)
}

func (f *form) valid() bool {
	c, secrets := f.filled()
	if !f.old.Managed() {
		switch at := c.Origin; f.reach.Get() {
		case reachVPC:
			if at.Service == "" {
				return false
			}
		case reachAccess:
			if at.Host == "" || at.AccessClientID == "" || f.secretNeeded() && secrets.AccessClientSecret == "" {
				return false
			}
		default:
			if _, ok := whole(f.port.Get(), 1, MaxPort); at.Host == "" || !ok {
				return false
			}
		}
		if c.Database == "" || c.User == "" || f.fresh() && secrets.Password == "" {
			return false
		}
	}
	if _, ok := whole(f.maxAge.Get(), 1, int(seconds(MaxAge))); f.cached.Get() && !ok {
		return false
	}
	if _, ok := whole(f.stale.Get(), 0, maxStale); f.cached.Get() && !ok {
		return false
	}
	return c.Name != "" && f.limitValid() && (c.Origin.Service != "" || !c.TLS.Mode.NeedsCA() || c.TLS.CA != "") && f.changed()
}

// limitValid takes no limit only while there is none yet: Cloudflare has no way back to the plan's.
func (f *form) limitValid() bool {
	if strings.TrimSpace(f.limit.Get()) == "" {
		return f.old.ConnectionLimit == 0
	}
	_, ok := whole(f.limit.Get(), MinConnections, 0)
	return ok
}

// read fills the fields from a connection string as soon as it is one.
func (f *form) read(text string) {
	f.text.Set(text)
	c, secrets, err := ParseURL(text)
	if err != nil {
		return
	}
	f.kind.Set(string(c.Kind))
	f.host.Set(c.Origin.Host)
	f.port.Set(strconv.Itoa(c.Origin.Port))
	f.database.Set(c.Database)
	f.user.Set(c.User)
	if secrets.Password != "" {
		f.password.Set(secrets.Password)
	}
	f.reach.Set(reachPublic)
}

func (f *form) save() {
	if !core.Untracked(f.cx, f.valid) {
		return
	}
	var next Config
	var secrets Secrets
	f.cx.Untrack(func() { next, secrets = f.filled() })
	changed := locales.Changed(f.cx)
	var saved Config
	f.saving.RunQuiet(func(ctx context.Context) (err error) {
		if f.fresh() {
			saved, err = f.client.Create(ctx, f.AccountID, next, secrets)
			return err
		}
		saved, err = f.client.Update(ctx, f.AccountID, f.old.ID, secrets, func(now *Config) error {
			// What is typed of secrets is for the database and the user the form shows, not for others set meanwhile.
			if !merge(now, f.old, next) || secrets != (Secrets{}) && (now.Origin != next.Origin || now.User != next.User) {
				return errors.New(changed)
			}
			return nil
		})
		return err
	}, func() {
		f.configs.Refetch()
		if f.fresh() {
			kit.Notify(f.page.cx, locales.CreatedDone(f.page.cx))
			f.nav.Replace(route{config: saved})
			return
		}
		kit.Notify(f.page.cx, locales.Saved(f.page.cx))
		f.from.set(saved)
		f.nav.Pop(1)
	})
}

// merge puts into now what the form changed from old to next, and reports false when something of it was changed elsewhere too.
func merge(now *Config, old, next Config) bool {
	return set(&now.Name, old.Name, next.Name) && set(&now.Kind, old.Kind, next.Kind) && set(&now.Origin, old.Origin, next.Origin) && set(&now.Database, old.Database, next.Database) && set(&now.User, old.User, next.User) &&
		set(&now.Caching, old.Caching, next.Caching) && set(&now.TLS, old.TLS, next.TLS) && set(&now.ConnectionLimit, old.ConnectionLimit, next.ConnectionLimit)
}

func set[T comparable](now *T, old, next T) bool {
	if next == old || next == *now {
		return true
	}
	if *now != old {
		return false
	}
	*now = next
	return true
}

// leave goes back, and asks first when that loses what was typed.
func (f *form) leave() {
	if !core.Untracked(f.cx, f.changed) {
		f.nav.Pop(1)
		return
	}
	f.confirm.Ask(locales.DiscardTitle(f.cx), "", locales.Discard(f.cx), func(context.Context) error { return nil }, func() {
		unsure := f.saving.Unsure()
		f.nav.Pop(1)
		if unsure {
			f.configs.Refetch()
		}
	})
}

func (f *form) screen(cx *core.Scope) base.NavPage {
	title, action := locales.Edit(cx), kit.SaveLabel(cx)
	if f.fresh() {
		title, action = locales.Add(cx), locales.Create(cx)
	}
	groups := []core.Node{kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: f.fresh(), TestID: "form-name"})}
	if !f.old.Managed() {
		groups = append(groups, f.connection(cx))
	}
	groups = append(groups, f.cachingAndPool(cx), core.Show{When: func() bool { return f.old.Managed() || f.reach.Get() != reachVPC }, Then: f.security})
	// A refusal is of what was sent: over fields that changed since, it would read as a fault of what they say now.
	type sent struct {
		Config
		Secrets
	}
	edited := core.NewSignal(cx, false)
	core.Watch(cx, func() sent { c, secrets := f.filled(); return sent{c, secrets} }, func(sent) { edited.Set(true) })
	core.Watch(cx, f.saving.Busy, func(bool) { edited.Set(false) })
	body := core.VStack(ui.FillRest,
		// Over what scrolls, since the fields are longer than most windows.
		core.Show{When: func() bool { return f.saving.Err() != nil && !edited.Get() }, Then: func(cx *core.Scope) core.Node {
			return core.View{Role: core.RoleAlert, TestID: "form-error", Style: core.Style{FlexShrink: core.NoShrink, Padding: core.Symmetric(8, kit.Gutter), Background: core.ColorDanger.Faded(0.08)}, Children: []core.Node{
				core.Text{ContentFunc: func() string {
					if err := f.saving.Err(); err != nil {
						return kit.Explain(cx, err)
					}
					return ""
				}, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "form-error-text"},
			}}
		}},
		core.Scroll{Style: ui.FillRest, Children: []core.Node{core.VStack(core.Style{Padding: core.All(kit.Gutter), Gap: 24, MaxWidth: core.Pt(600), Width: core.Pct(100)}, groups...)}}, f.confirm)
	return kit.Page{Title: title, Body: body, Back: f.leave, Unsaved: f.changed, TestID: "form",
		Actions: []core.Node{ui.Button{Text: action, Busy: f.saving.Busy, Disabled: func() bool { return !f.valid() }, OnPress: f.save, TestID: "form-save"}}}.Screen(cx)
}

// group is fields under a title of their own.
func group(title string, fields ...core.Node) core.Node {
	return core.VStack(core.Style{Gap: 14}, append([]core.Node{core.Text{Content: title, Role: core.RoleHeader, Style: ui.TypeTitle}}, fields...)...)
}

// pair puts two fields side by side, the first as wide as first says beside the second's 1.
func pair(first float32, a, b core.Node) core.Node {
	half := core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}
	return core.View{Style: core.Style{Direction: core.Row, Gap: 12}, Children: []core.Node{core.VStack(half.Merge(core.Style{FlexGrow: first}), a), core.VStack(half, b)}}
}

// wrong is what a field's text is missing, under the field.
func wrong(problem func() string, testID string) core.Node {
	return core.Show{When: func() bool { return problem() != "" }, Then: func(*core.Scope) core.Node {
		return core.Text{ContentFunc: problem, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: testID}
	}}
}

// number is a field of a whole number from low, to high when that is above low. blank allows none.
func number(cx *core.Scope, label string, s *core.Signal[string], low, high int, blank bool, placeholder, testID string) core.Node {
	problem := func() string {
		if _, ok := whole(s.Get(), low, high); ok || blank && strings.TrimSpace(s.Get()) == "" {
			return ""
		}
		if high > low {
			return locales.Between(cx, kit.Count(cx, float64(low)), kit.Count(cx, float64(high)))
		}
		return locales.AtLeast(cx, kit.Count(cx, float64(low)))
	}
	return kit.Field{Label: label, Control: core.VStack(core.Style{Gap: 6},
		ui.Input{Label: label, Value: s.Get, OnChange: s.Set, KeyboardType: core.KeyboardNumber, NoAutoCorrect: true, Placeholder: placeholder, Invalid: func() bool { return problem() != "" }, TestID: testID}, wrong(problem, testID+"-problem"))}
}

func (f *form) connection(cx *core.Scope) core.Node {
	stays := ""
	if !f.fresh() {
		stays = locales.Stays(cx)
	}
	kinds := []ui.Option[string]{{Value: string(Postgres), Label: Postgres.Name()}, {Value: string(MySQL), Label: MySQL.Name()}}
	reaches := []ui.Option[string]{{Value: reachPublic, Label: locales.PublicShort(cx), TestID: "reach-public"}, {Value: reachAccess, Label: locales.AccessShort(cx), TestID: "reach-access"}, {Value: reachVPC, Label: locales.Vpc(cx), TestID: "reach-vpc"}}
	unread := func() string {
		if _, _, err := ParseURL(f.text.Get()); err != nil && strings.TrimSpace(f.text.Get()) != "" {
			return locales.BadConnectionString(cx)
		}
		return ""
	}
	label := locales.ConnectionString(cx)
	return group(locales.Connection(cx),
		kit.Field{Label: label, Control: core.VStack(core.Style{Gap: 6},
			// It has the password in it, so it is hidden as one.
			ui.Input{Label: label, Value: f.text.Get, OnChange: f.read, Masked: true, AutoComplete: core.AutoCompleteOff, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, Placeholder: "postgres://user:password@host:5432/database", TestID: "form-url"},
			wrong(unread, "form-url-problem"))},
		kit.Field{Label: locales.Kind(cx), Control: ui.Tabs[string]{Label: locales.Kind(cx), Variant: ui.TabsSegmented, Equal: true, Options: kinds, Value: f.kind.Get, TestID: "form-kind", OnChange: func(kind string) {
			// A port nobody chose follows the kind.
			if f.port.GetUntracked() == strconv.Itoa(Kind(f.kind.GetUntracked()).Port()) {
				f.port.Set(strconv.Itoa(Kind(kind).Port()))
			}
			f.kind.Set(kind)
		}}},
		kit.Field{Label: locales.Reach(cx), Control: ui.Tabs[string]{Label: locales.Reach(cx), Variant: ui.TabsSegmented, Equal: true, Options: reaches, Value: f.reach.Get, OnChange: f.reach.Set, TestID: "form-reach"}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch f.reach.Get() {
			case reachVPC:
				return f.serviceField(cx)
			case reachAccess:
				return core.VStack(core.Style{Gap: 14},
					kit.TextField(locales.Hostname(cx), f.host, ui.Input{KeyboardType: core.KeyboardURL, Placeholder: "db.example.com", TestID: "form-host"}),
					kit.TextField(locales.AccessId(cx), f.accessID, ui.Input{TestID: "form-access-id"}),
					kit.TextField(locales.AccessSecret(cx), f.accessSecret, ui.Input{Masked: true, AutoComplete: core.AutoCompleteOff, TestID: "form-access-secret", PlaceholderFunc: func() string {
						switch {
						case f.fresh() || f.old.Origin.AccessClientID == "":
							return ""
						case f.secretNeeded():
							return locales.SecretAgain(cx)
						}
						return stays
					}}))
			}
			return pair(3, kit.TextField(locales.Host(cx), f.host, ui.Input{KeyboardType: core.KeyboardURL, Placeholder: "db.example.com", TestID: "form-host"}), number(cx, locales.Port(cx), f.port, 1, MaxPort, false, "", "form-port"))
		}),
		kit.TextField(locales.Database(cx), f.database, ui.Input{TestID: "form-database"}),
		pair(1, kit.TextField(locales.User(cx), f.user, ui.Input{TestID: "form-user"}), kit.TextField(locales.Password(cx), f.password, ui.Input{Masked: true, AutoComplete: core.AutoCompleteOff, Placeholder: stays, TestID: "form-password"})))
}

func (f *form) cachingAndPool(cx *core.Scope) core.Node {
	return core.VStack(core.Style{Gap: 24},
		group(locales.Caching(cx),
			core.HStack(core.Style{JustifyContent: core.JustifySpaceBetween}, core.Text{Content: locales.CacheQueries(cx), Style: ui.TypeBody}, ui.Switch{Label: locales.CacheQueries(cx), Checked: f.cached.Get, OnChange: f.cached.Set, TestID: "form-cached"}),
			core.Show{When: f.cached.Get, Then: func(cx *core.Scope) core.Node {
				return pair(1, number(cx, locales.MaxAgeSeconds(cx), f.maxAge, 1, int(seconds(MaxAge)), false, "", "form-max-age"), number(cx, locales.StaleSeconds(cx), f.stale, 0, maxStale, false, "", "form-stale"))
			}}),
		group(locales.Pool(cx), number(cx, locales.Limit(cx), f.limit, MinConnections, 0, f.old.ConnectionLimit == 0, locales.PlanDefault(cx), "form-limit")))
}

func (f *form) security(cx *core.Scope) core.Node {
	modes := []ui.Option[string]{}
	for _, m := range []TLSMode{TLSRequire, VerifyCA, VerifyFull} {
		modes = append(modes, ui.Option[string]{Value: string(m), Label: modeText(cx, m), TestID: "mode-" + string(m)})
	}
	// A mode the form does not know stays one of the choices.
	if old := string(f.old.TLS.Mode); !slices.ContainsFunc(modes, func(o ui.Option[string]) bool { return o.Value == old }) {
		modes = append(modes, ui.Option[string]{Value: old, Label: old})
	}
	return group(locales.Security(cx),
		kit.Field{Label: locales.Mode(cx), Control: ui.Select[string]{Options: modes, Value: f.mode.Get, OnChange: f.mode.Set, Label: locales.Mode(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "form-mode"}},
		core.Show{When: func() bool { return TLSMode(f.mode.Get()).NeedsCA() }, Then: func(cx *core.Scope) core.Node { return f.certificate(cx, locales.Ca(cx), f.ca, true, "form-ca") }},
		f.certificate(cx, locales.ClientCertificate(cx), f.clientCert, false, "form-client"))
}

// serviceField chooses one of the account's Workers VPC services that take TCP, as a database does, or takes its ID where the token may not list them.
func (f *form) serviceField(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return f.services.Err() != nil },
		Then: func(cx *core.Scope) core.Node {
			return kit.TextField(locales.Service(cx), f.service, ui.Input{TestID: "form-service-id"})
		},
		Else: func(cx *core.Scope) core.Node {
			label := locales.VpcService(cx)
			options := func() []ui.Option[string] {
				var list []ui.Option[string]
				all, _ := f.services.Get()
				for _, one := range all {
					if one.Kind == vpc.TCP {
						list = append(list, ui.Option[string]{Value: one.ID, Label: one.Name, TestID: "service-" + one.ID})
					}
				}
				if now := f.service.Get(); now != "" && !slices.ContainsFunc(list, func(o ui.Option[string]) bool { return o.Value == now }) {
					list = append(list, ui.Option[string]{Value: now, Label: now})
				}
				return list
			}
			return kit.Field{Label: label, Control: ui.Select[string]{OptionsFunc: options, Value: f.service.Get, OnChange: f.service.Set, Label: label, Style: core.Style{Width: core.Pct(100)}, TestID: "form-service", Disabled: func() bool { return len(options()) == 0 },
				PlaceholderFunc: func() string {
					if len(options()) == 0 && !f.services.Loading() {
						return locales.NoServices(cx)
					}
					return locales.ChooseService(cx)
				}}}
		}}
}

// certificate chooses one of the account's certificates, or takes its ID where the token may not list them, and uploads another.
func (f *form) certificate(cx *core.Scope, label string, s *core.Signal[string], ca bool, testID string) core.Node {
	choice := f.choice(label, s, ca, testID)
	if kit.ReadOnlyKey.Use(cx) {
		return choice
	}
	u := newUpload(cx, f, s, ca, testID+"-upload")
	return core.VStack(core.Style{Gap: 8}, choice,
		ui.Button{Text: locales.Upload(cx), Label: u.title(cx), Icon: lucide.Upload, Variant: ui.ButtonSecondary, Size: ui.SizeSmall, Style: core.Style{AlignSelf: core.AlignStart}, OnPress: func() { u.open.Set(true) }, TestID: testID + "-upload"}, u)
}

func (f *form) choice(label string, s *core.Signal[string], ca bool, testID string) core.Node {
	return core.Show{When: func() bool { return f.certificates.Err() != nil },
		Then: func(cx *core.Scope) core.Node {
			return kit.TextField(label, s, ui.Input{Placeholder: locales.CertificateId(cx), TestID: testID + "-id"})
		},
		Else: func(cx *core.Scope) core.Node {
			options := func() []ui.Option[string] {
				var list []ui.Option[string]
				if !ca {
					list = append(list, ui.Option[string]{Label: locales.NoClientCertificate(cx)})
				}
				all, _ := f.certificates.Get()
				for _, one := range all {
					if one.CA == ca {
						name := one.Name
						if name == "" {
							name = one.ID
						}
						list = append(list, ui.Option[string]{Value: one.ID, Label: name, TestID: testID + "-" + one.ID})
					}
				}
				if now := s.Get(); now != "" && !slices.ContainsFunc(list, func(o ui.Option[string]) bool { return o.Value == now }) {
					list = append(list, ui.Option[string]{Value: now, Label: now})
				}
				return list
			}
			return kit.Field{Label: label, Control: ui.Select[string]{OptionsFunc: options, Value: s.Get, OnChange: s.Set, Label: label, Style: core.Style{Width: core.Pct(100)}, TestID: testID, Disabled: func() bool { return len(options()) == 0 },
				PlaceholderFunc: func() string {
					if len(options()) == 0 && !f.certificates.Loading() {
						return locales.NoCertificates(cx)
					}
					return locales.ChooseCertificate(cx)
				}}}
		}}
}
