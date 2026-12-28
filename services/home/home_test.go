package home_test

import (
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
	"github.com/nsgo-dev/nsgo-cloudflare/services/home"
)

func TestMain(m *testing.M) {
	// An app's catalog decides which languages show; this one has both.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 20 * time.Second

// start shows the page over s, whose rows tell opened where they lead.
func start(t *testing.T, s *cftest.Server, width core.Points, locale string, opened *[]string) *nsgotest.App {
	t.Helper()
	v := home.View{Session: s.Session(), AccountID: cftest.AccountID}
	if opened != nil {
		v.Open = func(service, item string) { *opened = append(*opened, service+" "+item) }
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node { return v }, nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: locale}))
}

// asked are the requests that s got, without their queries.
func asked(s *cftest.Server) map[string]int {
	n := map[string]int{}
	for _, r := range s.Requests() {
		path, _, _ := strings.Cut(r, "?")
		n[path]++
	}
	return n
}

func TestClient(t *testing.T) {
	s := cftest.Demo()
	c, ctx := home.NewClient(s.Session()), t.Context()
	load, err := c.Workers(ctx, cftest.AccountID)
	if err != nil || load.Total.Requests == 0 || load.Total.Errors == 0 || len(load.Failing) == 0 {
		t.Fatalf("Workers = %+v, %v", load, err)
	}
	if !slices.IsSortedFunc(load.Failing, func(a, b home.Part) int { return int(b.Errors - a.Errors) }) {
		t.Errorf("the most errors are not first: %+v", load.Failing)
	}
	websites, err := c.Websites(ctx, cftest.AccountID)
	if err != nil || !slices.ContainsFunc(websites, func(w home.Website) bool {
		return w.Name == "launch.example.org" && w.Status == "pending" && !w.Active()
	}) {
		t.Fatalf("Websites = %+v, %v", websites, err)
	}
	load, err = c.Traffic(ctx, websites)
	if err != nil || len(load.Failing) != 1 || load.Failing[0].Name != "example.com" || load.Failing[0].Errors*50 > load.Total.Requests {
		t.Errorf("Traffic = %+v, %v", load, err)
	}
	all, err := c.Tunnels(ctx, cftest.AccountID)
	if err != nil || len(slices.DeleteFunc(all, func(t home.Tunnel) bool { return !t.Troubled() })) != 2 {
		t.Errorf("Tunnels = %+v, %v", all, err)
	}
	projects, err := c.Projects(ctx, cftest.AccountID)
	if err != nil || !slices.ContainsFunc(projects, func(p home.Project) bool { return p.Name == "acme-storefront" && p.Failed && !p.Deployed.IsZero() }) {
		t.Errorf("Projects = %+v, %v", projects, err)
	}
}

// TestTrafficMany asks for ten websites at once, as many as Cloudflare takes, and adds them all up.
func TestTrafficMany(t *testing.T) {
	s := cftest.Demo()
	var many []home.Website
	for i := range 23 {
		many = append(many, home.Website{ID: fmt.Sprintf("%032x", i), Name: fmt.Sprintf("%d.example", i), Status: "active"})
	}
	// Cloudflare answers in the order of the IDs, whatever the order they are asked in.
	many[11].ID, many[11].Name = cftest.ZoneID, "example.com"
	load, err := home.NewClient(s.Session()).Traffic(t.Context(), many)
	if err != nil || load.Total.Requests == 0 {
		t.Fatalf("Traffic = %+v, %v", load, err)
	}
	if len(load.Failing) != 1 || load.Failing[0].Name != "example.com" {
		t.Errorf("the errors are of %+v", load.Failing)
	}
	if n := asked(s)["POST /graphql"]; n != 3 {
		t.Errorf("it took %d requests for 23 websites", n)
	}
	if load, err := home.NewClient(s.Session()).Traffic(t.Context(), nil); err != nil || load.Total.Requests != 0 {
		t.Errorf("no websites have %+v, %v", load, err)
	}
}

