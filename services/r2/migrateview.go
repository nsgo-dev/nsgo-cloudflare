package r2

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2/locales"
)

// followEvery is how often a page asks how far a running migration is.
const followEvery = 5 * time.Second

func providerName(cx *core.Scope, p Provider) string {
	switch p {
	case AWS:
		return "Amazon S3"
	case GCS:
		return "Google Cloud Storage"
	case Azure:
		return "Azure Blob Storage"
	case S3:
		return locales.S3Compatible(cx)
	case R2:
		return "Cloudflare R2"
	}
	return string(p)
}

// place is what a source is called: its bucket and the folder in it.
func (s Source) place() string {
	at := s.Bucket
	if at == "" {
		at = s.Endpoint
	}
	if s.Prefix != "" {
		at += Delimiter + s.Prefix
	}
	return at
}

func migrationStatus(cx *core.Scope, status string) (string, ui.BadgeVariant) {
	switch status {
	case MigrationRunning:
		return locales.Running(cx), ui.BadgeAccent
	case MigrationPaused:
		return locales.Paused(cx), ui.BadgeWarn
	case MigrationAborted:
		return locales.Aborted(cx), ui.BadgeNeutral
	case MigrationCompleted:
		return locales.Completed(cx), ui.BadgeSuccess
	}
	return status, ui.BadgeNeutral
}

// migrationsPage lists the account's migrations to R2.
func (v *view) migrationsPage(cx *core.Scope) base.NavPage {
	open := core.NewSignal(cx, false)
	list := kit.NewResource(cx, v.Session, v.AccountID, func() (int, bool) { return v.migrations.Get(), true }, func(ctx context.Context, _ int, _ core.ResourceInfo) ([]Migration, error) {
		return v.client.Migrations(ctx, v.AccountID)
	})
	table := kit.Async[[]Migration]{Resource: list, IsEmpty: func(l []Migration) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.FolderInput, Title: locales.NoMigrations(cx), TestID: "no-migrations"},
		Then: func(cx *core.Scope, get func() []Migration) core.Node {
			return kit.Table[Migration]{TestID: "migration", Label: locales.Migrations(cx), Rows: get, Key: func(m Migration) string { return m.ID }, OnOpen: func(m Migration) { v.nav.Push(route{Page: pageMigration, Migration: m}) },
				Columns: []kit.Column[Migration]{
					{Title: locales.From(cx), Flex: 3, Compare: kit.ByText(func(m Migration) string { return m.From.place() }), Text: func(m Migration) string { return m.From.place() }},
					{Title: locales.Into(cx), Flex: 2, Compare: kit.ByText(func(m Migration) string { return refText(cx, m.Into) }), Text: func(m Migration) string { return refText(cx, m.Into) }},
					{Title: locales.Status(cx), Width: 110, Text: func(m Migration) string { text, _ := migrationStatus(cx, m.Status); return text }, Cell: func(cx *core.Scope, row func() Migration) core.Node {
						return migrationBadge(cx, func() string { return row().Status }, "")
					}},
					{Title: locales.Created(cx), Width: 110, Trailing: true, Compare: kit.ByTime(func(m Migration) time.Time { return m.Created }), Text: func(m Migration) string { return kit.Ago(cx, m.Created) }},
				}}
		}}
	// Beside the whole words a phone cuts the page's own name.
	text := func() string {
		if cx.Env().Window().Width < kit.CompactWidth {
			return locales.Make(cx)
		}
		return locales.NewMigration(cx)
	}
	return kit.Page{Title: locales.Migrations(cx), Back: v.back, TestID: "migrations", Body: core.Group{table, v.migrationForm(cx, open)},
		Actions: []core.Node{kit.Refresh(cx, list.Loading, list.Refetch), kit.DashboardMenu(cx, kit.DashMigrations.In(v.AccountID)),
			kit.New(ui.Button{TextFunc: text, Label: locales.NewMigration(cx), Icon: lucide.Plus, OnPress: func() { open.Set(true) }, TestID: "add-migration"})}}.Screen(cx)
}

