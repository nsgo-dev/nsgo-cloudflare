package firewall_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
)

// TestOlderEventsFail offers to ask again for older events that did not come, which the list itself asks for once, and asks by itself after a refresh.
func TestOlderEventsFail(t *testing.T) {
	s := cftest.Demo()
	now := time.Now().UTC()
	var events []map[string]any
	for i := range 130 {
		events = append(events, map[string]any{"action": "block", "clientIP": "192.0.2.1", "datetime": now.Add(-time.Duration(i+1) * time.Minute), "clientRequestPath": fmt.Sprintf("/%d", i), "clientRequestHTTPMethodName": "GET", "rayName": fmt.Sprintf("8f%014x", i)})
	}
	var failing atomic.Bool
	failing.Store(true)
	s.HandleGraphQL("firewallEventsAdaptive", func(r *cftest.Request) cftest.Response {
		var in struct {
			Variables struct{ Since, Until time.Time }
		}
		r.Decode(&in)
		if strings.Contains(string(r.Body), "AdaptiveGroups") {
			return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"zones":[{"firewallEventsAdaptiveGroups":[]}]}},"errors":null}`))
		}
		found := slices.DeleteFunc(slices.Clone(events), func(e map[string]any) bool { return e["datetime"].(time.Time).After(in.Variables.Until) })
		if len(found) < len(events) && failing.Load() {
			return cftest.Refuse(http.StatusInternalServerError, 1, "Try later")
		}
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"zones": []any{map[string]any{"firewallEventsAdaptive": found[:min(len(found), firewall.EventLimit)]}}}}, "errors": nil})
		return cftest.Raw("application/json", body)
	})
	for name, again := range map[string]string{"retry": "id:try-again", "refresh": "id:refresh"} {
		t.Run(name, func(t *testing.T) {
			failing.Store(true)
			app := start(t, s)
			app.Press("text:Events")
			app.WaitFor("text:GET /0", wait)
			app.Scroll("id:event", 8000)
			app.WaitFor("id:trouble", 30*time.Second)
			failing.Store(false)
			app.Press(again)
			app.WaitForGone("id:trouble", 30*time.Second)
			// The list has nowhere to scroll until the older events are in it.
			app.WaitUntil(wait, func() bool {
				list := app.Find("id:event").Children[0]
				return list.Offset.Y < list.Content.Height-list.Frame.Size.Height
			})
			app.Scroll("id:event", 8000)
			app.WaitFor("text:GET /129", wait)
		})
	}
}

// TestEventParts narrows the events and their counts to those with a value, and counts them by it, as Cloudflare and as the events at hand do.
func TestEventParts(t *testing.T) {
	s := cftest.Demo()
	c := firewall.NewClient(s.Session())
	q := firewall.EventQuery{Since: time.Now().Add(-24 * time.Hour), Until: time.Now()}
	for _, by := range firewall.EventParts {
		top, err := c.TopEvents(t.Context(), cftest.ZoneID, q, by)
		if err != nil || len(top) == 0 || top[0].Value == "" || !slices.IsSortedFunc(top, func(a, b firewall.EventShare) int { return b.Count - a.Count }) {
			t.Fatalf("TopEvents by %s = %+v, %v", by, top, err)
		}
		narrow := q.With(by, top[0].Value)
		list, err := c.Events(t.Context(), cftest.ZoneID, narrow)
		if err != nil || len(list) != min(top[0].Count, firewall.EventLimit) || slices.ContainsFunc(list, func(e firewall.Event) bool { return e.Part(by) != top[0].Value }) {
			t.Fatalf("%d events with %s %s of %d, %v", len(list), by, top[0].Value, top[0].Count, err)
		}
		if got := firewall.TopOf(list, by); len(got) != 1 || got[0] != (firewall.EventShare{Value: top[0].Value, Count: len(list)}) {
			t.Errorf("TopOf by %s = %+v", by, got)
		}
		counts, err := c.EventCounts(t.Context(), cftest.ZoneID, narrow)
		sum := 0
		for _, n := range counts {
			sum += n.Count
		}
		if err != nil || sum != top[0].Count {
			t.Errorf("the counts with one %s add up to %d, not %d, %v", by, sum, top[0].Count, err)
		}
		if narrow.With(by, "") != q {
			t.Errorf("taking %s away again leaves %+v", by, narrow.With(by, ""))
		}
	}
	// A value with quotes stays a value.
	if list, err := c.Events(t.Context(), cftest.ZoneID, q.With(firewall.ByPath, `/"}) { x } #`)); err != nil || len(list) != 0 {
		t.Errorf("a path of nothing: %d events, %v", len(list), err)
	}
}

