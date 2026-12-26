package aisearch

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aisearch/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's AI Search instances, with a page for each: how it is, its items, and a playground. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the instance with this ID, which its namespace and a slash go before outside the "default" one, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the instances without an ID, else one of them.
type route struct{ instance Instance }

// page is what the view's pages share.
type page struct {
	View
	cx         *core.Scope
	client     *Client
	nav        *base.Nav[route]
	namespaces *core.Resource[[]Namespace]
	// namespace is the chosen one, see here.
	namespace *core.Signal[string]
	instances *core.Resource[[]Instance]
	confirm   *kit.Confirm
	// playgrounds outlive their pages, so that looking at another instance loses no answers.
	playgrounds map[Ref]*playground
}

func (v View) build(cx *core.Scope) core.Node {
	at, namespace := kit.Arrive(cx, v.Item), DefaultNamespace
	if n, _, ok := strings.Cut(at.Item, "/"); ok {
		namespace = n
	}
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), namespace: core.NewSignal(cx, namespace), confirm: kit.NewConfirm(cx), playgrounds: map[Ref]*playground{}}
	words := locales.For(cx)
	p.namespaces = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Namespace, error) {
		return p.client.Namespaces(ctx, v.AccountID)
	})
	p.instances = kit.NewResource(cx, v.Session, v.AccountID, func() (string, bool) { return p.here(), true }, func(ctx context.Context, namespace string, _ core.ResourceInfo) ([]Instance, error) {
		list, err := p.client.Instances(ctx, v.AccountID, namespace)
		return list, explained(words, err)
	})
	kit.Hold(cx, func() bool {
		for _, g := range p.playgrounds {
			if len(g.runs.GetUntracked()) > 0 {
				return true
			}
		}
		return false
	})
	kit.Follow(cx, at, p.nav, func() ([]route, bool, error) {
		_, known := p.namespaces.Get()
		list, ready, err := kit.Listed(p.instances, func(i Instance) route { return route{i} })()
		return list, ready && known, err
	}, func(r route) kit.Item { return kit.Item{ID: r.instance.key(), Name: r.instance.ID} })
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		if r.instance.ID == "" {
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.list(cx)
		}
		return p.instancePage(cx, r.instance)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.confirm}}
}

// key is what View.Item takes for the instance.
func (r Ref) key() string {
	if r.Namespace == "" || r.Namespace == DefaultNamespace {
		return r.ID
	}
	return r.Namespace + "/" + r.ID
}

// here is the namespace whose instances show: the chosen one, unless it is gone.
func (p *page) here() string {
	chosen := p.namespace.Get()
	if list, known := p.namespaces.Get(); known && !slices.ContainsFunc(list, func(n Namespace) bool { return n.Name == chosen }) {
		return DefaultNamespace
	}
	return chosen
}

func (p *page) open(i Instance) { p.nav.Push(route{i}) }

// list is the first page, of a namespace's instances.
func (p *page) list(cx *core.Scope) base.NavPage {
	query, creating := core.NewSignal(cx, ""), core.NewSignal(cx, false)
	several := func() bool { list, _ := p.namespaces.Get(); return len(list) > 1 }
	body := core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, query, locales.Filter(cx)), core.Show{When: several, Then: func(cx *core.Scope) core.Node {
			return ui.Select[string]{Label: locales.Namespace(cx), Value: p.here, OnChange: p.namespace.Set, TestID: "namespace", Style: core.Style{MaxWidth: core.Pt(180), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, OptionsFunc: func() []ui.Option[string] {
				list, _ := p.namespaces.Get()
				options := make([]ui.Option[string], len(list))
				for i, n := range list {
					options[i] = ui.Option[string]{Value: n.Name, Label: n.Name, TestID: "namespace-" + n.Name}
				}
				return options
			}}
		}}),
		kit.Trouble(cx, p.namespaces.Err, p.namespaces.Refetch),
		kit.Async[[]Instance]{Resource: p.instances, IsEmpty: func(l []Instance) bool { return len(l) == 0 }, Empty: kit.Blank{Icon: lucide.TextSearch, Title: locales.None(cx), TestID: "no-instances"},
			Then: func(cx *core.Scope, get func() []Instance) core.Node {
				shown := func() []Instance {
					q := query.Get()
					return slices.DeleteFunc(slices.Clone(get()), func(i Instance) bool { return !kit.Matches(q, i.ID, i.Source, typeName(cx, i.Type)) })
				}
				return p.table(cx, shown)
			}},
	)
	return kit.Page{Title: locales.Title(cx), TestID: "aisearch", Body: core.Group{body, p.createForm(cx, creating)}, Actions: []core.Node{
		kit.Refresh(cx, func() bool { return p.namespaces.Loading() || p.instances.Loading() }, func() {
			p.namespaces.Refetch()
			p.instances.Refetch()
		}),
		kit.DashboardMenu(cx, kit.DashAISearch.In(p.AccountID)),
		kit.New(ui.Button{Text: locales.Create(cx), Icon: lucide.Plus, TestID: "create", OnPress: func() { creating.Set(true) }}),
	}}.Screen(cx)
}

