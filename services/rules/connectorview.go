package rules

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules/locales"
)

// connectorPhase is the phase Cloud Connector rules run in, which its own endpoints alone read and write.
const connectorPhase Phase = "http_cloud_connector"

// providers are what the user chooses from, with the host a bucket has there. That of R2 is a domain of the zone.
var providers = []struct{ id, name, host string }{
	{ProviderR2, "Cloudflare R2", ""},
	{ProviderS3, "Amazon S3", "acme-assets.s3.eu-west-1.amazonaws.com"},
	{ProviderGoogle, "Google Cloud Storage", "acme-assets.storage.googleapis.com"},
	{ProviderAzure, "Azure Blob Storage", "acmeassets.blob.core.windows.net"},
	{ProviderOracle, "Oracle Object Storage", "acme.compat.objectstorage.eu-frankfurt-1.oraclecloud.com"},
}

func providerName(id string) string {
	for _, p := range providers {
		if p.id == id {
			return p.name
		}
	}
	return id
}

// connectorTab is the zone's Cloud Connector rules.
type connectorTab struct {
	*page
	rules *core.Resource[[]ConnectorRule]
	task  *kit.Task
	open  *core.Signal[bool]
	// old is the rule in the form as it was, without an ID when it is new.
	old                                     *core.Signal[ConnectorRule]
	description, expression, provider, host *core.Signal[string]
}

func newConnectorTab(p *page) *connectorTab {
	text := func() *core.Signal[string] { return core.NewSignal(p.cx, "") }
	return &connectorTab{page: p, task: kit.NewTask(p.cx), open: core.NewSignal(p.cx, false), old: core.NewSignal(p.cx, ConnectorRule{}), description: text(), expression: text(), provider: text(), host: text(),
		rules: kit.NewResource(p.cx, p.Session, p.ZoneID, p.when(tabConnector), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]ConnectorRule, error) {
			return p.client.ConnectorRules(ctx, p.ZoneID)
		})}
}

func (t *connectorTab) loading() bool { return t.rules.Loading() }

func (t *connectorTab) refresh() { t.rules.Refetch() }

// edit opens the form on r.
func (t *connectorTab) edit(r ConnectorRule) {
	t.old.Set(r)
	t.description.Set(r.Description)
	t.expression.Set(r.Expression)
	t.provider.Set(r.Provider)
	t.host.Set(r.Host)
	t.open.Set(true)
}

func (t *connectorTab) add() { t.edit(ConnectorRule{Provider: ProviderR2, Enabled: true}) }

func connectorName(r ConnectorRule) string { return cmp.Or(r.Description, r.Host) }

func (t *connectorTab) view(cx *core.Scope) core.Node {
	table := kit.Async[[]ConnectorRule]{Resource: t.rules, IsEmpty: func(l []ConnectorRule) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Cloud, Title: locales.NoRules(cx), TestID: "no-connector-rules"},
		Then: func(cx *core.Scope, get func() []ConnectorRule) core.Node {
			index := func(r ConnectorRule) int {
				return slices.IndexFunc(get(), func(o ConnectorRule) bool { return o.ID == r.ID })
			}
			return kit.Table[ConnectorRule]{TestID: "connector-rule", Label: locales.CloudConnector(cx), Rows: get, Key: func(r ConnectorRule) string { return r.ID }, Name: connectorName, OnOpen: t.edit,
				Acts: func(r ConnectorRule) []kit.Act {
					acts := kit.Acts(t.items(cx, func() ConnectorRule { return r }, get, index)...)
					if !t.task.Busy() {
						acts = append(acts, kit.Switching(cx, r.Enabled, func(on bool) { t.enable(r, on) }))
					}
					return acts
				},
				Columns: []kit.Column[ConnectorRule]{
					{Title: locales.Name(cx), Flex: 2, Text: connectorName},
					{Title: locales.Expression(cx), Flex: 3, Mono: true, Text: func(r ConnectorRule) string { return oneLine(r.Expression) }},
					{Title: locales.Provider(cx), Flex: 2, Wide: true, Text: func(r ConnectorRule) string { return providerName(r.Provider) }},
					{Title: locales.Enabled(cx), Width: 52, Trailing: true, Text: func(r ConnectorRule) string { return kit.OnOff(cx, r.Enabled) }, Cell: func(cx *core.Scope, row func() ConnectorRule) core.Node {
						return ui.Switch{LabelFunc: func() string { return locales.EnableRule(cx, connectorName(row())) }, Disabled: t.task.Busy, Checked: func() bool { return row().Enabled }, Size: ui.SizeSmall, TestID: "connector-rule-enabled",
							OnChange: func(on bool) { t.enable(core.Untracked(cx, row), on) }}
					}},
					{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() ConnectorRule) core.Node {
						open := core.NewSignal(cx, false)
						label := func() string { return locales.MoreFor(cx, connectorName(row())) }
						return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, LabelFunc: label, TestID: "connector-rule-menu",
							Trigger: ui.Button{Icon: lucide.Ellipsis, LabelFunc: label, Variant: ui.ButtonGhost, Size: ui.SizeSmall}, Placement: core.PlaceBottom, Align: core.AlignEnd,
							Children: t.items(cx, row, get, index)}
					}},
				}}
		}}
	return core.VStack(ui.FillRest, table, core.Dynamic(t.form))
}