func openEvents(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	app := startZone(t, s, cftest.ZoneID, width, false)
	app.Press("id:tab-events")
	app.WaitFor("id:event", wait)
	return app
}

// TestFilterEvents goes from an event to the ones of its address, and from there to a rule that blocks it.
func TestFilterEvents(t *testing.T) {
	s := cftest.Demo()
	app := openEvents(t, s, 1000)
	app.Press("id:event >> text:203.0.113.77 >> nth=0")
	app.WaitFor("id:show-only", wait)
	app.Press("id:show-only")
	app.WaitFor("id:only-clientIP", wait)
	app.Press("id:only-clientIP")
	app.WaitForGone("id:event-info", wait)
	app.WaitFor("id:filtered-clientIP", wait)
	const address, other = "203.0.113.77", "198.51.100.23"
	if !app.Exists("id:filtered-clientIP >> text:IP address " + address) {
		t.Fatal("the filter does not show the address")
	}
	app.WaitForGone("id:event >> text:"+other, wait)
	if !app.Exists("label:Remove filter IP address " + address) {
		t.Error("the filter does not say what a press on it does")
	}
	app.Press("id:filtered-access")
	app.WaitFor("id:access-form", wait)
	app.Type("id:access-notes", "Scans")
	app.Press("id:access-form-submit")
	app.WaitForGone("id:access-form", wait)
	list, err := firewall.NewClient(s.Session()).AccessRules(t.Context(), cftest.ZoneID)
	if err != nil || !slices.ContainsFunc(list, func(r firewall.AccessRule) bool {
		return r.Value == address && r.Mode == firewall.Block && r.Notes == "Scans"
	}) {
		t.Fatalf("no rule blocks %s: %+v, %v", address, list, err)
	}
	// The other tab has it too.
	app.Press("id:tab-access")
	app.WaitFor("text:Scans", wait)
	app.Press("id:tab-events")
	app.WaitFor("id:filtered-clientIP", wait)
	app.Press("id:filtered-clientIP")
	app.WaitForGone("id:filtered-clientIP", wait)
	app.WaitFor("id:event >> text:"+other+" >> nth=0", wait)
}

// TestFilterForm takes what a user types as Cloudflare writes it, and says what cannot stand in an event.
func TestFilterForm(t *testing.T) {
	app := openEvents(t, cftest.Demo(), 1000)
	app.Press("id:filter")
	app.WaitFor("id:filter-ip", wait)
	for field, test := range map[string]struct{ bad, says, good string }{
		"filter-ip":      {"example", "This is not an IP address.", " 2001:DB8:5A:0::17"},
		"filter-country": {"Germany", "Two letters, such as NL.", "de"},
		"filter-path":    {"login", "Starts with / and has no query.", "/login"},
		"filter-host":    {"https://example.com", "A host name alone, such as www.example.com.", "Example.com"},
	} {
		app.Type("id:"+field, test.bad)
		app.WaitFor("text:"+test.says, wait)
		if app.Enabled("id:filter-form-submit") {
			t.Errorf("%s takes %s", field, test.bad)
		}
		fill(app, "id:"+field, test.good)
		app.WaitForGone("text:"+test.says, wait)
	}
	app.Press("id:filter-form-submit")
	app.WaitForGone("id:filter-form", wait)
	for part, text := range map[string]string{"clientIP": "IP address 2001:db8:5a::17", "clientCountryName": "Country DE", "clientRequestPath": "Path /login", "clientRequestHTTPHost": "Host example.com"} {
		if !app.Exists("id:filtered-" + part + " >> text:" + text) {
			t.Errorf("no filter reads %q", text)
		}
	}
	app.WaitFor("text:POST /login >> nth=0", wait)
	app.WaitForGone("text:GET /shop/items", wait)
	app.Press("id:filtered-clientIP")
	app.Press("id:filtered-clientCountryName")
	app.Press("id:filtered-clientRequestPath")
	app.WaitFor("text:GET /shop/items >> nth=0", wait)
	// A rule is chosen by its name.
	app.Press("id:filter")
	app.WaitFor("id:filter-rule", wait)
	app.Press("id:filter-rule")
	app.WaitFor("role:option >> text:SQLi - Comment, benchmark", wait)
	app.Press("role:option >> text:SQLi - Comment, benchmark")
	app.Press("id:filter-form-submit")
	app.WaitFor("id:filtered-ruleId", wait)
	app.WaitForGone("text:POST /login", wait)
	app.WaitFor("text:GET /shop/items >> nth=0", wait)
}