func migrationBadge(cx *core.Scope, status func() string, testID string) core.Node {
	// In a view of its own the badge stands in the middle of its row, which it does not by itself.
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TestID: testID, TextFunc: func() string { text, _ := migrationStatus(cx, status()); return text }, VariantFunc: func() ui.BadgeVariant { _, variant := migrationStatus(cx, status()); return variant }}}}
}

// migrationPage shows how far a migration is, and follows it while it runs and the page is on top.
func (v *view) migrationPage(cx *core.Scope, known Migration, top func() bool) base.NavPage {
	about := core.NewResourceWithValue(cx, known, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Migration, error) {
		return v.client.Migration(ctx, v.AccountID, known.ID)
	})
	progress := resource(cx, func(ctx context.Context) (Progress, error) { return v.client.Progress(ctx, v.AccountID, known.ID) })
	status := core.NewMemo(cx, func() string {
		if p, ok := progress.Get(); ok && p.Status != "" {
			return p.Status
		}
		m, _ := about.Get()
		return m.Status
	})
	reload := func() {
		about.Refetch()
		progress.Refetch()
	}
	following, task, confirm := kit.NewTask(cx), kit.NewTask(cx), kit.NewConfirm(cx)
	cx.Effect(func() {
		if status.Get() != MigrationRunning || progress.Loading() || progress.Err() != nil || following.Busy() || !top() || cx.Env().Lifecycle() == core.LifecycleBackground {
			return
		}
		stop := cx.AfterFunc(followEvery, func() {
			var now Progress
			following.RunQuiet(func(ctx context.Context) (err error) {
				now, err = v.client.Progress(ctx, v.AccountID, known.ID)
				return err
			}, func() { progress.Mutate(now) })
		})
		cx.Cleanup(func() { stop() })
	})
	core.Watch(cx, status.Get, func(string) {
		// Its end has a time.
		about.Refetch()
		bump(v.migrations)
	})

	change := func(send func(ctx context.Context, accountID, id string) error) {
		following.Stop()
		task.Run(func(ctx context.Context) error { return send(ctx, v.AccountID, known.ID) }, progress.Refetch)
	}
	is := func(states ...string) func() bool {
		return func() bool { return !task.Busy() && slices.Contains(states, status.Get()) }
	}
	actions := []core.Node{kit.Refresh(cx, func() bool { return about.Loading() || progress.Loading() }, reload)}
	menu := []kit.Choice{{When: func() bool { return true }, Item: kit.InDashboard(cx, kit.DashMigrations.In(v.AccountID))}}
	if !kit.ReadOnlyKey.Use(cx) {
		menu = append(menu,
			kit.Choice{When: is(MigrationRunning), Item: ui.MenuItem{Text: locales.Pause(cx), Icon: lucide.Pause, TestID: "pause", OnSelect: func() { change(v.client.PauseMigration) }}},
			kit.Choice{When: is(MigrationPaused), Item: ui.MenuItem{Text: locales.Resume(cx), Icon: lucide.Play, TestID: "resume", OnSelect: func() { change(v.client.ResumeMigration) }}},
			kit.Choice{When: is(MigrationRunning, MigrationPaused), Item: ui.MenuItem{Text: locales.Abort(cx), Icon: lucide.CircleStop, Variant: ui.MenuItemDanger, TestID: "abort", OnSelect: func() {
				confirm.Ask(locales.AbortTitle(cx), locales.AbortText(cx), locales.AbortAction(cx), func(ctx context.Context) error { return v.client.AbortMigration(ctx, v.AccountID, known.ID) }, progress.Refetch)
			}}})
	}
	actions = append(actions, kit.MoreWhile(locales.MoreFor(cx, known.From.place()), menu...))

	count := func(title, testID string, get func(Progress) int64, of func() Progress) core.Node {
		return ui.FormRow{Title: title, TestID: testID, Value: func() string { return kit.Count(cx, float64(get(of()))) }}
	}
	body := kit.Async[Migration]{Resource: about, Then: func(cx *core.Scope, get func() Migration) core.Node {
		return kit.Scroll(
			ui.FormSection{TestID: "progress", Children: []core.Node{
				ui.FormRow{Title: locales.Status(cx), Control: migrationBadge(cx, status.Get, "migration-status")},
				rows(cx, progress, func(cx *core.Scope, now func() Progress) core.Node {
					return core.Group{
						core.Show{When: func() bool { return now().Objects > 0 }, Then: func(cx *core.Scope) core.Node {
							return core.VStack(core.Style{Padding: core.Symmetric(10, 12)}, ui.Progress{Label: locales.Progress(cx), TestID: "progress-bar", Value: func() float32 {
								p := now()
								return min(float32(p.Done())*100/float32(max(p.Objects, 1)), 100)
							}})
						}},
						count(locales.Objects(cx), "count-objects", func(p Progress) int64 { return p.Objects }, now),
						count(locales.CopiedObjects(cx), "count-copied", func(p Progress) int64 { return p.Copied }, now),
						count(locales.Skipped(cx), "count-skipped", func(p Progress) int64 { return p.Skipped }, now),
						count(locales.FailedObjects(cx), "count-failed", func(p Progress) int64 { return p.Failed }, now),
					}
				}),
			}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				m := get()
				row := func(title, value, testID string) core.Node {
					if value == "" {
						return nil
					}
					return ui.FormRow{Title: title, Value: func() string { return value }, TestID: testID}
				}
				over := locales.SkipExisting(cx)
				if m.Overwrite {
					over = locales.Replace(cx)
				}
				return core.Group{
					ui.FormSection{Title: locales.From(cx), TestID: "source", Children: present(append(sourceRows(cx, m.From), row(locales.KeyStarts(cx), m.From.Prefix, "source-prefix")))},
					ui.FormSection{Title: locales.Into(cx), TestID: "target", Children: present([]core.Node{
						row(locales.Bucket(cx), refText(cx, m.Into), "target-bucket"),
						row(locales.Existing(cx), over, "existing"),
						row(locales.Created(cx), kit.Time(cx, m.Created), "started"),
						row(locales.Finished(cx), kit.Time(cx, m.Finished), "finished")})},
				}
			}))
	}}
	return kit.Page{Title: known.From.place(), Back: v.back, TestID: "migration-page", Body: core.Group{body, confirm}, Actions: actions}.Screen(cx)
}

