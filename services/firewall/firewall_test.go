package firewall_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// An app's catalog decides which languages show; this one has both.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

// otherZone is a zone of the demo with no rules at all.
const otherZone = "9a7806061c88ada191ed06f989cc3dac"

// server is what a view's session comes from: a cftest.Server, or one that is late.
type server interface{ Session() *session.Session }

func startZone(t *testing.T, s server, zone string, width core.Points, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node {
		return firewall.View{Session: s.Session(), ZoneID: zone, ZoneName: "example.com"}
	},
		nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US", Dark: dark}))
}

func start(t *testing.T, s *cftest.Server) *nsgotest.App {
	return startZone(t, s, cftest.ZoneID, 1000, false)
}

func rules(t *testing.T, s *cftest.Server, zone string) firewall.Ruleset {
	t.Helper()
	set, err := firewall.NewClient(s.Session()).CustomRules(t.Context(), zone)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func names(set firewall.Ruleset) []string {
	var list []string
	for _, r := range set.Rules {
		list = append(list, r.Description)
	}
	return list
}

// TestFirstRule makes the ruleset a zone does not have yet, and adds the second rule to it.
func TestFirstRule(t *testing.T) {
	s := cftest.Demo()
	c := firewall.NewClient(s.Session())
	if set := rules(t, s, otherZone); set.ID != "" || len(set.Rules) != 0 {
		t.Fatalf("CustomRules of a zone without any = %+v", set)
	}
	set, err := c.AddRule(t.Context(), otherZone, firewall.Rule{Description: "one", Expression: "ssl", Action: firewall.Block, Enabled: true})
	if err != nil || set.ID == "" || len(set.Rules) != 1 {
		t.Fatalf("AddRule = %+v, %v", set, err)
	}
	set, err = c.AddRule(t.Context(), otherZone, firewall.Rule{Description: "two", Expression: "not ssl", Action: firewall.SkipRules, Skip: firewall.Skip{Rest: true, Products: []string{"bic"}, Quiet: true}})
	if err != nil || len(set.Rules) != 2 {
		t.Fatalf("AddRule = %+v, %v", set, err)
	}
	if two := set.Rules[1]; two.Enabled || !two.Skip.Rest || !two.Skip.Quiet || !slices.Equal(two.Skip.Products, []string{"bic"}) || len(two.Skip.Phases) != 0 {
		t.Fatalf("the skip rule came back as %+v", two)
	}
}

// TestEditKeeps sends back what a Rule does not show, and drops it with the action it belongs to.
func TestEditKeeps(t *testing.T) {
	s := cftest.Demo()
	c := firewall.NewClient(s.Session())
	office := rules(t, s, cftest.ZoneID).Rules[1]
	settings := office.Settings()
	if len(settings) != 1 || settings[0].Name != "action_parameters.response" || !strings.Contains(settings[0].Value, "Office network only") {
		t.Fatalf("Settings = %+v", settings)
	}
	set, err := c.EditRule(t.Context(), cftest.ZoneID, office.ID, func(r *firewall.Rule) error { r.Enabled = false; return nil })
	if err != nil || set.Rules[1].Enabled || len(set.Rules[1].Settings()) != 1 {
		t.Fatalf("EditRule = %+v, %v", set.Rules, err)
	}
	set, err = c.EditRule(t.Context(), cftest.ZoneID, office.ID, func(r *firewall.Rule) error { r.Action = firewall.ManagedChallenge; return nil })
	if err != nil || len(set.Rules[1].Settings()) != 0 {
		t.Fatalf("the parameters of the old action stay: %+v, %v", set.Rules[1].Settings(), err)
	}
	if _, err := c.EditRule(t.Context(), cftest.ZoneID, "none", func(*firewall.Rule) error { return nil }); err != firewall.ErrGone {
		t.Fatalf("EditRule of no rule = %v", err)
	}
}

func TestMoveAndDelete(t *testing.T) {
	s := cftest.Demo()
	c := firewall.NewClient(s.Session())
	set := rules(t, s, cftest.ZoneID)
	moved, err := c.MoveRule(t.Context(), cftest.ZoneID, set.ID, set.Rules[2].ID, set.Rules[0].ID)
	if err != nil || moved.Rules[0].ID != set.Rules[2].ID {
		t.Fatalf("MoveRule = %v, %v", names(moved), err)
	}
	if moved, err = c.MoveRule(t.Context(), cftest.ZoneID, set.ID, set.Rules[2].ID, ""); err != nil || moved.Rules[3].ID != set.Rules[2].ID {
		t.Fatalf("MoveRule = %v, %v", names(moved), err)
	}
	if left, err := c.DeleteRule(t.Context(), cftest.ZoneID, set.ID, set.Rules[2].ID); err != nil || len(left.Rules) != 3 {
		t.Fatalf("DeleteRule = %v, %v", names(left), err)
	}
	// A request sent again after its answer was lost finds the rule gone.
	if left, err := c.DeleteRule(t.Context(), cftest.ZoneID, set.ID, set.Rules[2].ID); err != nil || len(left.Rules) != 3 {
		t.Fatalf("DeleteRule of a rule that is gone = %v, %v", names(left), err)
	}
}

func TestTargetOf(t *testing.T) {
	for value, want := range map[string][2]string{
		"192.0.2.1": {"ip", "192.0.2.1"}, "２０３．０．１１３．９": {"ip", "203.0.113.9"}, "2001:DB8::1": {"ip6", "2001:db8::1"}, "198.51.100.7/24": {"ip_range", "198.51.100.0/24"}, "2001:db8::/48": {"ip_range", "2001:db8::/48"}, "192.0.2.0/28": {"", "192.0.2.0/28"},
		"as13335": {"asn", "AS13335"}, "13335": {"asn", "AS13335"}, " de ": {"country", "DE"}, "T1": {"country", "T1"}, "germany": {"", "germany"}, "": {"", ""}, "AS": {"country", "AS"},
	} {
		if target, clean := firewall.TargetOf(value); target != want[0] || clean != want[1] {
			t.Errorf("TargetOf(%q) = %q, %q", value, target, clean)
		}
	}
}

func TestAccessClient(t *testing.T) {
	s := cftest.Demo()
	c := firewall.NewClient(s.Session())
	if err := c.AddAccess(t.Context(), cftest.ZoneID, firewall.AccessRule{Mode: firewall.Allow, Target: "ip", Value: "192.0.2.9", Notes: "mine"}); err != nil {
		t.Fatal(err)
	}
	list, err := c.AccessRules(t.Context(), cftest.ZoneID)
	if err != nil || len(list) != 6 || list[0].Value != "192.0.2.9" || list[0].Inherited || !list[5].Inherited && !slices.ContainsFunc(list, func(r firewall.AccessRule) bool { return r.Inherited }) {
		t.Fatalf("AccessRules = %+v, %v", list, err)
	}
	if err := c.EditAccess(t.Context(), cftest.ZoneID, list[0].ID, func(r *firewall.AccessRule) error { r.Mode = firewall.Block; return nil }); err != nil {
		t.Fatal(err)
	}
	if list, err = c.AccessRules(t.Context(), cftest.ZoneID); err != nil || list[0].Mode != firewall.Block || list[0].Notes != "mine" {
		t.Fatalf("the edited rule is %+v, %v", list[0], err)
	}
	if err := c.DeleteAccess(t.Context(), cftest.ZoneID, list[0].ID); err != nil {
		t.Fatal(err)
	}
}

func TestEventsClient(t *testing.T) {
	c := firewall.NewClient(cftest.Demo().Session())
	q := firewall.EventQuery{Since: time.Now().Add(-24 * time.Hour), Until: time.Now()}
	list, err := c.Events(t.Context(), cftest.ZoneID, q)
	if err != nil || len(list) != firewall.EventLimit || list[0].IP == "" || list[0].Ray == "" {
		t.Fatalf("Events = %d events, %v", len(list), err)
	}
	q.Action = firewall.Block
	blocked, err := c.Events(t.Context(), cftest.ZoneID, q)
	if err != nil || slices.ContainsFunc(blocked, func(e firewall.Event) bool { return e.Action != firewall.Block }) {
		t.Fatalf("Events of one action, %v", err)
	}
	q.Action = ""
	counts, err := c.EventCounts(t.Context(), cftest.ZoneID, q)
	if err != nil || len(counts) != 3 || counts[0].Action != firewall.Block {
		t.Fatalf("EventCounts = %+v, %v", counts, err)
	}
	if got := firewall.Tally(blocked); len(got) != 1 || got[0].Count != len(blocked) {
		t.Fatalf("Tally = %+v", got)
	}
}

// TestEventsUnknownField asks again for what Cloudflare documents when it does not know the rest.
func TestEventsUnknownField(t *testing.T) {
	s := cftest.New()
	s.Handle("POST /graphql", func(r *cftest.Request) cftest.Response {
		if strings.Contains(string(r.Body), "rayName") {
			return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"unknown field \"rayName\""}]}`))
		}
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"zones":[{"firewallEventsAdaptive":[{"action":"block","clientIP":"192.0.2.1"}]}]}},"errors":null}`))
	})
	list, err := firewall.NewClient(s.Session()).Events(t.Context(), cftest.ZoneID, firewall.EventQuery{})
	if err != nil || len(list) != 1 || list[0].IP != "192.0.2.1" {
		t.Fatalf("Events = %+v, %v", list, err)
	}
}

