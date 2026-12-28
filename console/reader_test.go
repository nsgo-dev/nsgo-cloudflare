package console_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

// TestReader goes through every service's first page, and through the page and the tabs of the first row there, as a screen reader does: what can be pressed has a name, which says all that shows inside it and tells it from the others. VoiceOver on a phone takes a pressable view as one thing, so that one also offers what the controls inside it do.
func TestReader(t *testing.T) {
	headless(t)
	for _, width := range []core.Points{1000, 390} {
		t.Run(strconv.Itoa(int(width)), func(t *testing.T) {
			t.Parallel()
			app := start(t, width, console.View{Session: cftest.Demo().Session(), Services: console.Services()})
			app.WaitFor("id:services", wait)
			read(t, app, "the sidebar")
		})
		for _, s := range console.Services() {
			t.Run(strconv.Itoa(int(width))+"/"+s.ID, func(t *testing.T) {
				t.Parallel()
				app := start(t, width, console.View{Session: cftest.Demo().Session(), Services: only(s.ID)})
				app.WaitFor("id:service-"+s.ID, wait)
				app.Press("id:service-" + s.ID)
				read(t, app, s.ID)
				row := firstRow(app)
				if row == "" {
					return
				}
				app.Press("id:" + row)
				read(t, app, s.ID+", "+row)
				readTabs(t, app, s.ID+", "+row)
			})
		}
		for _, page := range []string{"dns", "email", "caching", "ssl", "security", "speed", "speedtests", "health", "crawlers", "rules", "firewall", "loadbalancing", "customhostnames", "zaraz", "waitingrooms", "logpush"} {
			t.Run(strconv.Itoa(int(width))+"/zones/"+page, func(t *testing.T) {
				t.Parallel()
				app := start(t, width, console.View{Session: cftest.Demo().Session(), Services: only("zones")})
				app.WaitFor("id:service-zones", wait)
				app.Press("id:service-zones")
				app.WaitFor("id:zone-"+cftest.ZoneID, wait)
				app.Press("id:zone-" + cftest.ZoneID)
				app.WaitFor("id:page-"+page, wait)
				app.ScrollIntoView("id:page-" + page)
				app.Press("id:page-" + page)
				read(t, app, page)
				readTabs(t, app, page)
			})
		}
	}
}

// only returns the services with those IDs: a sidebar with all of them is laid out with every step, which a test of one page need not pay for.
func only(ids ...string) []console.Service {
	return slices.DeleteFunc(console.Services(), func(s console.Service) bool { return !slices.Contains(ids, s.ID) })
}

// TestReaderForms is TestReader for forms and pages further in, where the same words stand in several places.
func TestReaderForms(t *testing.T) {
	headless(t)
	for _, way := range [][]string{
		{"access", "id:tab-policies", "text:Contractors, approved"},
		{"members", "text:Sam Ortiz", "id:edit"},
		{"gateway", "text:No file sharing for contractors"},
		{"devices", "id:tab-profiles", "text:Engineers", "id:split"},
		{"tokens", "text:Backup to R2", "id:edit"},
		{"r2", "text:acme-assets", "id:settings"},
		{"queues", "text:image-uploads", "id:browse"},
		{"notifications", "text:Origin errors on example.com"},
	} {
		t.Run(way[0], func(t *testing.T) {
			t.Parallel()
			app := start(t, 1000, console.View{Session: cftest.Demo().Session(), Services: only(way[0])})
			app.WaitFor("id:service-"+way[0], wait)
			app.Press("id:service-" + way[0])
			for _, press := range way[1:] {
				app.WaitUntil(wait, func() bool { return app.Exists(press) && app.Enabled(press) })
				app.Press(press)
			}
			read(t, app, strings.Join(way, ", "))
		})
	}
}

// unnamed reports whether v is NSGo's own, which no app can name: the handles of a split view and of a data grid's columns, and the folds of a code editor.
func unnamed(v *nsgotest.View) bool {
	return v.Props.Role == core.RoleAdjustable && (v.Props.Label == "" || strings.HasPrefix(v.Props.TestID, "resize:")) || v.Props.Role == core.RoleNone && v.Props.NoFocus
}

func readTabs(t *testing.T, app *nsgotest.App, page string) {
	t.Helper()
	for _, tab := range tabs(app) {
		// One tab's content may have tabs of its own, which go with it.
		if app.Exists("id:" + tab) {
			app.Press("id:" + tab)
			read(t, app, page+", "+tab)
		}
	}
}