// present leaves out the rows that have nothing to say.
func present(rows []core.Node) []core.Node {
	return slices.DeleteFunc(rows, func(n core.Node) bool { return n == nil })
}

// sourceRows say where objects come from.
func sourceRows(cx *core.Scope, s Source) []core.Node {
	list := []core.Node{ui.FormRow{Title: locales.Provider(cx), Value: func() string { return providerName(cx, s.Provider) }, TestID: "source-provider"}}
	if s.Bucket != "" {
		name := s.Bucket
		if s.Provider == R2 {
			name = refText(cx, Ref{Name: s.Bucket, Jurisdiction: s.Jurisdiction})
		}
		list = append(list, ui.FormRow{Title: bucketWord(cx, s.Provider), Value: func() string { return name }, TestID: "source-bucket"})
	}
	if s.Region != "" {
		list = append(list, ui.FormRow{Title: locales.Region(cx), Value: func() string { return s.Region }, TestID: "source-region"})
	}
	if s.Endpoint != "" {
		list = append(list, longRow(cx, locales.Endpoint(cx), s.Endpoint, "source-endpoint"))
	}
	return list
}

// bucketWord is what a store calls its buckets.
func bucketWord(cx *core.Scope, p Provider) string {
	if p == Azure {
		return locales.Container(cx)
	}
	return locales.Bucket(cx)
}

// sourceFields are the fields of another store and of the key it is read with, whose secrets go when the form closes.
type sourceFields struct {
	view      *view
	providers []Provider
	// sippy has the fields as Sippy asks for them.
	sippy                                              bool
	provider                                           *core.Signal[Provider]
	bucket                                             *core.Signal[Ref]
	name, endpoint, region, prefix                     *core.Signal[string]
	keyID, secret, serviceAccount, account, accountKey *core.Signal[string]
}