// TestAddRule types a rule into the page a zone without rules shows.
func TestAddRule(t *testing.T) {
	s := cftest.Demo()
	app := startZone(t, s, otherZone, 1000, false)
	app.WaitFor("id:no-rules", 5*time.Second)
	app.Press("id:add")
	app.WaitFor("id:rule-page", 5*time.Second)
	if app.Enabled("id:form-save") {
		t.Fatal("a rule without an expression can be saved")
	}
	app.Type("id:form-name", "Old browsers")

	app.Type("id:expression", `http.user_agent contains "MSIE"`)
	app.Press("id:form-save")
	app.WaitForGone("id:rule-page", 5*time.Second)
	app.WaitFor("text:Old browsers", 5*time.Second)
	if got := rules(t, s, otherZone).Rules[0]; got.Expression != `http.user_agent contains "MSIE"` || got.Action != firewall.ManagedChallenge || !got.Enabled {
		t.Fatalf("the rule is %+v", got)
	}
}

// alone reports whether one view matches selector: the form that a template begins takes the place of the one before it, which is there for a moment longer.
func alone(app *nsgotest.App, selector string) bool { return len(app.Query(selector)) == 1 }

// TestTemplates starts a rule from each template: Cloudflare takes it as it stands, and the form asks before a template replaces what was typed.
func TestTemplates(t *testing.T) {
	s := cftest.Demo()
	app := startZone(t, s, otherZone, 1000, false)
	for i, id := range []string{"country", "login", "leaked", "admin", "agent", "hotlink", "xmlrpc", "tor"} {
		app.WaitFor("id:add", wait)
		app.Press("id:add")
		app.WaitFor("id:templates", wait)
		app.Press("id:templates")
		app.WaitFor("id:template-"+id, wait)
		app.Press("id:template-" + id)
		app.WaitUntil(wait, func() bool { return alone(app, "id:form-save") && app.Enabled("id:form-save") })
		app.Press("id:form-save")
		app.WaitForGone("id:rule-page", wait)
		if got := rules(t, s, otherZone).Rules; len(got) != i+1 || got[i].Description == "" || got[i].Action == "" {
			t.Fatalf("%s made %+v", id, got)
		}
	}
	if got := rules(t, s, otherZone).Rules[1]; got.Expression != `http.host eq "example.com" and http.request.uri.path eq "/login"` || got.Action != firewall.ManagedChallenge {
		t.Errorf("the rule for a sign-in page is %+v", got)
	}
	if got := rules(t, s, otherZone).Rules[0]; strings.Contains(got.Expression, "XX") {
		t.Errorf("the country to fill in is one that visitors have: %s", got.Expression)
	}
	app.Press("id:add")
	app.WaitFor("id:templates", wait)
	app.Type("id:form-name", "Mine")
	app.Press("id:templates")
	app.WaitFor("id:template-tor", wait)
	app.Press("id:template-tor")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("text:/T1/", wait)

	app = startZone(t, s, otherZone, 1000, false)
	app.WaitFor("id:add", wait)
	app.Press("text:Rate limits")
	app.WaitFor("id:no-limits", wait)
	app.Press("id:add")
	app.WaitFor("id:templates", wait)
	app.Press("id:templates")
	app.WaitFor("id:template-login", wait)
	app.Press("id:template-login")
	app.WaitUntil(wait, func() bool { return alone(app, "id:form-save") && app.Enabled("id:form-save") })
	app.Press("id:form-save")
	app.WaitForGone("id:rule-page", wait)
	app.WaitFor("text:Limit login attempts", wait)
}