// TestTopEvents counts by each part, and a press on one lists its events.
func TestTopEvents(t *testing.T) {
	s := cftest.Demo()
	app := openEvents(t, s, 360)
	for tab, row := range map[string]string{"by-ip": "top-198.51.100.23", "by-country": "top-T1", "by-path": "top-/login", "by-host": "top-example.com", "by-rule": "top-3e4c1f0b7d5a49c28f16b0a9d2e7c455"} {
		app.Press("id:" + tab)
		app.WaitFor("id:"+row, wait)
		if box := app.Find("id:" + row).Bounds(); box.Origin.X < 0 || box.Origin.X+box.Size.Width > 360 {
			t.Errorf("%s is at %v", row, box)
		}
	}
	if app.Exists("id:top-loaded") {
		t.Error("Cloudflare's own counts are called partial")
	}
	app.Press("id:by-rule")
	app.WaitFor("text:SQLi - Comment, benchmark", wait)
	app.Press("text:SQLi - Comment, benchmark")
	app.WaitFor("id:filtered-ruleId", wait)
	app.WaitFor("text:GET /shop/items >> nth=0", wait)
	app.WaitForGone("text:POST /login", wait)
	app.Press("id:by-path")
	app.WaitFor("id:top-/shop/items", wait)
	app.WaitForGone("id:top-/login", wait)
	s.Handle("POST /graphql", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app.Press("id:by-ip")
	app.WaitFor("text:/Authentication error/", wait)
}

// TestTopWithoutCounts counts the events at hand on a plan whose counts Cloudflare refuses.
func TestTopWithoutCounts(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /graphql", func(r *cftest.Request) cftest.Response {
		if strings.Contains(string(r.Body), "AdaptiveGroups") {
			return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"zone does not have access to the path"}]}`))
		}
		events := []map[string]any{}
		for i, address := range []string{"192.0.2.1", "192.0.2.2", "192.0.2.1"} {
			events = append(events, map[string]any{"action": "block", "clientIP": address, "datetime": time.Now(), "rayName": strconv.Itoa(i)})
		}
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"zones": []any{map[string]any{"firewallEventsAdaptive": events}}}}})
		return cftest.Raw("application/json", body)
	})
	app := openEvents(t, s, 1000)
	app.Press("id:by-ip")
	app.WaitFor("id:top-192.0.2.1", wait)
	app.WaitFor("id:top-loaded", wait)
	if !app.Exists("label:192.0.2.1, 2") || !app.Exists("label:192.0.2.2, 1") {
		t.Error("the addresses are not read out with their counts")
	}
	app.Press("id:by-rule")
	app.WaitFor("id:no-top", wait)
}

// TestTopWithoutEvents says why there are no events to count instead, rather than that there are none.
func TestTopWithoutEvents(t *testing.T) {
	s := cftest.Demo()
	var refuse atomic.Bool
	refuse.Store(true)
	s.Handle("POST /graphql", func(r *cftest.Request) cftest.Response {
		if strings.Contains(string(r.Body), "AdaptiveGroups") {
			return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"zone does not have access to the path"}]}`))
		}
		if refuse.Load() {
			return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"cannot request data older than 1d"}]}`))
		}
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"zones":[{"firewallEventsAdaptive":[]}]}}}`))
	})
	app := startZone(t, s, cftest.ZoneID, 1000, false)
	app.Press("id:tab-events")
	app.WaitFor("text:/older than 1d/", wait)
	app.Press("id:by-ip")
	app.WaitUntil(wait, func() bool { return app.Exists("id:no-top") || app.Exists("text:/older than 1d/") })
	app.Settle()
	if app.Exists("id:no-top") || !app.Exists("text:/older than 1d/") {
		t.Fatal("events that did not come pass for none")
	}
	refuse.Store(false)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("id:no-top", wait)
}