// read checks the page that shows, once what it asks for is there.
func read(t *testing.T, app *nsgotest.App, page string) {
	t.Helper()
	app.Advance(time.Second)
	app.WaitForGone("id:loading", wait)
	seen := map[string]bool{}
	for _, v := range reachable(app) {
		if !v.Events.Has(nsgotest.EventPress) && v.Kind != nsgotest.KindInput {
			continue
		}
		// A pressable group holds its rows' buttons, on every platform, and a dialog takes the presses that would reach what it covers.
		if unnamed(v) || v.Props.Role == core.RoleGroup || v.Props.Role == core.RoleDialog {
			continue
		}
		// A Select's value is said beside its name.
		name, texts := v.Props.Label, drawn(v)
		if name == "" && v.Kind != nsgotest.KindInput {
			name = strings.Join(append(texts, v.Text), " ")
		}
		if strings.TrimSpace(name) == "" {
			t.Errorf("%s: %q has no name", page, v.Props.TestID)
			continue
		}
		id := strconv.Itoa(int(v.Props.Role)) + " " + name
		if v.Props.Role == core.RoleTab {
			// Tabs within a tab go by their own list.
			id += " " + v.Parent.Props.TestID
		}
		if len(texts) > 1 && v.Props.Role == core.RoleButton {
			// Rows that show the same, such as two deployments of one commit, are as alike to the eye.
			seen[id] = false
		}
		for _, text := range texts {
			if v.Props.Role == core.RoleButton && len(texts) == 1 || said(text) {
				// A button whose word needs its row to be understood says more than it shows.
				continue
			}
			if !strings.Contains(strings.ToLower(name+" "+v.Props.HelpText()+" "+v.Props.Value.Text), strings.ToLower(text)) {
				t.Errorf("%s: %q reads %q without its %q", page, v.Props.TestID, name, text)
			}
		}
		if inner := within(v); len(inner) > 0 && len(v.Props.ActionList()) == 0 {
			t.Errorf("%s: %q offers a phone's screen reader nothing for its %q", page, name, inner)
		}
		if seen[id] && v.Props.Href == "" {
			t.Errorf("%s: two are called %q", page, name)
		} else {
			seen[id] = true
		}
	}
}

// said reports whether a name has text in words of its own: a record at the zone's top by the domain, a rule without a name by its place, which its list gives as well.
func said(text string) bool {
	_, err := strconv.Atoi(text)
	return err == nil || text == "@" || text == "No name"
}

// reachable are the views that show, in order.
func reachable(app *nsgotest.App) (all []*nsgotest.View) {
	var walk func(n *nsgotest.LayoutNode)
	walk = func(n *nsgotest.LayoutNode) {
		if n.Hidden || n.View.Props.ElementsHidden {
			return
		}
		all = append(all, n.View)
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(app.LayoutTree())
	return all
}

// drawn are the texts inside v, but for those of the controls in it, which have names of their own.
func drawn(v *nsgotest.View) (texts []string) {
	for _, c := range v.Children {
		if strings.HasSuffix(c.Props.TestID, "-shortcut") {
			continue
		}
		if text := strings.TrimSpace(c.Text); c.Kind == nsgotest.KindText && text != "" && !c.Style.Hidden {
			texts = append(texts, strings.Split(text, " · ")...)
		}
		if !c.Events.Has(nsgotest.EventPress) {
			texts = append(texts, drawn(c)...)
		}
	}
	return texts
}

// within are the names of the controls inside v that can be used now.
func within(v *nsgotest.View) (names []string) {
	for _, c := range v.Children {
		if c.Style.Hidden || unnamed(c) {
			continue
		}
		if c.Events.Has(nsgotest.EventPress) && !c.Props.Disabled {
			names = append(names, c.Props.Label)
			continue
		}
		names = append(names, within(c)...)
	}
	return names
}

// firstRow is the test ID of the first row of the page's table, which its table names.
func firstRow(app *nsgotest.App) string {
	for _, v := range reachable(app) {
		if v.Events.Has(nsgotest.EventPress) && v.Props.Role == core.RoleButton && strings.Contains(v.Props.TestID, "-") && inList(v) {
			return v.Props.TestID
		}
	}
	return ""
}

func inList(v *nsgotest.View) bool {
	for p := v.Parent; p != nil; p = p.Parent {
		if p.Props.TestID != "" && strings.HasPrefix(v.Props.TestID, p.Props.TestID+"-") {
			return p.Props.TestID != "service"
		}
	}
	return false
}

func tabs(app *nsgotest.App) (ids []string) {
	for _, v := range reachable(app) {
		if v.Props.Role == core.RoleTab && v.Props.TestID != "" {
			ids = append(ids, v.Props.TestID)
		}
	}
	return ids
}