// TestRefusedRule keeps the page and what it holds, with Cloudflare's reason.
func TestRefusedRule(t *testing.T) {
	app := start(t, cftest.Demo())
	app.WaitFor("text:Uptime checks", 5*time.Second)
	app.Press("text:Uptime checks")
	app.WaitFor("id:rule-page", 5*time.Second)

	app.Type("id:expression", `(`)
	app.Press("id:form-save")
	app.WaitFor("text:/parse error/", 5*time.Second)
	app.Press("label:Back")
	app.Press("id:confirm-action")
	app.WaitForGone("id:rule-page", 5*time.Second)
}

// TestBack asks before the system's ways back lose what was typed, and not when nothing was.
func TestBack(t *testing.T) {
	ways := map[string]struct {
		env  core.Environment
		back func(app *nsgotest.App)
	}{
		"escape": {core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}, (*nsgotest.App).Back},
		"phone":  {core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "en-US"}, (*nsgotest.App).Back},
		"header": {core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, Locale: "en-US"}, func(app *nsgotest.App) { app.HeaderBack("id:rule-page") }},
	}
	for name, way := range ways {
		t.Run(name, func(t *testing.T) {
			app := nsgotest.Start(t, func(*core.Scope) core.Node {
				return firewall.View{Session: cftest.Demo().Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com"}
			}, nsgotest.Size(390, 760), nsgotest.Environment(way.env))
			app.WaitFor("text:Uptime checks", 5*time.Second)
			app.Press("text:Uptime checks")
			app.WaitFor("id:rule-page", 5*time.Second)
			way.back(app)
			app.WaitForGone("id:rule-page", 5*time.Second)
			app.Press("text:Uptime checks")
			app.WaitFor("id:rule-page", 5*time.Second)
			app.Type("id:form-name", " today")
			way.back(app)
			app.WaitFor("id:confirm-action", 5*time.Second)
			app.Press("id:confirm-cancel")
			app.WaitForGone("id:confirm-action", 5*time.Second)
			if !app.Exists("id:rule-page") {
				t.Fatal("the page is gone with what was typed")
			}
			way.back(app)
			app.Press("id:confirm-action")
			app.WaitForGone("id:rule-page", 5*time.Second)
		})
	}
}