// history answers for the events of a zone with n made up ones, a minute apart, the newest first, as many at once as Cloudflare does. older, unless nil, is asked before each page after the first.
func history(s *cftest.Server, events []map[string]any, older func(page int) *cftest.Response) {
	s.HandleGraphQL("firewallEventsAdaptive", func(r *cftest.Request) cftest.Response {
		var in struct {
			Variables struct{ Since, Until time.Time }
		}
		r.Decode(&in)
		if strings.Contains(string(r.Body), "AdaptiveGroups") {
			return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"zones":[{"firewallEventsAdaptiveGroups":[]}]}},"errors":null}`))
		}
		found := slices.DeleteFunc(slices.Clone(events), func(e map[string]any) bool { return e["datetime"].(time.Time).After(in.Variables.Until) })
		if len(found) < len(events) && older != nil {
			if no := older((len(events) - len(found)) / firewall.EventLimit); no != nil {
				return *no
			}
		}
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"zones": []any{map[string]any{"firewallEventsAdaptive": found[:min(len(found), firewall.EventLimit)]}}}}, "errors": nil})
		return cftest.Raw("application/json", body)
	})
}

// scans are n events, each at its own minute unless crowded, when they are all of one second but for the last ten.
func scans(n int, crowded bool) []map[string]any {
	now := time.Now().UTC().Truncate(time.Second)
	events := make([]map[string]any, n)
	for i := range events {
		at := now.Add(-time.Duration(i+1) * time.Minute)
		if crowded && i < n-10 {
			at = now.Add(-time.Minute)
		}
		events[i] = map[string]any{"action": "block", "clientIP": "192.0.2.1", "datetime": at, "clientRequestPath": fmt.Sprintf("/%d", i), "clientRequestQuery": "?token=letmein", "clientRequestHTTPMethodName": "GET", "userAgent": "=cmd()", "rayName": fmt.Sprintf("8f%014x", i)}
	}
	return events
}

// TestAllEvents reads every page, and goes past a second that has more events than Cloudflare gives.
func TestAllEvents(t *testing.T) {
	q := firewall.EventQuery{Since: time.Now().Add(-24 * time.Hour), Until: time.Now()}
	for _, crowded := range []bool{false, true} {
		s := cftest.Demo()
		history(s, scans(250, crowded), nil)
		var heard []int
		got, short, err := firewall.NewClient(s.Session()).AllEvents(t.Context(), cftest.ZoneID, q, func(n int) { heard = append(heard, n) })
		want := 250
		if crowded {
			want = firewall.EventLimit + 10
		}
		if err != nil || short != crowded || len(got) != want || !slices.IsSorted(heard) || heard[0] != firewall.EventLimit || heard[len(heard)-1] != want {
			t.Errorf("crowded %v: %d events, heard %v, %v", crowded, len(got), heard, err)
		}
	}
}

// TestExportCrowded says over the list that the file lacks events of a second that had too many.
func TestExportCrowded(t *testing.T) {
	s := cftest.Demo()
	history(s, scans(250, true), nil)
	app := openEvents(t, s, 1000)
	if app.Exists("id:crowded") {
		t.Fatal("the list came to the crowded second before the export")
	}
	app.Press("id:more")
	app.WaitFor("id:export-csv", wait)
	app.Press("id:export-csv")
	app.WaitUntil(wait, func() bool { return len(app.Saves) == 1 })
	if n := strings.Count(string(app.Saves[0].Data), "\n"); n != firewall.EventLimit+11 {
		t.Errorf("the file has %d lines", n)
	}
	app.WaitFor("id:crowded", wait)
}

// TestExportHolds has a console ask before an export on its way ends with the view.
func TestExportHolds(t *testing.T) {
	s, holds := cftest.Demo(), &kit.Holds{}
	answer := make(chan *cftest.Response)
	history(s, scans(250, false), func(int) *cftest.Response { return <-answer })
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.HoldsKey.Provide(cx, holds)
		return firewall.View{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com"}
	}, nsgotest.Size(1000, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	held := func() (yes bool) {
		app.Post(func() { yes = holds.Any() })
		app.Settle()
		return yes
	}
	app.Press("id:tab-events")
	app.WaitFor("id:event", wait)
	if held() {
		t.Error("the page holds something before the export")
	}
	app.Press("id:more")
	app.WaitFor("id:export-csv", wait)
	app.Press("id:export-csv")
	app.WaitFor("id:exporting", wait)
	if !held() {
		t.Error("the export would end without a question")
	}
	app.Press("id:export-stop")
	app.WaitForGone("id:exporting", wait)
	if held() {
		t.Error("an export that was stopped still holds the page")
	}
	close(answer)
}

// TestExportEvents saves also the events the list has not come to, says how far it is, and saves nothing when it is stopped or fails.
func TestExportEvents(t *testing.T) {
	s := cftest.Demo()
	reached, answer := make(chan struct{}, 9), make(chan *cftest.Response)
	history(s, scans(250, false), func(int) *cftest.Response { reached <- struct{}{}; return <-answer })
	app := openEvents(t, s, 1000)
	export := func() {
		app.Press("id:more")
		app.WaitFor("id:export-csv", wait)
		app.Press("id:export-csv")
		app.WaitFor("id:exporting", wait)
		<-reached
	}
	export()
	app.WaitFor("text:Exporting: 100 rows", wait)
	app.Press("id:export-stop")
	app.WaitForGone("id:exporting", wait)
	answer <- nil

	export()
	no := cftest.Refuse(http.StatusBadRequest, 1, "The range is too long")
	answer <- &no
	app.WaitFor("text:/The range is too long/", wait)
	app.WaitForGone("id:exporting", wait)
	if len(app.Saves) != 0 {
		t.Fatalf("an export that did not end saves %s", app.Saves[0].Name)
	}

	export()
	answer <- nil
	<-reached
	answer <- nil
	app.WaitUntil(wait, func() bool { return len(app.Saves) == 1 && !app.Exists("id:exporting") })
	save := app.Saves[0]
	if !strings.HasPrefix(save.Name, "firewall-events-example.com") || strings.Count(string(save.Data), "\n") != 251 {
		t.Errorf("%s has %d lines", save.Name, strings.Count(string(save.Data), "\n"))
	}
	if strings.Contains(string(save.Data), "letmein") || !strings.Contains(string(save.Data), "'=cmd()") {
		t.Error("the file has the query of an address, or a formula")
	}
	app.Press("id:tab-rules")
	app.Press("id:more")
	app.WaitFor("id:dashboard", wait)
	if app.Exists("id:export-csv") {
		t.Error("the rules' page exports events")
	}
}

// TestLookExport saves how an export of events looks while it goes on.
func TestLookExport(t *testing.T) {
	for _, width := range []core.Points{1000, 360} {
		s := cftest.Demo()
		answer := make(chan *cftest.Response)
		history(s, scans(250, false), func(int) *cftest.Response { return <-answer })
		app := openEvents(t, s, width)
		app.Press("id:more")
		app.WaitFor("id:export-csv", wait)
		app.Advance(time.Second)
		app.Screenshot(fmt.Sprintf("export-menu-%v", width))
		app.Press("id:export-csv")
		app.WaitFor("text:Exporting: 100 rows", wait)
		app.Advance(time.Second)
		app.Screenshot(fmt.Sprintf("exporting-%v", width))
		close(answer)
	}
}