func newSourceFields(cx *core.Scope, v *view, sippy bool) *sourceFields {
	text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
	f := &sourceFields{view: v, providers: MigrationProviders, sippy: sippy, provider: core.NewSignal(cx, AWS), bucket: core.NewSignal(cx, Ref{}), name: text(), endpoint: text(), region: text(), prefix: text(),
		keyID: text(), secret: text(), serviceAccount: text(), account: text(), accountKey: text()}
	if sippy {
		f.providers = SippyProviders
	}
	return f
}

// fill puts the source into the fields, and nothing into those of its key.
func (f *sourceFields) fill(s Source) {
	if slices.Contains(f.providers, s.Provider) {
		f.provider.Set(s.Provider)
	} else {
		f.provider.Set(AWS)
	}
	f.bucket.Set(Ref{})
	f.name.Set(s.Bucket)
	f.endpoint.Set(s.Endpoint)
	f.region.Set(s.Region)
	f.prefix.Set(s.Prefix)
	for _, one := range []*core.Signal[string]{f.keyID, f.secret, f.serviceAccount, f.account, f.accountKey} {
		one.Set("")
	}
}

// filled is what the fields say, and whether that is enough.
func (f *sourceFields) filled() (Source, SourceKey, bool) {
	get := func(s *core.Signal[string]) string { return strings.TrimSpace(s.Get()) }
	s := Source{Provider: f.provider.Get(), Bucket: get(f.name)}
	if !f.sippy {
		s.Prefix = get(f.prefix)
	}
	key := SourceKey{S3Key: S3Key{ID: get(f.keyID), Secret: get(f.secret)}}
	pair := key.ID != "" && key.Secret != ""
	switch s.Provider {
	case AWS:
		s.Region = get(f.region)
		return s, key, s.Bucket != "" && pair && (s.Region != "" || !f.sippy)
	case GCS:
		key, err := ServiceAccount(f.serviceAccount.Get())
		return s, key, s.Bucket != "" && err == nil
	case Azure:
		key = SourceKey{Account: get(f.account), AccountKey: get(f.accountKey)}
		return s, key, s.Bucket != "" && key.Account != "" && key.AccountKey != ""
	case S3:
		s.Endpoint = get(f.endpoint)
		if f.sippy {
			s.Bucket = ""
			return s, key, ValidEndpoint(s.Endpoint) && pair
		}
		s.Region = get(f.region)
		return s, key, ValidEndpoint(s.Endpoint) && s.Bucket != "" && pair
	}
	from := f.bucket.Get()
	s.Bucket, s.Jurisdiction = from.Name, from.Jurisdiction
	return s, key, s.Bucket != "" && pair
}

var fullWidth = core.Style{Width: core.Pct(100)}