// TestEditStale saves from rules read before a change made elsewhere: what the user left alone keeps that change, and what both changed is not overwritten.
func TestEditStale(t *testing.T) {
	s := cftest.Demo()
	c := firewall.NewClient(s.Session())
	app := start(t, s)
	app.WaitFor("text:Sign-in from unusual networks", 5*time.Second)
	id := rules(t, s, cftest.ZoneID).Rules[2].ID
	elsewhere := func(expression string) {
		t.Helper()
		if _, err := c.EditRule(t.Context(), cftest.ZoneID, id, func(r *firewall.Rule) error { r.Expression = expression; r.Action = firewall.Block; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	app.Press("text:Sign-in from unusual networks")
	app.WaitFor("id:rule-page", 5*time.Second)
	elsewhere("ssl")
	app.Clear("id:form-name")
	app.Type("id:form-name", "Sign-in")
	app.Press("id:form-save")
	app.WaitForGone("id:rule-page", 5*time.Second)
	if r := rules(t, s, cftest.ZoneID).Rules[2]; r.Description != "Sign-in" || r.Expression != "ssl" || r.Action != firewall.Block {
		t.Fatalf("the rule is now %+v", r)
	}
	app.Press("text:Sign-in")
	app.WaitFor("id:rule-page", 5*time.Second)
	elsewhere("not ssl")
	app.Clear("id:expression")
	app.Type("id:expression", "http.host eq")
	app.Press("id:form-save")
	app.WaitFor("text:/changed elsewhere/", 5*time.Second)
	if r := rules(t, s, cftest.ZoneID).Rules[2]; r.Expression != "not ssl" {
		t.Fatalf("the newer expression was overwritten: %+v", r)
	}
}

// TestAccessStale does the same for a rule of an address.
func TestAccessStale(t *testing.T) {
	s := cftest.Demo()
	c := firewall.NewClient(s.Session())
	app := start(t, s)
	app.Press("text:IP access")
	app.WaitFor("text:203.0.113.0/24", 5*time.Second)
	office := func() firewall.AccessRule {
		t.Helper()
		list, err := c.AccessRules(t.Context(), cftest.ZoneID)
		if err != nil {
			t.Fatal(err)
		}
		return list[slices.IndexFunc(list, func(r firewall.AccessRule) bool { return r.Value == "203.0.113.0/24" })]
	}
	id := office().ID
	if err := c.EditAccess(t.Context(), cftest.ZoneID, id, func(r *firewall.AccessRule) error { r.Mode = firewall.Block; return nil }); err != nil {
		t.Fatal(err)
	}
	app.Press("text:203.0.113.0/24")
	app.Type("id:access-notes", " closed")
	app.Press("id:access-form-submit")
	app.WaitForGone("id:access-form", 5*time.Second)
	if r := office(); r.Mode != firewall.Block || r.Notes != "Office closed" {
		t.Fatalf("the rule is now %+v", r)
	}
}

// TestBusy holds the other rules' switches and moves while a change is on its way, which would do nothing.
func TestBusy(t *testing.T) {
	s := cftest.Demo()
	free := make(chan struct{})
	held := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPatch {
			<-free
		}
		return s.RoundTrip(r)
	})}})
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return firewall.View{Session: held, ZoneID: cftest.ZoneID} }, nsgotest.Size(1000, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("text:Uptime checks", 5*time.Second)
	list := rules(t, s, cftest.ZoneID).Rules
	other := "id:rule-" + list[1].ID
	app.Press("id:rule-" + list[0].ID + " >> id:rule-enabled")
	if app.Enabled(other + " >> id:rule-enabled") {
		t.Error("another rule's switch can be pressed")
	}
	app.Press(other + " >> id:rule-menu")
	if app.Enabled("id:rule-up") || app.Enabled("id:rule-down") {
		t.Error("another rule can be moved")
	}
	close(free)
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:rule-up") })
	app.Press("id:rule-up")
	app.WaitUntil(5*time.Second, func() bool { return rules(t, s, cftest.ZoneID).Rules[0].ID == list[1].ID })
}

type roundTrip func(r *http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestUnnamed calls a rule without a name by its number, also in the question before it is deleted.
func TestUnnamed(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s)
	app.WaitFor("text:Uptime checks", 5*time.Second)
	row := "id:rule-" + rules(t, s, cftest.ZoneID).Rules[3].ID
	app.Find(row + " >> label:Enable rule 4")
	app.Press(row + " >> id:rule-menu")
	app.Press("id:rule-delete")
	app.WaitFor("text:Delete rule 4?", 5*time.Second)
}

func TestSkipForm(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s)
	app.WaitFor("text:Uptime checks", 5*time.Second)
	app.Press("text:Uptime checks")
	app.WaitFor("id:skip-rest", 5*time.Second)
	app.Press("id:skip-rest")
	app.Press("id:skip-bic")
	app.Press("id:skip-log")
	app.Press("id:form-save")
	app.WaitForGone("id:rule-page", 5*time.Second)
	got := rules(t, s, cftest.ZoneID).Rules[0].Skip
	if got.Rest || got.Quiet || !slices.Equal(got.Phases, []string{firewall.RateLimiting}) || !slices.Equal(got.Products, []string{"bic"}) {
		t.Fatalf("the rule skips %+v", got)
	}
}