// items is what the menu of row does.
func (t *connectorTab) items(cx *core.Scope, row func() ConnectorRule, get func() []ConnectorRule, index func(ConnectorRule) int) []core.Node {
	// to moves the rule before the one that stands places after it, or last when there is none.
	to := func(places int) func() {
		return func() {
			r, before := core.Untracked(cx, row), core.Untracked(cx, func() string {
				if i, list := index(row())+places, get(); i < len(list) {
					return list[max(i, 0)].ID
				}
				return ""
			})
			t.change(func(ctx context.Context) ([]ConnectorRule, error) {
				return t.client.MoveConnectorRule(ctx, t.ZoneID, r.ID, before)
			})
		}
	}
	return []core.Node{
		ui.MenuItem{Text: locales.Edit(cx), Icon: lucide.Pencil, OnSelect: func() { t.edit(core.Untracked(cx, row)) }, TestID: "connector-rule-edit"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: locales.MoveUp(cx), Icon: lucide.ArrowUp, Disabled: func() bool { return index(row()) <= 0 || t.task.Busy() }, OnSelect: to(-1), TestID: "connector-rule-up"},
		ui.MenuItem{Text: locales.MoveDown(cx), Icon: lucide.ArrowDown, Disabled: func() bool { return index(row()) >= len(get())-1 || t.task.Busy() }, OnSelect: to(2), TestID: "connector-rule-down"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, OnSelect: func() { t.remove(core.Untracked(cx, row)) }, TestID: "connector-rule-delete"},
	}
}

// change runs a request that changes the rules and shows what it returns, or loads them again when it fails.
func (t *connectorTab) change(work func(ctx context.Context) ([]ConnectorRule, error)) {
	gone := locales.ConnectorGone(t.cx)
	var now []ConnectorRule
	t.task.Run(func(ctx context.Context) (err error) {
		if now, err = work(ctx); err != nil {
			t.cx.Post(t.rules.Refetch)
		}
		return explained(err, gone)
	}, func() { kit.Settle(t.cx, t.rules, now) })
}

// enable turns r on or off, and shows it at once.
func (t *connectorTab) enable(r ConnectorRule, on bool) {
	if core.Untracked(t.cx, t.task.Busy) {
		return
	}
	list := slices.Clone(core.Untracked(t.cx, func() []ConnectorRule { l, _ := t.rules.Get(); return l }))
	if i := slices.IndexFunc(list, func(o ConnectorRule) bool { return o.ID == r.ID }); i >= 0 {
		list[i].Enabled = on
		t.rules.Mutate(list)
	}
	t.change(func(ctx context.Context) ([]ConnectorRule, error) {
		return t.client.EditConnectorRule(ctx, t.ZoneID, r.ID, func(now *ConnectorRule) error {
			now.Enabled = on
			return nil
		})
	})
}

func (t *connectorTab) remove(r ConnectorRule) {
	var now []ConnectorRule
	t.confirm.Ask(locales.DeleteTitle(t.cx, connectorName(r)), locales.DeleteText(t.cx), kit.DeleteLabel(t.cx), func(ctx context.Context) (err error) {
		now, err = t.client.DeleteConnectorRule(ctx, t.ZoneID, r.ID)
		return err
	}, func() {
		kit.Notify(t.cx, locales.Deleted(t.cx))
		kit.Settle(t.cx, t.rules, now)
	})
}