func (f *sourceFields) fields(cx *core.Scope) []core.Node {
	options := make([]ui.Option[Provider], len(f.providers))
	for i, p := range f.providers {
		options[i] = ui.Option[Provider]{Value: p, Label: providerName(cx, p), TestID: "provider-" + string(p)}
	}
	return []core.Node{
		kit.Field{Label: locales.Provider(cx), Control: ui.Select[Provider]{Label: locales.Provider(cx), Options: options, Value: f.provider.Get, OnChange: f.provider.Set, Style: fullWidth, TestID: "from-provider"}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			provider := f.provider.Get()
			endpoint := kit.TextField(locales.Endpoint(cx), f.endpoint, ui.Input{Placeholder: "https://s3.example.com", KeyboardType: core.KeyboardURL, TestID: "from-endpoint", Invalid: func() bool { return f.endpoint.Get() != "" && !ValidEndpoint(f.endpoint.Get()) }})
			endpoint.Rule = locales.EndpointRule(cx)
			region := kit.TextField(locales.Region(cx), f.region, ui.Input{Placeholder: "us-east-1", TestID: "from-region"})
			bucket := kit.TextField(bucketWord(cx, provider), f.name, ui.Input{TestID: "from-bucket"})
			prefix := core.Group{}
			if !f.sippy {
				prefix = core.Group{kit.TextField(locales.KeyStarts(cx), f.prefix, ui.Input{Placeholder: "images/", TestID: "from-prefix"})}
				region.Control = optional(cx, region.Control)
			}
			pair := core.Group{
				kit.TextField(locales.AccessKeyId(cx), f.keyID, ui.Input{TestID: "from-key-id"}),
				kit.TextField(locales.SecretAccessKey(cx), f.secret, ui.Input{Masked: true, AutoComplete: core.AutoCompleteOff, TestID: "from-secret"}),
			}
			gap := core.Style{Gap: 14}
			switch provider {
			case GCS:
				return core.VStack(gap, bucket, prefix, f.googleKey(cx))
			case Azure:
				return core.VStack(gap, bucket, kit.TextField(locales.StorageAccount(cx), f.account, ui.Input{TestID: "from-account"}),
					kit.TextField(locales.AccountKey(cx), f.accountKey, ui.Input{Masked: true, AutoComplete: core.AutoCompleteOff, TestID: "from-account-key"}))
			case S3:
				if f.sippy {
					address := kit.TextField(locales.BucketUrl(cx), f.endpoint, ui.Input{Placeholder: "https://bucket.s3.example.com", KeyboardType: core.KeyboardURL, TestID: "from-endpoint", Invalid: endpoint.Invalid})
					address.Rule = locales.EndpointRule(cx)
					return core.VStack(gap, address, pair)
				}
				return core.VStack(gap, endpoint, bucket, region, prefix, pair)
			case R2:
				return core.VStack(gap, f.view.bucketField(cx, f.bucket, "from-bucket"), prefix, pair)
			}
			return core.VStack(gap, bucket, region, prefix, pair)
		}),
	}
}

// optional says in an empty field that it may stay so.
func optional(cx *core.Scope, control core.Node) core.Node {
	in, ok := control.(ui.Input)
	if !ok {
		return control
	}
	in.Placeholder = locales.Optional(cx)
	return in
}

// googleKey takes the file Google Cloud makes for a service account's key.
func (f *sourceFields) googleKey(cx *core.Scope) core.Node {
	bad := func() bool {
		_, err := ServiceAccount(f.serviceAccount.Get())
		return strings.TrimSpace(f.serviceAccount.Get()) != "" && err != nil
	}
	field := kit.TextField(locales.ServiceAccount(cx), f.serviceAccount, ui.Input{Multiline: true, AutoComplete: core.AutoCompleteOff, Placeholder: "{\"type\": \"service_account\", …}", Invalid: bad, TestID: "from-service-account",
		Style: core.Style{MinHeight: core.Pt(84), MaxHeight: core.Pt(140), FontFamily: ui.Mono, FontSize: 12}})
	field.Rule = locales.ServiceAccountRule(cx)
	return core.VStack(core.Style{Gap: 6}, field,
		ui.Button{Text: locales.ChooseFile(cx), Variant: ui.ButtonSecondary, Size: ui.SizeSmall, Style: core.Style{AlignSelf: core.AlignStart}, TestID: "from-service-account-file", OnPress: func() {
			cx.PickFiles(core.PickFilesOptions{Types: []string{".json"}, TypesName: "JSON"}, func(files []core.File, err error) {
				if err == nil && len(files) > 0 {
					var text string
					if text, err = readKeyFile(files[0]); err == nil {
						f.serviceAccount.Set(text)
					}
				}
				kit.Fail(cx, err)
			})
		}})
}

// maxKeyFile is the most of a picked file that is read: Google's have about 2 KB.
const maxKeyFile = 64 << 10

func readKeyFile(file core.File) (string, error) {
	r, err := file.Open()
	if err != nil {
		return "", err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, maxKeyFile))
	return strings.ToValidUTF8(string(data), ""), err
}