// TestView leads to what needs a look, wide and on a phone, with six requests in all: one for the numbers of each kind and for each list, and one more to find the end of the tunnels.
func TestView(t *testing.T) {
	for _, width := range []core.Points{1000, 360} {
		s := cftest.Demo()
		var opened []string
		app := start(t, s, width, "en-US", &opened)
		for _, id := range []string{"id:workers-acme-api", "id:zones-" + cftest.ZoneID, "text:launch.example.org", "id:pages-acme-storefront", "text:home-lab"} {
			app.WaitFor(id, wait)
		}
		app.Settle()
		if total := len(s.Requests()); total != 6 {
			t.Errorf("it took %d requests: %v", total, s.Requests())
		}
		if app.Exists("text:ci-runner") {
			t.Error("a tunnel that never ran is among those with trouble")
		}
		for _, row := range app.Query("role:button") {
			if f := row.WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > width {
				t.Errorf("%q spans %v of %v points", row.Props.Label, f, width)
			}
		}
		for _, row := range []string{"id:workers", "id:workers-acme-api", "id:zones-" + cftest.ZoneID, "id:pages-acme-storefront"} {
			app.ScrollIntoView(row)
			app.Press(row)
		}
		if want := []string{"workers ", "workers acme-api", "zones " + cftest.ZoneID, "pages acme-storefront"}; !slices.Equal(opened, want) {
			t.Errorf("the rows led to %q, want %q", opened, want)
		}
		if label := app.Find("id:pages-acme-storefront").Props.Label; !strings.HasPrefix(label, "acme-storefront, ") || !strings.HasSuffix(label, ", Failed") {
			t.Errorf("the project is read as %q", label)
		}
	}
}

// TestRefused has each part say in a line what the token may not read, and the others there all the same.
func TestRefused(t *testing.T) {
	s := cftest.Demo()
	refuse := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	}
	s.Handle("GET /accounts/{account}/cfd_tunnel", refuse)
	s.HandleGraphQL("HomeTraffic", refuse)
	app := start(t, s, 360, "en-US", nil)
	app.WaitFor("id:part-tunnels >> id:trouble", wait)
	app.WaitFor("id:part-zones >> id:trouble", wait)
	app.WaitFor("id:part-zones >> text:launch.example.org", wait)
	app.WaitFor("id:workers-acme-api", wait)
	app.WaitFor("id:pages-acme-storefront", wait)
	if app.Exists("id:retry") || len(app.Query("id:trouble")) != 2 {
		t.Error("a refusal takes more than its line")
	}
}

// TestFailed tries one part again without asking for the others.
func TestFailed(t *testing.T) {
	s, fail := cftest.Demo(), true
	s.Handle("GET /accounts/{account}/pages/projects", func(r *cftest.Request) cftest.Response {
		if fail {
			return cftest.Refuse(http.StatusBadRequest, 8000000, "An unknown error occurred")
		}
		return cftest.Page(r, []map[string]any{{"id": "p", "name": "acme-docs"}})
	})
	app := start(t, s, 1000, "en-US", nil)
	app.WaitFor("id:part-pages >> text:/An unknown error occurred/", wait)
	// The page takes six requests, as in TestView, and the last may come after what shows by then.
	const before = 6
	app.WaitUntil(wait, func() bool { return len(s.Requests()) == before })
	app.Post(func() { fail = false })
	app.Press("id:part-pages >> id:retry")
	app.WaitFor("text:No latest deployment failed", wait)
	if n := len(s.Requests()) - before; n != 1 {
		t.Errorf("trying again took %d requests", n)
	}
}

// TestQuiet has no numbers for an account with nothing in it, nor a request for them.
func TestQuiet(t *testing.T) {
	s := cftest.Demo()
	none := func(r *cftest.Request) cftest.Response { return cftest.Page(r, []map[string]any{}) }
	s.Handle("GET /zones", none)
	s.Handle("GET /accounts/{account}/cfd_tunnel", none)
	s.Handle("GET /accounts/{account}/pages/projects", none)
	app := start(t, s, 360, "en-US", nil)
	for _, text := range []string{"No websites", "No tunnels", "No projects"} {
		app.WaitFor("text:"+text, wait)
	}
	app.WaitFor("id:workers-acme-api", wait)
	if n := asked(s)["POST /graphql"]; n != 1 {
		t.Errorf("%d queries for an account without websites", n)
	}
}

// TestLook saves how the page looks; only a run on a platform draws.
func TestLook(t *testing.T) {
	for _, c := range []struct {
		name   string
		width  core.Points
		locale string
	}{{"home", 960, "en-US"}, {"home-phone", 360, "en-US"}, {"home-chinese", 960, "zh-Hans-CN"}} {
		app := start(t, cftest.Demo(), c.width, c.locale, &[]string{})
		for _, id := range []string{"id:workers-acme-api", "id:zones-" + cftest.ZoneID, "id:pages-acme-storefront", "text:home-lab"} {
			app.WaitFor(id, wait)
		}
		if c.locale == "zh-Hans-CN" {
			app.WaitFor("text:首页", wait)
			app.WaitFor("id:part-workers >> text:/24 小时内/", wait)
			app.WaitFor("id:part-zones >> text:待激活", wait)
		}
		app.Advance(time.Second)
		app.Screenshot(c.name)
	}
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/cfd_tunnel", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 360, "en-US", &[]string{})
	app.WaitFor("id:trouble", wait)
	app.WaitFor("id:pages-acme-storefront", wait)
	app.Advance(time.Second)
	app.Screenshot("home-phone-refused")
}