// next is the rule as the form has it now.
func (t *connectorTab) next() ConnectorRule {
	r := t.old.Get()
	r.Description, r.Expression, r.Provider = typed(t.description.Get(), r.Description), typed(t.expression.Get(), r.Expression), t.provider.Get()
	if host := t.host.Get(); host != r.Host {
		r.Host = input.Host(host)
	}
	return r
}

// hostFits reports whether r can have its host: a name with nothing around it, and for R2 no address under r2.dev, which Cloud Connector does not take.
func hostFits(r ConnectorRule) bool {
	return input.IsDomain(r.Host) && (r.Provider != ProviderR2 || !strings.HasSuffix(r.Host, ".r2.dev"))
}

func (t *connectorTab) form(cx *core.Scope) core.Node {
	old := t.old.Get()
	title := locales.AddRule(cx)
	if old.ID != "" {
		title = locales.EditRule(cx)
	}
	options := make([]ui.Option[string], len(providers), len(providers)+1)
	for i, p := range providers {
		options[i] = ui.Option[string]{Value: p.id, Label: p.name, TestID: "provider-" + p.id}
	}
	if old.Provider != "" && providerName(old.Provider) == old.Provider {
		options = append(options, ui.Option[string]{Value: old.Provider, Label: old.Provider})
	}
	changed, gone := errors.New(locales.ConnectorChanged(cx)), locales.ConnectorGone(cx)
	var now []ConnectorRule
	return kit.Form{Open: t.open, Title: title, TestID: "connector-form", Reload: t.rules.Refetch,
		Unsaved: func() bool { return t.next() != old },
		Valid: func() bool {
			r := t.next()
			return r.Expression != "" && (hostFits(r) || old.ID != "" && r.Host == old.Host && r.Provider == old.Provider) && (r != old || old.ID == "")
		},
		Fields: []core.Node{
			kit.TextField(locales.Name(cx), t.description, ui.Input{AutoFocus: old.ID == "", TestID: "connector-name"}),
			kit.Field{Label: locales.Expression(cx), Control: expressionEditor(cx, connectorPhase, t.expression, locales.Expression(cx), `starts_with(http.request.uri.path, "/images/")`, 2, "connector-expression")},
			kit.Field{Label: locales.Provider(cx), Control: ui.Select[string]{Options: options, Value: t.provider.Get, OnChange: t.provider.Set, Label: locales.Provider(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "connector-provider"}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				example, rule := "", locales.ConnectorHostRule(cx)
				for _, p := range providers {
					if p.id == t.provider.Get() {
						example = p.host
					}
				}
				if t.provider.Get() == ProviderR2 {
					example, rule = "images."+t.zone(), locales.ConnectorR2Rule(cx)
				}
				field := kit.TextField(locales.ConnectorHost(cx), t.host, ui.Input{Placeholder: example, TestID: "connector-host", Invalid: func() bool { return strings.TrimSpace(t.host.Get()) != "" && !hostFits(t.next()) }})
				field.Rule = rule
				return field
			}),
		},
		Submit: func() func(ctx context.Context) error {
			next := core.Untracked(cx, t.next)
			return func(ctx context.Context) (err error) {
				if old.ID == "" {
					now, err = t.client.AddConnectorRule(ctx, t.ZoneID, next)
					return err
				}
				now, err = t.client.EditConnectorRule(ctx, t.ZoneID, old.ID, func(now *ConnectorRule) error {
					// The provider and its host go together.
					to, was, will := [2]string{now.Provider, now.Host}, [2]string{old.Provider, old.Host}, [2]string{next.Provider, next.Host}
					if !set(&now.Description, old.Description, next.Description) || !set(&now.Expression, old.Expression, next.Expression) || !set(&to, was, will) {
						return changed
					}
					now.Provider, now.Host = to[0], to[1]
					return nil
				})
				return explained(err, gone)
			}
		},
		Done: func() {
			kit.Notify(t.cx, locales.Saved(t.cx))
			kit.Settle(t.cx, t.rules, now)
		}}
}