// bucketField picks one of the account's buckets.
func (v *view) bucketField(cx *core.Scope, bucket *core.Signal[Ref], testID string) core.Node {
	options := func() []ui.Option[Ref] {
		all, _ := v.buckets.Get()
		list := make([]ui.Option[Ref], len(all))
		for i, b := range all {
			list[i] = ui.Option[Ref]{Value: b.Ref, Label: refText(cx, b.Ref), TestID: testID + "-" + b.Name}
		}
		return list
	}
	return kit.Field{Label: locales.Bucket(cx), Control: ui.Select[Ref]{Label: locales.Bucket(cx), OptionsFunc: options, Value: bucket.Get, OnChange: bucket.Set, Searchable: true, Style: fullWidth, TestID: testID, Disabled: func() bool { return len(options()) == 0 }, Placeholder: locales.ChooseBucket(cx)}}
}

// keyFields are those of the key that Cloudflare writes to a bucket with, which starts as the last one the user typed for R2.
func (v *view) keyFields(cx *core.Scope) (fields []core.Node, fill func(typed bool), get func() (S3Key, bool)) {
	id, secret := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	pair := func() S3Key { return S3Key{ID: strings.TrimSpace(id.Get()), Secret: strings.TrimSpace(secret.Get())} }
	field := func(label, rule string, value *core.Signal[string], bad func() bool, in ui.Input) core.Node {
		in.Invalid = func() bool { return value.Get() != "" && bad() }
		f := kit.TextField(label, value, in)
		f.Rule = rule
		return f
	}
	badID, badSecret := func() bool { return !isHex(pair().ID, 32) }, func() bool { return !isHex(pair().Secret, 64) }
	return []core.Node{
		field(locales.AccessKeyId(cx), locales.AccessKeyIdRule(cx), id, badID, ui.Input{TestID: "target-key-id"}),
		field(locales.SecretAccessKey(cx), locales.SecretAccessKeyRule(cx), secret, badSecret, ui.Input{Masked: true, AutoComplete: core.AutoCompleteOff, TestID: "target-secret"}),
	}, func(typed bool) {
		if !typed {
			id.Set("")
			secret.Set("")
			return
		}
		id.Set(v.s3.ID)
		secret.Set(v.s3.Secret)
	}, func() (S3Key, bool) { return pair(), !badID() && !badSecret() }
}

// heading parts a form's fields, with above more room over it. It is smaller than the dialog's title, which the first one stands right under.
func heading(text string, above core.Points) core.Node {
	return core.Text{Content: text, Role: core.RoleHeader, Style: ui.TypeLabel.Merge(core.Style{Margin: core.Edges{Top: above}})}
}

// migrationForm starts a migration.
func (v *view) migrationForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	from := newSourceFields(cx, v, false)
	into, overwrite := core.NewSignal(cx, Ref{}), core.NewSignal(cx, false)
	keys, fill, key := v.keyFields(cx)
	core.Watch(cx, open.Get, func(o bool) {
		from.fill(Source{Provider: AWS})
		fill(o)
		if o {
			into.Set(Ref{})
			overwrite.Set(false)
		}
	})
	var made Migration
	var with S3Key
	return kit.Form{Open: open, Title: locales.NewMigration(cx), Action: locales.StartMigration(cx), TestID: "migration-form", Reload: func() { bump(v.migrations) },
		Unsaved: func() bool {
			return from.name.Get()+from.endpoint.Get()+from.keyID.Get()+from.serviceAccount.Get() != ""
		},
		Valid: func() bool {
			source, _, whole := from.filled()
			_, writes := key()
			target := into.Get()
			// A bucket copied onto itself.
			same := source.Provider == R2 && target == Ref{Name: source.Bucket, Jurisdiction: source.Jurisdiction}
			return whole && writes && target != Ref{} && !same
		},
		Submit: func() func(ctx context.Context) error {
			var reads SourceKey
			cx.Untrack(func() {
				made = Migration{Into: into.Get(), Overwrite: overwrite.Get(), Status: MigrationRunning, Created: time.Now()}
				made.From, reads, _ = from.filled()
				with, _ = key()
			})
			explained := unreadable(cx)
			return func(ctx context.Context) (err error) {
				made.ID, err = v.client.Migrate(ctx, v.AccountID, made, reads, with)
				return explained(err)
			}
		},
		Done: func() {
			v.s3 = with
			bump(v.migrations)
			v.nav.Push(route{Page: pageMigration, Migration: made})
		},
		Fields: append(append(append([]core.Node{heading(locales.From(cx), 0)}, from.fields(cx)...),
			heading(locales.Into(cx), 8), v.bucketField(cx, into, "target-bucket")), append(keys,
			ui.Checkbox{Text: locales.Overwrite(cx), Checked: overwrite.Get, OnChange: overwrite.Set, TestID: "overwrite"})...)}
}