func TestEnableMoveDelete(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s)
	app.WaitFor("text:Uptime checks", 5*time.Second)
	first := rules(t, s, cftest.ZoneID).Rules[0].ID
	row := "id:rule-" + first
	app.Press(row + " >> id:rule-enabled")
	app.WaitUntil(5*time.Second, func() bool { return !rules(t, s, cftest.ZoneID).Rules[0].Enabled })
	app.Settle()
	app.Press(row + " >> id:rule-menu")
	app.Press("id:rule-down")
	app.WaitUntil(5*time.Second, func() bool { return rules(t, s, cftest.ZoneID).Rules[1].ID == first })
	app.Settle()
	app.Press(row + " >> id:rule-menu")
	app.Press("id:rule-delete")
	app.Press("id:confirm-action")
	app.WaitForGone("text:Uptime checks", 5*time.Second)
}

func TestAccess(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s)
	app.Press("text:IP access")
	app.WaitFor("text:203.0.113.0/24", 5*time.Second)
	app.Press("id:add")
	app.Type("id:access-value", "192.0.2.0/20")
	app.WaitFor("text:/ranges of/", 5*time.Second)
	if app.Enabled("id:access-form-submit") {
		t.Fatal("a range of the wrong size can be saved")
	}
	app.Clear("id:access-value")
	app.Type("id:access-value", "as64499")
	app.WaitFor("text:ASN AS64499", 5*time.Second)
	app.Press("id:access-form-submit")
	app.WaitForGone("id:access-form", 5*time.Second)
	app.WaitFor("text:AS64499", 5*time.Second)
	app.Press("text:AS64499")
	app.Press("id:access-delete")
	app.Press("id:confirm-action")
	app.WaitForGone("text:AS64499", 5*time.Second)
	app.Press("text:2001:db8:5a::17")
	app.WaitFor("id:access-info", 5*time.Second)
	if app.Exists("id:access-delete") {
		t.Fatal("the account's rule can be deleted from the zone")
	}
}

func TestLimits(t *testing.T) {
	app := start(t, cftest.Demo())
	app.Press("text:Rate limits")
	app.WaitFor("text:300 requests in 1 minute", 5*time.Second)
	// The plan's rules are all there.
	if app.WaitFor("text:The plan allows 2 rules.", 5*time.Second); app.Enabled("id:add") {
		t.Fatal("a third rule is offered")
	}
}

// TestTabsLoadOnce shows one tab after another, none of which loads the ones shown before again.
func TestTabsLoadOnce(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s)
	asked := func(path string) int {
		n := 0
		for _, r := range s.Requests() {
			if strings.HasPrefix(r, "GET ") && strings.Contains(r, path) {
				n++
			}
		}
		return n
	}
	app.Press("text:Rate limits")
	app.WaitFor("text:300 requests in 1 minute", 5*time.Second)
	app.Press("text:IP access")
	app.WaitFor("text:203.0.113.0/24", 5*time.Second)
	// The list has more than one page to ask for.
	pages := asked("firewall/access_rules/rules")
	app.Press("text:Events")
	app.WaitFor("id:count-challenge", 5*time.Second)
	if n := asked("rulesets/phases/http_ratelimit/entrypoint"); n != 1 {
		t.Errorf("the rate limits were asked for %d times", n)
	}
	if n := asked("firewall/access_rules/rules"); n != pages {
		t.Errorf("the access rules were asked for %d times, not %d", n, pages)
	}
}

// TestScoreLimit shows a limit on the score a response's header gives, which has no number of requests.
func TestScoreLimit(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/rulesets/phases/{phase}/entrypoint", func(r *cftest.Request) cftest.Response {
		if r.PathValue("phase") != "http_ratelimit" {
			return cftest.Refuse(http.StatusNotFound, 10003, "none")
		}
		return cftest.Result(map[string]any{"id": "x", "name": "default", "kind": "zone", "phase": "http_ratelimit", "version": "1", "last_updated": time.Now(), "rules": []any{map[string]any{"id": "y", "version": "1", "last_updated": time.Now(), "enabled": true,
			"description": "Costly", "action": "block", "expression": "ssl", "ratelimit": map[string]any{"characteristics": []string{"cf.colo.id", "ip.src"}, "period": 60, "score_per_period": 400, "score_response_header_name": "x-score", "mitigation_timeout": 600}}}})
	})
	app := start(t, s)
	app.Press("text:Rate limits")
	app.WaitFor("text:Score of 400 in 1 minute", 5*time.Second)
	app.Press("text:Costly")
	app.WaitFor("id:rule-page", 5*time.Second)
	if most, header := app.Find("id:limit-most").Text, app.Find("id:limit-header").Text; most != "400" || header != "x-score" {
		t.Fatalf("the form has a score of %q from %q", most, header)
	}
	app.Press("label:Back")
	app.WaitForGone("id:rule-page", 5*time.Second)
}

