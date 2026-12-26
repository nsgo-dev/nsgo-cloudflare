package notifications

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/notifications/locales"
)

// fewChoices is how many values show as a checkbox each; more are searched.
const fewChoices = 8

// filterText is what the filter key is called.
func filterText(cx *core.Scope, key string) string {
	switch key {
	case "actions":
		return locales.FilterActions(cx)
	case "affected_asns":
		return locales.FilterNetworks(cx)
	case "affected_components":
		return locales.FilterComponents(cx)
	case "affected_locations":
		return locales.FilterLocations(cx)
	case "airport_code":
		return locales.FilterAirport(cx)
	case "alert_trigger_preferences":
		return locales.FilterTrigger(cx)
	case "alert_trigger_preferences_long_window":
		return locales.FilterLongWindow(cx)
	case "alert_trigger_preferences_minimum_threshold":
		return locales.FilterMinimum(cx)
	case "alert_trigger_preferences_operator":
		return locales.FilterOperator(cx)
	case "alert_trigger_preferences_short_window":
		return locales.FilterShortWindow(cx)
	case "alert_trigger_preferences_value":
		return locales.FilterThreshold(cx)
	case "check_id":
		return locales.FilterHealthChecks(cx)
	case "enabled":
		return locales.FilterSwitched(cx)
	case "environment":
		return locales.FilterEnvironment(cx)
	case "event":
		return locales.FilterEvent(cx)
	case "event_source":
		return locales.FilterEventSource(cx)
	case "event_type":
		return locales.FilterEventType(cx)
	case "execution_interval":
		return locales.FilterInterval(cx)
	case "group_by":
		return locales.FilterGroupBy(cx)
	case "health_check_id":
		return locales.FilterHealthChecks(cx)
	case "incident_impact":
		return locales.FilterImpact(cx)
	case "input_id":
		return locales.FilterInputs(cx)
	case "insight_class":
		return locales.FilterInsights(cx)
	case "limit":
		return locales.FilterLimit(cx)
	case "logo_tag":
		return locales.FilterLogos(cx)
	case "megabits_per_second":
		return locales.FilterMegabits(cx)
	case "new_health":
		return locales.FilterNewHealth(cx)
	case "new_status":
		return locales.FilterNewStatus(cx)
	case "packets_per_second":
		return locales.FilterPackets(cx)
	case "pool_id":
		return locales.FilterPools(cx)
	case "pop_names":
		return locales.FilterAirport(cx)
	case "product":
		return locales.FilterProduct(cx)
	case "protocol":
		return locales.FilterProtocol(cx)
	case "query_id":
		return locales.FilterQuery(cx)
	case "query_tag":
		return locales.FilterQueryTag(cx)
	case "requests_per_second":
		return locales.FilterRequests(cx)
	case "selectors":
		return locales.FilterSelectors(cx)
	case "services":
		return locales.FilterServices(cx)
	case "slo":
		return locales.FilterSlo(cx)
	case "source":
		return locales.FilterSource(cx)
	case "status":
		return locales.FilterStatus(cx)
	case "target_hostname":
		return locales.FilterHostname(cx)
	case "target_ip":
		return locales.FilterIp(cx)
	case "target_zone_name":
		return locales.FilterZoneName(cx)
	case "total_spend_dollars":
		return locales.FilterBudget(cx)
	case "traffic_exclusions":
		return locales.FilterExclusions(cx)
	case "tunnel_name":
		return locales.FilterTunnelNames(cx)
	case "type":
		return locales.FilterType(cx)
	case "where":
		return locales.FilterCondition(cx)
	case FilterProjects:
		return locales.FilterProjects(cx)
	case FilterTokens:
		return locales.FilterTokens(cx)
	case FilterTunnels:
		return locales.FilterTunnels(cx)
	case FilterZones:
		return locales.FilterZones(cx)
	}
	return plain(key)
}

// filterFields are the filters the type takes, and under them those the notification has besides, which stay as they are.
func (f *policyForm) filterFields(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		t, _ := f.typeOf(f.old.Type)
		var fields, others []core.Node
		for _, o := range t.Filters {
			fields = append(fields, f.filterField(cx, o))
		}
		for _, key := range slices.Sorted(maps.Keys(filled(f.old.Filters))) {
			if !slices.ContainsFunc(t.Filters, func(o FilterOption) bool { return o.Key == key }) {
				others = append(others, ui.FormRow{Title: filterText(cx, key), Detail: strings.Join(f.old.Filters[key], ", "), TestID: "other-filter"})
			}
		}
		if len(others) > 0 {
			fields = append(fields, ui.FormSection{Title: locales.OtherFilters(cx), Children: others})
		}
		if len(fields) == 0 {
			return core.Group{}
		}
		return core.VStack(core.Style{Gap: 20}, fields...)
	})
}