// unreadable puts into the user's words which of the two keys does not work.
func unreadable(cx *core.Scope) func(err error) error {
	source, target := locales.SourceRefused(cx), locales.TargetRefused(cx)
	return func(err error) error {
		switch {
		case errors.Is(err, ErrSource):
			return errors.New(source)
		case errors.Is(err, ErrTarget):
			return errors.New(target)
		}
		return err
	}
}

// sippySection has the bucket fetch what it lacks from another store as it is asked for.
func (p *settings) sippySection(cx *core.Scope, sippy *core.Resource[Sippy], change func()) core.Node {
	return ui.FormSection{Title: locales.OnDemand(cx), TestID: "sippy", Children: []core.Node{
		rows(cx, sippy, func(cx *core.Scope, get func() Sippy) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				now := get()
				if !now.On {
					return kit.Row(ui.FormRow{Title: locales.TurnOnSippy(cx), Detail: locales.SippyNote(cx), Variant: ui.FormRowAccent, OnPress: change, TestID: "sippy-on"})
				}
				return append(core.Group(sourceRows(cx, now.Source)),
					ui.FormRow{Title: locales.ChangeSource(cx), Variant: ui.FormRowAccent, OnPress: change, TestID: "sippy-change"},
					ui.FormRow{Title: locales.TurnOff(cx), Label: locales.TurnOffSippy(cx), Variant: ui.FormRowDanger, TestID: "sippy-off", OnPress: func() {
						p.confirm.Ask(locales.SippyOffTitle(p.cx, p.bucket.Name), locales.SippyOffText(p.cx), locales.TurnOff(p.cx), func(ctx context.Context) error { return p.client.TurnOffSippy(ctx, p.AccountID, p.bucket.Ref) }, sippy.Refetch)
					}})
			})
		}),
	}}
}

// sippyForm chooses the store that a bucket fetches from.
func (p *settings) sippyForm(cx *core.Scope, open *core.Signal[bool], sippy *core.Resource[Sippy]) core.Node {
	from := newSourceFields(cx, p.view, true)
	keys, fill, key := p.keyFields(cx)
	core.Watch(cx, open.Get, func(o bool) {
		now, _ := sippy.Get()
		from.fill(now.Source)
		fill(o)
	})
	var with S3Key
	on := core.NewMemo(cx, func() bool { now, _ := sippy.Get(); return now.On })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		action := locales.TurnOn(cx)
		if on.Get() {
			// Only the source changes, which the form calls Save.
			action = ""
		}
		return kit.Form{Open: open, Title: locales.OnDemand(cx), Action: action, TestID: "sippy-form", Reload: sippy.Refetch,
			Unsaved: func() bool { return from.keyID.Get()+from.serviceAccount.Get()+from.accountKey.Get() != "" },
			Valid: func() bool {
				_, _, whole := from.filled()
				_, writes := key()
				return whole && writes
			},
			Submit: func() func(ctx context.Context) error {
				var source Source
				var reads SourceKey
				cx.Untrack(func() {
					source, reads, _ = from.filled()
					with, _ = key()
				})
				return func(ctx context.Context) error {
					return p.client.TurnOnSippy(ctx, p.AccountID, p.bucket.Ref, source, reads, with)
				}
			},
			Done: func() {
				p.s3 = with
				sippy.Refetch()
			},
			Fields: append(append([]core.Node{heading(locales.From(cx), 0)}, from.fields(cx)...), append([]core.Node{heading(locales.Into(cx)+": "+p.bucket.Name, 8)}, keys...)...)}
	})
}