func TestEvents(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s)
	app.Press("text:Events")
	app.WaitFor("id:count-challenge", 5*time.Second)
	if app.Exists("id:counted-loaded") {
		t.Fatal("Cloudflare's own counts are called partial")
	}
	app.Press("id:count-challenge")
	app.WaitForGone("text:GET /admin/setup.php", 5*time.Second)
	app.WaitFor("id:event >> text:GET / >> nth=0", 5*time.Second)
	app.Press("id:event >> text:GET / >> nth=0")
	app.WaitFor("id:event-info", 5*time.Second)
	if got := app.Find("id:event-request").Text; got != "GET example.com/" {
		t.Fatalf("the request is %q", got)
	}
}

// TestOlderEvents asks for the events before the last one as the list nears its end.
func TestOlderEvents(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s)
	app.Press("text:Events")
	app.WaitFor("text:GET /admin/setup.php >> nth=0", 5*time.Second)
	asked := func() int {
		n := 0
		for _, r := range s.Requests() {
			if r == "POST /graphql" {
				n++
			}
		}
		return n
	}
	app.WaitUntil(5*time.Second, func() bool { return asked() == 2 })
	for want := 3; want <= 4; want++ {
		app.Scroll("id:event", 4000)
		app.WaitUntil(5*time.Second, func() bool { return asked() == want })
		app.Settle()
	}
	app.Scroll("id:event", 4000)
	app.Settle()
	if n := asked(); n != 4 {
		t.Fatalf("260 events took %d requests besides the first two", n-2)
	}
}

// TestCrowdedSecond goes on past a second with more events than one answer holds, and says that some are missing.
func TestCrowdedSecond(t *testing.T) {
	s := cftest.Demo()
	burst := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	var events []map[string]any
	add := func(at time.Time, path string, n int) {
		for range n {
			events = append(events, map[string]any{"action": "block", "clientIP": "192.0.2.1", "datetime": at, "clientRequestPath": path, "clientRequestHTTPMethodName": "GET", "rayName": fmt.Sprintf("8f%014x", len(events))})
		}
	}
	add(burst.Add(time.Minute), "/after", 1)
	add(burst, "/burst", 150)
	add(burst.Add(-time.Minute), "/before", 1)
	s.HandleGraphQL("firewallEventsAdaptive", func(r *cftest.Request) cftest.Response {
		var in struct {
			Variables struct{ Since, Until time.Time }
		}
		r.Decode(&in)
		found := []map[string]any{}
		for _, e := range events {
			if at := e["datetime"].(time.Time); !at.After(in.Variables.Until) && !at.Before(in.Variables.Since) && len(found) < firewall.EventLimit {
				found = append(found, e)
			}
		}
		zone := map[string]any{"firewallEventsAdaptive": found}
		if strings.Contains(string(r.Body), "AdaptiveGroups") {
			zone = map[string]any{"firewallEventsAdaptiveGroups": []any{}}
		}
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"zones": []any{zone}}}, "errors": nil})
		return cftest.Raw("application/json", body)
	})
	app := start(t, s)
	app.Press("text:Events")
	app.WaitFor("text:GET /after", 5*time.Second)
	for range 3 {
		// The list has nowhere to scroll until the next page is in it.
		app.WaitUntil(5*time.Second, func() bool {
			list := app.Find("id:event").Children[0]
			return app.Exists("text:GET /before") || list.Offset.Y < list.Content.Height-list.Frame.Size.Height
		})
		if !app.Exists("text:GET /before") {
			app.Scroll("id:event", 8000)
		}
	}
	app.WaitFor("text:GET /before", 5*time.Second)
	app.WaitFor("id:crowded", 5*time.Second)
}

// TestComplete finishes a field's name from the list.
func TestComplete(t *testing.T) {
	app := startZone(t, cftest.Demo(), otherZone, 1000, false)
	app.WaitFor("id:no-rules", 5*time.Second)
	app.Press("id:add")
	app.WaitFor("id:rule-page", 5*time.Second)
	app.Type("id:expression", "http.request.uri.pa")
	app.WaitFor("text:http.request.uri.path >> nth=0", 5*time.Second)
	app.Key("Enter")
	app.Settle()
	app.Press("id:form-save")
	app.WaitForGone("id:rule-page", 5*time.Second)
	app.WaitFor("text:/^http.request.uri.path/", 5*time.Second)
}

// TestCompletionLanguage says in the user's language what the names in the list are.
func TestCompletionLanguage(t *testing.T) {
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return firewall.View{Session: cftest.Demo().Session(), ZoneID: otherZone, ZoneName: "example.com"}
	}, nsgotest.Size(1000, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans"}))
	app.WaitFor("id:no-rules", 5*time.Second)
	app.Press("id:add")
	app.WaitFor("id:rule-page", 5*time.Second)
	app.Type("id:expression", "l")
	for _, kind := range []string{"函数", "运算符"} {
		app.WaitFor("text:"+kind+" >> nth=0", 5*time.Second)
	}
	app.Type("id:expression", "ow http.")
	app.WaitFor("text:字段 >> nth=0", 5*time.Second)
}