// filterField is the control of one filter: a choice among its values, among the account's own things, or what is typed.
func (f *policyForm) filterField(cx *core.Scope, o FilterOption) core.Node {
	label, testID := filterText(cx, o.Key), "filter-"+o.Key
	get := func() []string { return f.filters.Get()[o.Key] }
	set := func(values []string) {
		all := maps.Clone(f.filters.GetUntracked())
		if all == nil {
			all = map[string][]string{}
		}
		all[o.Key] = values
		f.filters.Set(all)
	}
	hint := locales.Choose(cx)
	if o.Min == 0 {
		hint = locales.AnyValue(cx)
	}
	field := func(control core.Node) core.Node {
		if o.Min == 0 {
			return kit.Field{Label: locales.Optional(cx, label), Control: control}
		}
		return kit.Field{Label: label, Control: control}
	}
	one := func() string {
		if list := get(); len(list) > 0 {
			return list[0]
		}
		return ""
	}
	typed := func(cx *core.Scope) core.Node {
		// A condition has commas of its own, at which a field of several values would cut it.
		if o.Max == 1 || o.Key == "where" && len(f.old.Filters[o.Key]) < 2 {
			return kit.Entry{Input: ui.Input{Value: one, OnChange: func(s string) { set([]string{s}) }, Label: label, Placeholder: hint, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: testID, Style: full}}
		}
		values := kit.NewTags(cx, core.Untracked(cx, get), func(tags, _ []string) []string {
			if o.Key != "where" {
				tags = split(tags, ",，")
			}
			return tags
		})
		cx.Effect(func() {
			if now := values.Get(); !slices.Equal(now, core.Untracked(cx, get)) {
				set(now)
			}
		})
		return values.Input(ui.TagInput{Label: label, Placeholder: hint, TestID: testID, Style: full, RemoveLabel: func(v string) string { return locales.Remove(cx, v) }})
	}
	switch {
	case len(o.Values) > 0 && o.Max == 1:
		var options []ui.Option[string]
		if o.Min == 0 {
			options = append(options, ui.Option[string]{Label: locales.AnyValue(cx)})
		}
		for _, v := range withChosen(o.Values, f.old.Filters[o.Key]) {
			options = append(options, ui.Option[string]{Value: v.ID, Label: v.Name})
		}
		return field(ui.Select[string]{Options: options, Value: one, Label: label, Placeholder: hint, Style: full, TestID: testID, OnChange: func(id string) {
			if id == "" {
				set(nil)
				return
			}
			set([]string{id})
		}})
	case len(o.Values) > 0 && len(o.Values) <= fewChoices:
		return field(boxes(cx, withChosen(o.Values, f.old.Filters[o.Key]), get, set, testID))
	case len(o.Values) > 0:
		return field(search(cx, func() []Choice { return withChosen(o.Values, get()) }, get, set, label, hint, nil, testID))
	case Listed(o.Key):
		return field(f.listed(cx, o.Key, get, set, label, hint, typed, testID))
	}
	return field(typed(cx))
}

// boxes is a checkbox for each of few values.
func boxes(cx *core.Scope, values []Choice, get func() []string, set func([]string), testID string) core.Node {
	list := make([]core.Node, len(values))
	for i, v := range values {
		list[i] = ui.Checkbox{Text: v.Name, Checked: func() bool { return slices.Contains(get(), v.ID) }, TestID: testID, OnChange: func(on bool) {
			set(with(core.Untracked(cx, get), v.ID, on))
		}}
	}
	return core.VStack(core.Style{Gap: 8}, list...)
}

// with is list with id at its end, or without it.
func with(list []string, id string, on bool) []string {
	list = slices.DeleteFunc(slices.Clone(list), func(o string) bool { return o == id })
	if on {
		list = append(list, id)
	}
	return list
}

// listed chooses among things of the account, or takes their IDs where the session may not read the list.
func (f *policyForm) listed(cx *core.Scope, key string, get func() []string, set func([]string), label, hint string, typed func(cx *core.Scope) core.Node, testID string) core.Node {
	list := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Choice, error) {
		return f.client.Choices(ctx, f.AccountID, key)
	})
	return core.Show{When: func() bool { return list.State() == core.ResourceErrored }, Then: func(cx *core.Scope) core.Node {
		return core.VStack(core.Style{Gap: 8}, typed(cx), kit.Trouble(cx, list.Err, list.Refetch))
	}, Else: func(cx *core.Scope) core.Node {
		return search(cx, func() []Choice { all, _ := list.Get(); return withChosen(all, get()) }, get, set, label, hint, list.Loading, testID)
	}}
}

// search shows what is chosen, over a field that finds more.
func search(cx *core.Scope, all func() []Choice, get func() []string, set func([]string), label, hint string, loading func() bool, testID string) core.Node {
	chosen := func() []Choice {
		return slices.DeleteFunc(all(), func(c Choice) bool { return !slices.Contains(get(), c.ID) })
	}
	return core.VStack(core.Style{Gap: 8},
		core.Dynamic(func(cx *core.Scope) core.Node {
			var rows []core.Node
			for _, c := range chosen() {
				rows = append(rows, ui.FormRow{Title: c.Name, TestID: "chosen", Control: ui.IconButton{Icon: lucide.X, Label: locales.Remove(cx, c.Name), OnPress: func() { set(with(core.Untracked(cx, get), c.ID, false)) }}})
			}
			if len(rows) == 0 {
				return core.Group{}
			}
			return ui.FormSection{Children: rows}
		}),
		ui.Combobox[string]{Multiple: true, Value: get, OnChange: set, Placeholder: hint, Empty: locales.NoMatch(cx), Loading: loading, Label: label, Style: full, TestID: testID, OptionsFunc: func() []ui.Option[string] {
			list := all()
			options := make([]ui.Option[string], len(list))
			for i, c := range list {
				options[i] = ui.Option[string]{Value: c.ID, Label: c.Name}
			}
			return options
		}})
}