func (p *page) table(cx *core.Scope, rows func() []Instance) core.Node {
	return kit.Table[Instance]{TestID: "instance", Label: locales.Title(cx), Rows: rows, Key: func(i Instance) string { return i.ID }, OnOpen: p.open,
		Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
		Columns: []kit.Column[Instance]{
			{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(i Instance) string { return i.ID }), Text: func(i Instance) string { return i.ID }},
			{Title: locales.Content(cx), Flex: 3, Text: func(i Instance) string {
				if i.Source == "" {
					return typeName(cx, i.Type)
				}
				return locales.SourceOf(cx, typeName(cx, i.Type), i.Source)
			}},
			{Title: locales.State(cx), Width: 96, Trailing: true, Text: func(i Instance) string { return stateText(cx, i) }},
			{Title: locales.Created(cx), Width: 104, Wide: true, Text: func(i Instance) string { return kit.Ago(cx, i.Created) }},
		}}
}

// typeName is what an instance indexes, or as the API has it when newer than this package.
func typeName(cx *core.Scope, t string) string {
	switch t {
	case R2:
		return locales.Bucket(cx)
	case Website:
		return locales.Website(cx)
	case D1:
		return locales.Database(cx)
	case "":
		return locales.Uploads(cx)
	}
	return t
}

// stateText is how an instance is. The API lists no values for its status, so one not seen yet shows as it came.
func stateText(cx *core.Scope, i Instance) string {
	switch {
	case i.Off:
		return locales.Off(cx)
	case i.Paused:
		return locales.Paused(cx)
	case i.Status == "ready":
		return locales.Ready(cx)
	}
	return i.Status
}

// explained is err in the user's language when it is a refusal of AI Search's own: their messages are identifiers, and their statuses mean something else in the rest of the API.
func explained(words locales.Messages, err error) error {
	text := ""
	switch codeOf(err) {
	case codeNotFound:
		text = words.InstanceGone()
	case codeNoNamespace:
		text = words.NamespaceGone()
	case codeModel:
		text = words.BadModel()
	case codeToken:
		text = words.NoToken()
	case codeFull:
		text = words.Full()
	case codeCooldown:
		text = words.TooSoon()
	case codeTaken:
		text = words.NameTaken()
	case codeNotOwned, codeDiscover, codeSitemapZone:
		text = words.NotOwned()
	case codeDomain, codeLocation:
		text = words.BadAddress()
	case codeNoSitemap:
		text = words.NoSitemap()
	case codeNoRobots:
		text = words.NoRobots()
	case codeRobots:
		text = words.RobotsForbid()
	case codeSitemap:
		text = words.SitemapForbidden()
	case codeNoSource:
		text = words.NoSource()
	default:
		return err
	}
	return errors.New(text)
}

// address is a website's address as it is typed, https:// in front of it when it has no scheme, and empty when it is none.
func address(text string) string {
	text = strings.TrimSpace(text)
	if !strings.Contains(text, "://") {
		text = "https://" + text
	}
	u, err := url.Parse(text)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || strings.ContainsAny(u.Host, " ") || !strings.Contains(strings.Trim(u.Hostname(), "."), ".") {
		return ""
	}
	return u.String()
}

var (
	full    = core.Style{Width: core.Pct(100)}
	caption = ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})
)