// TestEventsWithoutCounts counts the events at hand on a plan whose counts Cloudflare refuses.
func TestEventsWithoutCounts(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /zones/{zone}/rulesets/phases/{phase}/entrypoint", func(*cftest.Request) cftest.Response { return cftest.Refuse(http.StatusNotFound, 10003, "none") })
	s.Handle("POST /graphql", func(r *cftest.Request) cftest.Response {
		if strings.Contains(string(r.Body), "AdaptiveGroups") {
			return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"zone does not have access to the path"}]}`))
		}
		events := []map[string]any{{"action": "block", "clientIP": "192.0.2.1", "datetime": time.Now(), "rayName": "a"}, {"action": "log", "clientIP": "192.0.2.2", "datetime": time.Now(), "rayName": "b"}}
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"zones": []any{map[string]any{"firewallEventsAdaptive": events}}}}})
		return cftest.Raw("application/json", body)
	})
	app := start(t, s)
	app.Press("text:Events")
	app.WaitFor("text:Block 1", 5*time.Second)
	app.WaitFor("text:In the 2 newest events", 5*time.Second)
}

// TestNoZone does not take a request that led nowhere for a zone without rules.
func TestNoZone(t *testing.T) {
	if set, err := firewall.NewClient(cftest.Demo().Session()).CustomRules(t.Context(), ""); err == nil {
		t.Errorf("no zone has %v", set)
	}
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	const path = "GET /zones/{zone}/rulesets/phases/{phase}/entrypoint"
	s.Handle(path, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s)
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	s.Handle(path, func(*cftest.Request) cftest.Response { return cftest.Refuse(http.StatusNotFound, 10003, "none") })
	app.Press("id:retry")
	app.WaitFor("id:no-rules", 5*time.Second)
}

func TestPhone(t *testing.T) {
	app := startZone(t, cftest.Demo(), cftest.ZoneID, 390, false)
	app.WaitFor("text:Uptime checks", 5*time.Second)
	if app.Exists("text:Expression") {
		t.Fatal("the columns' titles show on a phone")
	}
}

// TestLookLimit saves the form of a new rate limiting rule as a small plan and a large one have it.
func TestLookLimit(t *testing.T) {
	for _, plan := range []string{"free", "business", "enterprise"} {
		for name, width := range map[string]core.Points{"": 1000, "phone-": 390} {
			t.Run(name+plan, func(t *testing.T) {
				app := startZone(t, demoOn(plan), otherZone, width, false)
				app.Press("text:Rate limits")
				app.WaitFor("id:no-limits", wait)
				app.Press("id:add")
				app.WaitFor("id:rule-page", wait)
				app.Type("id:form-name", "Failed sign-ins")
				app.Type("id:expression", `http.request.uri.path eq "/login"`)
				app.Type("id:limit-most", "5")
				if plan != "free" {
					app.Press("id:limit-counts")
					app.Type("id:limit-counting", `http.request.uri.path eq "/login" and http.response.code eq 401`)
				}
				if plan == "enterprise" {
					app.Press("id:limit-by")
					app.WaitFor("role:option >> text:Other", wait)
					app.Press("role:option >> text:Other")
					app.WaitFor("id:limit-keys", wait)
				}
				app.Press("id:form-name")
				app.Advance(time.Second)
				app.Screenshot(name + "limit-new-" + plan)
			})
		}
	}
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width core.Points
		dark  bool
	}{"": {1000, false}, "phone-": {390, false}, "dark-": {1000, true}} {
		t.Run(name, func(t *testing.T) {
			app := startZone(t, cftest.Demo(), cftest.ZoneID, look.width, look.dark)
			shot := func(wait, as string) {
				t.Helper()
				app.WaitFor(wait, 5*time.Second)
				app.Advance(time.Second)
				app.Screenshot(name + as)
			}
			shot("text:Uptime checks", "rules")
			app.Press("id:add")
			app.WaitFor("id:rule-page", 5*time.Second)
			app.Press("id:templates")
			shot("id:template-country", "templates")
			app.Press("id:template-admin")
			shot("text:/192.0.2.1/", "from-template")
			app.Press("label:Back")
			app.WaitForGone("id:rule-page", 5*time.Second)
			app.Press("id:add")
			app.WaitFor("id:rule-page", 5*time.Second)
			app.Type("id:form-name", "Uploads")
			app.Type("id:expression", `http.request.method eq "POST" and http.request.uri.`)
			shot("id:rule-page", "complete")
			app.Press("label:Back")
			app.Advance(time.Second)
			app.Press("id:confirm-action")
			app.WaitForGone("id:rule-page", 5*time.Second)
			app.Press("text:Uptime checks")
			shot("id:skip-rest", "rule")
			app.Press("label:Back")
			app.Advance(time.Second)
			app.Press("text:IP access")
			shot("text:203.0.113.0/24", "access")
			app.Press("text:203.0.113.0/24")
			shot("id:access-form", "access-edit")
			app.Press("id:access-form-cancel")
			app.Advance(time.Second)
			app.Press("text:Rate limits")
			shot("id:limits-full", "limits")
			app.Press("text:Sign-in attempts")
			shot("id:rule-page", "limit")
			app.Press("label:Back")
			app.WaitForGone("id:rule-page", 5*time.Second)
			app.Press("id:tab-managed")
			shot("id:exceptions", "managed")
			app.Press("id:set-4814384a9e5d4991b9815dcfc25d2f1f")
			app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:configure") && app.Enabled("id:configure") })
			app.Press("id:configure")
			shot("id:set-form", "managed-owasp")
			app.Press("id:set-form-cancel")
			app.WaitForGone("id:set-form", 5*time.Second)
			app.Press("id:set-page >> label:Back")
			app.WaitForGone("id:set-page", 5*time.Second)
			app.Press("id:set-efb7b8c949ac4650a09736fc376e9aee")
			shot("text:/Script Tag/", "managed-set")
			app.Press("text:/Script Tag/")
			shot("id:managed-form", "managed-rule")
			app.Press("id:managed-form-cancel")
			app.WaitForGone("id:managed-form", 5*time.Second)
			app.Press("id:set-page >> label:Back")
			app.WaitForGone("id:set-page", 5*time.Second)
			app.Press("text:Payment provider's callbacks")
			app.WaitFor("id:excepted", 5*time.Second)
			app.Type("id:search", "log4j")
			shot("id:found", "managed-exception")
			app.Press("id:exception-page >> label:Back")
			app.WaitForGone("id:exception-page", 5*time.Second)
			app.Press("id:tab-bots")
			shot("id:ai-training", "bots")
			app.Press("id:tab-events")
			app.WaitFor("id:count-challenge", 5*time.Second)
			shot("text:GET /admin/setup.php >> nth=0", "events")
			app.Press("id:event >> text:GET /admin/setup.php >> nth=0")
			shot("id:event-info", "event")
			app.Press("id:show-only")
			shot("id:only-clientIP", "event-only")
			app.Press("id:only-clientIP")
			app.WaitFor("id:filtered-clientIP", 5*time.Second)
			shot("id:event", "events-filtered")
			app.Press("id:filter")
			shot("id:filter-form", "events-filter")
			app.Press("id:filter-form-cancel")
			app.WaitForGone("id:filter-form", 5*time.Second)
			app.Press("id:filtered-access")
			shot("id:access-form", "events-access")
			app.Press("id:access-form-cancel")
			app.WaitForGone("id:access-form", 5*time.Second)
			app.Press("id:filtered-clientIP")
			app.WaitForGone("id:filtered-clientIP", 5*time.Second)
			app.Press("id:by-rule")
			shot("id:top", "events-top")
		})
	}
}

// TestRuleActions does from the row itself what its switch and its menu do, which VoiceOver on a phone does not reach inside it.
func TestRuleActions(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s)
	app.WaitFor("text:Uptime checks", 5*time.Second)
	first := rules(t, s, cftest.ZoneID).Rules[0].ID
	row := "id:rule-" + first
	app.Find(row + " >> role:button More for Uptime checks")
	app.AccessibilityAction(row, "Turn off")
	app.WaitUntil(5*time.Second, func() bool { return !rules(t, s, cftest.ZoneID).Rules[0].Enabled })
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled(row + " >> id:rule-enabled") })
	if label := app.Find(row).Props.Label; !strings.HasPrefix(label, "Uptime checks, Action Skip, ") || !strings.HasSuffix(label, ", Enabled Off") {
		t.Errorf("the row reads %q", label)
	}
	app.AccessibilityAction(row, "Move down")
	app.WaitUntil(5*time.Second, func() bool { return rules(t, s, cftest.ZoneID).Rules[1].ID == first })
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled(row + " >> id:rule-enabled") })
	app.AccessibilityAction(row, "Delete")
	app.WaitFor("text:Delete Uptime checks?", 5*time.Second)
}

// TestDeletedRuleFocus deletes a rule by the keyboard alone, which then goes on from the rule that took its place.
func TestDeletedRuleFocus(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s)
	app.WaitFor("text:Uptime checks", 5*time.Second)
	list := rules(t, s, cftest.ZoneID).Rules
	app.Focus("id:rule-" + list[0].ID + " >> id:rule-menu")
	app.Key("enter")
	app.WaitFor("id:rule-delete", 5*time.Second)
	app.Key("end")
	app.Key("enter")
	app.WaitFor("id:confirm-action", 5*time.Second)
	app.Focus("id:confirm-action")
	app.Key("enter")
	app.WaitForGone("id:rule-"+list[0].ID, 5*time.Second)
	app.WaitForGone("id:confirm", 5*time.Second)
	app.Advance(2 * time.Second)
	if next := app.Find("id:rule-" + list[1].ID); !next.Focused {
		t.Errorf("the focus is not on the next rule\n%s", app.Dump())
	}
}
