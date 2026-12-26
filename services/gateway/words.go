package gateway

import (
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway/locales"
)

// actionText is what an action of a policy is called.
func actionText(cx *core.Scope, action string) string {
	switch action {
	case Allow:
		return locales.Allow(cx)
	case Block:
		return locales.Block(cx)
	case Override, "l4_override":
		return locales.Override(cx)
	case SafeSearch:
		return "SafeSearch"
	case YouTube:
		return locales.YouTube(cx)
	case "on":
		return locales.Inspect(cx)
	case "off":
		return locales.NoInspect(cx)
	case "scan":
		return locales.Scan(cx)
	case "noscan":
		return locales.NoScan(cx)
	case "isolate":
		return locales.Isolate(cx)
	case "noisolate":
		return locales.NoIsolate(cx)
	case "audit_ssh":
		return locales.AuditSsh(cx)
	case "quarantine":
		return locales.Quarantine(cx)
	case "redirect":
		return locales.Redirect(cx)
	}
	return strings.ReplaceAll(action, "_", " ")
}

// actionBadge is a policy's action in the colour of what it does to who asks.
func actionBadge(cx *core.Scope, action func() string) core.Node {
	// In a view of its own the badge stands in the middle of its row, which it does not by itself.
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TextFunc: func() string { return actionText(cx, action()) }, VariantFunc: func() ui.BadgeVariant {
		switch action() {
		case Block, "quarantine":
			return ui.BadgeDanger
		case Allow:
			return ui.BadgeSuccess
		case Override, "l4_override", "redirect":
			return ui.BadgeWarn
		}
		return ui.BadgeNeutral
	}}}}
}

// kindText is what a condition compares.
func kindText(cx *core.Scope, kind ConditionKind) string {
	switch kind {
	case DomainIs:
		return locales.Domain(cx)
	case HostIs:
		return locales.Host(cx)
	case DomainInList:
		return locales.DomainList(cx)
	case HostInList:
		return locales.HostList(cx)
	case ContentCategory:
		return locales.Content(cx)
	case SecurityCategory:
		return locales.Security(cx)
	case Application:
		return locales.App(cx)
	case ApplicationType:
		return locales.AppType(cx)
	}
	return locales.Location(cx)
}

// typeText is what the values of a list are.
func typeText(cx *core.Scope, kind string) string {
	switch kind {
	case Domains:
		return locales.DomainsType(cx)
	case IPs:
		return locales.IpsType(cx)
	case URLs:
		return "URL"
	case Emails:
		return locales.EmailsType(cx)
	case Serials:
		return locales.SerialsType(cx)
	case Devices:
		return locales.DevicesType(cx)
	case "CATEGORY":
		return locales.CategoriesType(cx)
	case "LOCATION":
		return locales.CountriesType(cx)
	}
	return kind
}

// plain is an ID without the dashes, which an expression may leave out.
func plain(id string) string { return strings.ReplaceAll(id, "-", "") }

func sameID(a, b string) bool { return plain(a) == plain(b) }

// valueText names a condition's value, which is itself while its name is not known.
func (p *page) valueText(kind ConditionKind, value string) string {
	switch kind {
	case DomainInList, HostInList:
		lists, _ := p.lists.Get()
		for _, l := range lists {
			if sameID(l.ID, value) {
				return l.Name
			}
		}
	case AskedFrom:
		locations, _ := p.locations.Get()
		for _, l := range locations {
			if sameID(l.ID, value) {
				return l.Name
			}
		}
	case ContentCategory, SecurityCategory:
		categories, _ := p.categories.Get()
		for _, c := range categories {
			if strconv.FormatInt(c.ID, 10) == value {
				return c.Name
			}
			for _, child := range c.Children {
				if strconv.FormatInt(child.ID, 10) == value {
					return child.Name
				}
			}
		}
	case Application:
		apps, _ := p.apps.Get()
		for _, a := range apps.Apps {
			if strconv.FormatInt(a.ID, 10) == value {
				return a.Name
			}
		}
	case ApplicationType:
		apps, _ := p.apps.Get()
		for _, t := range apps.Types {
			if strconv.FormatInt(t.ID, 10) == value {
				return t.Name
			}
		}
	}
	return value
}

// summary is what a policy matches, in words where it has the form of a Match.
func (p *page) summary(cx *core.Scope, o Policy) string {
	text := oneLine(o.Traffic)
	if m, ok := ParseMatch(o.Traffic); ok {
		for i, c := range m.Conditions {
			switch next := p.conditionText(cx, c); {
			case i == 0:
				text = next
			case m.Any:
				text = locales.EitherOf(cx, text, next)
			default:
				text = locales.BothOf(cx, text, next)
			}
		}
	}
	var more []string
	for _, part := range []struct{ has, name string }{{o.Identity, locales.Identity(cx)}, {o.Posture, locales.Posture(cx)}} {
		if part.has != "" {
			more = append(more, part.name)
		}
	}
	if text != "" {
		more = slices.Insert(more, 0, text)
	}
	return strings.Join(more, " · ")
}

// conditionText is a condition with its first values.
func (p *page) conditionText(cx *core.Scope, c Condition) string {
	const most = 2
	var names []string
	for _, v := range c.Values[:min(len(c.Values), most)] {
		names = append(names, p.valueText(c.Kind, v))
	}
	text := strings.Join(names, ", ")
	if more := len(c.Values) - most; more > 0 {
		text += " +" + kit.Count(cx, float64(more))
	}
	if c.Not {
		return locales.IsNot(cx, kindText(cx, c.Kind), text)
	}
	return kindText(cx, c.Kind) + " " + text
}

// oneLine is an expression as a table shows it.
func oneLine(expression string) string { return strings.Join(strings.Fields(expression), " ") }

// code is a box of code to read, selectable, which scrolls when it is long.
func code(text string, testID string) core.Node {
	return core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Overflow: core.Hidden},
		Children: []core.Node{core.Scroll{Style: core.Style{MaxHeight: core.Pt(160)}, Children: []core.Node{
			core.View{Style: core.Style{Padding: core.Symmetric(8, 10)}, Children: []core.Node{core.Text{Content: text, Selectable: core.SelectableOn, Style: ui.TypeCode, TestID: testID}}}}}}}
}

// kept is a box of the settings that show but are edited elsewhere.
func kept(cx *core.Scope, list []Setting) core.Node {
	return kit.Field{Label: locales.Kept(cx), Control: code(settingLines(list), "kept")}
}

// settingLines is list with a line for each.
func settingLines(list []Setting) string {
	lines := make([]string, len(list))
	for i, s := range list {
		lines[i] = s.Name + ": " + s.Value
	}
	return strings.Join(lines, "\n")
}

func complaint(text func() string, testID string) core.Node {
	return core.Text{ContentFunc: text, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: testID}
}