// createForm asks for a new instance, and opens it once made.
func (p *page) createForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	name, kind, site, discovery := core.NewSignal(cx, ""), core.NewSignal(cx, R2), core.NewSignal(cx, ""), core.NewSignal(cx, Sitemap)
	// bucket is one of the list's; typed names one where the list cannot be read, as with a token that may not.
	bucket, typed := core.NewSignal(cx, r2.Ref{}), core.NewSignal(cx, "")
	core.Watch(cx, open.Get, func(bool) {
		name.Set("")
		kind.Set(R2)
		site.Set("")
		discovery.Set(Sitemap)
		bucket.Set(r2.Ref{})
		typed.Set("")
	})
	fromBucket := func() (struct{}, bool) { return struct{}{}, open.Get() && kind.Get() == R2 }
	buckets := core.NewResource(cx, fromBucket, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]r2.Bucket, error) {
		return r2.NewClient(p.Session).Buckets(ctx, p.AccountID)
	})
	token := core.NewResource(cx, fromBucket, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (bool, error) {
		return p.client.HasToken(ctx, p.AccountID)
	})
	unread := func() bool { return buckets.Err() != nil }
	source := func() Instance {
		if kind.Get() == Website {
			return Instance{Type: Website, Source: address(site.Get()), Discovery: discovery.Get()}
		}
		if unread() {
			return Instance{Type: R2, Source: strings.TrimSpace(typed.Get())}
		}
		return Instance{Type: R2, Source: bucket.Get().Name, Jurisdiction: bucket.Get().Jurisdiction}
	}
	id := func() string { return strings.TrimSpace(name.Get()) }
	discoveries := []ui.Option[string]{{Value: Sitemap, Label: locales.Sitemap(cx), TestID: "discovery-sitemap"}, {Value: Discover, Label: locales.Links(cx), TestID: "discovery-links"}}
	called := kit.TextField(locales.Name(cx), name, ui.Input{AutoFocus: true, Invalid: func() bool { return id() != "" && !ValidID(id()) }, TestID: "instance-name"})
	called.Rule = locales.NameRule(cx)
	var made Instance
	return kit.Form{Open: open, Title: locales.Create(cx), Action: locales.Create(cx), TestID: "instance-form", Reload: p.instances.Refetch,
		Valid: func() bool { return ValidID(id()) && source().Source != "" },
		Submit: func() func(ctx context.Context) error {
			i := core.Untracked(cx, func() Instance {
				i := source()
				i.Ref = Ref{p.here(), id()}
				return i
			})
			words := locales.For(cx)
			return func(ctx context.Context) (err error) {
				made, err = p.client.Create(ctx, p.AccountID, i)
				return explained(words, err)
			}
		},
		Done: func() {
			kit.Notify(p.cx, locales.InstanceCreated(p.cx))
			p.instances.Refetch()
			p.open(made)
		},
		Fields: []core.Node{core.VStack(core.Style{Gap: 14},
			called,
			ui.Tabs[string]{Variant: ui.TabsSegmented, Equal: true, Label: locales.Content(cx), Value: kind.Get, OnChange: kind.Set, TestID: "source", Options: []ui.Option[string]{
				{Value: R2, Label: locales.Bucket(cx), TestID: "source-r2"}, {Value: Website, Label: locales.Website(cx), TestID: "source-website"}}},
			core.Show{When: func() bool { return kind.Get() == Website }, Then: func(cx *core.Scope) core.Node {
				return core.VStack(core.Style{Gap: 14},
					kit.TextField(locales.Address(cx), site, ui.Input{Placeholder: "https://example.com", KeyboardType: core.KeyboardURL, TestID: "website"}),
					kit.Field{Label: locales.Pages(cx), Control: ui.Select[string]{Options: discoveries, Value: discovery.Get, OnChange: discovery.Set, Label: locales.Pages(cx), Style: full, TestID: "discovery"}},
					core.Text{Content: locales.WebsiteNote(cx), Style: caption})
			}, Else: func(cx *core.Scope) core.Node {
				return core.VStack(core.Style{Gap: 14},
					core.Show{When: unread, Then: func(cx *core.Scope) core.Node {
						return kit.TextField(locales.Bucket(cx), typed, ui.Input{TestID: "bucket-name"})
					}, Else: func(cx *core.Scope) core.Node {
						return kit.Field{Label: locales.Bucket(cx), Control: ui.Select[r2.Ref]{Value: bucket.Get, OnChange: bucket.Set, Label: locales.Bucket(cx), Placeholder: locales.ChooseBucket(cx), Searchable: true, SearchPlaceholder: locales.Bucket(cx), Style: full, TestID: "bucket", OptionsFunc: func() []ui.Option[r2.Ref] {
							list, _ := buckets.Get()
							options := make([]ui.Option[r2.Ref], len(list))
							for i, b := range list {
								label := b.Name
								if b.Jurisdiction != "" {
									label += " · " + b.Jurisdiction
								}
								options[i] = ui.Option[r2.Ref]{Value: b.Ref, Label: label, TestID: "bucket-" + b.Name}
							}
							return options
						}}}
					}},
					core.Show{When: func() bool { has, known := token.Get(); return known && token.Err() == nil && !has }, Then: func(cx *core.Scope) core.Node {
						return core.Text{Content: locales.NoToken(cx), Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: "no-token"}
					}})
			}},
		)}}
}
