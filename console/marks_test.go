package console_test

import (
	"maps"
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

// kept keeps marks in memory.
type kept struct {
	all *core.Signal[map[string]console.Marks]
}

func (k kept) Marks(account string) console.Marks { return k.all.Get()[account] }

func (k kept) Keep(account string, m console.Marks) {
	all := maps.Clone(k.all.GetUntracked())
	all[account] = m
	k.all.Set(all)
}

// marking starts a console over s that keeps what is in marks, which has what it keeps from then on.
func marking(t *testing.T, s *cftest.Server, width core.Points, marks *map[string]console.Marks) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(cx *core.Scope) core.Node {
		k := kept{core.NewSignalFunc(cx, *marks, nil)}
		cx.Effect(func() { *marks = k.all.Get() })
		return console.View{Session: s.Session(), Services: console.Services(), Marks: k}
	}, nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

func same(t *testing.T, got []console.Mark, want ...console.Mark) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("got %+v, want %+v", got, want)
		return
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("mark %d is %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestMarks pins an item from its page, finds it in the sidebar and the finder, and unpins it.
func TestMarks(t *testing.T) {
	for _, width := range []core.Points{1000, 360} {
		marks := map[string]console.Marks{}
		app := marking(t, cftest.Demo(), width, &marks)
		sidebar := func() {
			if width < 720 {
				app.Back()
				app.WaitFor("id:script-acme-api", wait)
				app.Press("id:leave")
			}
			app.WaitFor("id:service-workers", wait)
		}
		walk(app, "id:service-workers", "id:script-acme-api", "id:worker >> id:more", "id:pin")
		worker := console.Mark{Place: console.Place{Service: "workers", Item: "acme-api"}, Name: "acme-api"}
		app.WaitUntil(wait, func() bool { return len(marks[cftest.AccountID].Pinned) == 1 })
		same(t, marks[cftest.AccountID].Pinned, worker)
		same(t, marks[cftest.AccountID].Recent, worker)
		sidebar()
		app.WaitFor("id:pinned-0", wait)
		if app.Exists("id:recent-0") {
			t.Error("what is pinned is among the recent ones too")
		}
		app.Press("id:service-d1")
		app.WaitFor("id:database-"+cftest.D1DatabaseID, wait)
		if width < 720 {
			app.Press("id:leave")
		}
		app.Press("id:pinned-0")
		app.WaitFor("id:worker", wait)
		app.Press("id:worker >> id:more")
		app.WaitFor("role:menuitem Unpin", wait)
		app.Press("id:pin")
		app.WaitUntil(wait, func() bool { return len(marks[cftest.AccountID].Pinned) == 0 })
		sidebar()
		app.WaitFor("id:recent-0", wait)
		if app.Exists("id:pinned-0") {
			t.Error("the item is still pinned")
		}
	}
}

// TestMarksWebsite pins a page of a website, which the website's own mark does not stand for, and keeps the last three of what was open in the sidebar.
func TestMarksWebsite(t *testing.T) {
	marks := map[string]console.Marks{}
	app := marking(t, cftest.Demo(), 1000, &marks)
	walk(app, "id:service-zones", "id:zone-"+cftest.ZoneID, "id:page-dns", "id:dns >> id:more", "id:pin")
	page := console.Mark{Place: console.Place{Service: "zones", Item: cftest.ZoneID, Page: "dns"}, Name: "example.com"}
	app.WaitUntil(wait, func() bool { return len(marks[cftest.AccountID].Pinned) == 1 })
	same(t, marks[cftest.AccountID].Pinned, page)
	page.Page = ""
	same(t, marks[cftest.AccountID].Recent, page)
	app.WaitFor("text:example.com · DNS", wait)
	search(app, "")
	app.WaitFor(named("example.com · DNS"), wait)
	app.WaitFor(named("example.com"), wait)
	app.Press(named("example.com · DNS"))
	app.WaitForGone("id:finder", wait)
	app.WaitFor("text:/192.0.2.24/", wait)
}

// TestMarksGone forgets an item that is not there any more once the user looks for it.
func TestMarksGone(t *testing.T) {
	old := console.Mark{Place: console.Place{Service: "queues", Item: "0123456789abcdef0123456789abcdef"}, Name: "old-queue"}
	unknown := console.Mark{Place: console.Place{Service: "own", Item: "x"}, Name: "x"}
	marks := map[string]console.Marks{cftest.AccountID: {Pinned: []console.Mark{unknown, old}, Recent: []console.Mark{old}}}
	app := marking(t, cftest.Demo(), 1000, &marks)
	app.WaitFor("text:old-queue", wait)
	if app.Exists("id:pinned-1") {
		t.Error("a mark of a service that the console does not show is in the sidebar")
	}
	app.Press("id:pinned-0")
	app.WaitFor("text:Not found", wait)
	app.WaitForGone("id:pinned-0", wait)
	same(t, marks[cftest.AccountID].Pinned, unknown)
	same(t, marks[cftest.AccountID].Recent)
}

// TestMarksAccount keeps the marks of one account out of another.
func TestMarksAccount(t *testing.T) {
	marks := map[string]console.Marks{}
	app := marking(t, cftest.Demo(), 1000, &marks)
	walk(app, "id:service-d1", "id:database-"+cftest.D1DatabaseID)
	app.WaitFor("id:recent-0", wait)
	app.Press("id:account")
	app.WaitFor("text:Side Projects", wait)
	app.Press("text:Side Projects")
	app.WaitForGone("id:recent-0", wait)
	if len(marks) != 1 {
		t.Errorf("%d accounts have marks", len(marks))
	}
}

// TestNoMarks has nothing to pin with in a console whose host keeps no marks.
func TestNoMarks(t *testing.T) {
	app := start(t, 1000, console.View{Session: cftest.Demo().Session(), Services: console.Services()})
	walk(app, "id:service-workers", "id:script-acme-api", "id:worker >> id:more")
	app.WaitFor("id:dashboard", wait)
	if app.Exists("id:pin") || app.Exists("id:recent-0") {
		t.Error("the console keeps marks that nobody asked for")
	}
}

// TestLookMarks saves how pinned and recent ones look in the sidebar, the finder and a page's menu.
func TestLookMarks(t *testing.T) {
	for name, width := range map[string]core.Points{"marks": 1000, "marks-phone": 360} {
		mark := func(service, item, page, name string) console.Mark {
			return console.Mark{Place: console.Place{Service: service, Item: item, Page: page}, Name: name}
		}
		marks := map[string]console.Marks{cftest.AccountID: {
			Pinned: []console.Mark{mark("workers", "acme-api", "", "acme-api"), mark("zones", cftest.ZoneID, "dns", "example.com")},
			Recent: []console.Mark{mark("d1", cftest.D1DatabaseID, "", "acme-prod"), mark("r2", "acme-assets", "", "acme-assets"), mark("zones", cftest.ZoneID, "", "example.com"), mark("pages", "acme-docs", "", "acme-docs")},
		}}
		app := marking(t, cftest.Demo(), width, &marks)
		app.WaitFor("id:pinned-1", wait)
		app.Advance(time.Second)
		app.Screenshot(name)
		search(app, "")
		app.Advance(time.Second)
		app.Screenshot(name + "-find")
		app.Key("escape")
		app.WaitForGone("id:finder", wait)
		app.Press("id:pinned-0")
		walk(app, "id:worker >> id:more")
		app.WaitFor("id:pin", wait)
		app.Advance(time.Second)
		app.Screenshot(name + "-menu")
	}
}

// TestMarksNamed says which service each of two is of that have one name, and finds what was open of a service whose list cannot be read.
func TestMarksNamed(t *testing.T) {
	mark := func(service, item string) console.Mark {
		return console.Mark{Place: console.Place{Service: service, Item: item}, Name: "api"}
	}
	marks := map[string]console.Marks{cftest.AccountID: {Pinned: []console.Mark{mark("workers", "api")}, Recent: []console.Mark{mark("queues", "5e1f3c6f0e5c4c5a9d1b7a2f8c3e4d5a")}}}
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/queues", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := marking(t, s, 1000, &marks)
	app.WaitFor("id:pinned-0 >> text:api · Workers", wait)
	app.WaitFor("id:recent-0 >> text:api · Queues", wait)
	search(app, "")
	app.WaitFor(named("api · Workers"), wait)
	app.WaitFor(named("api · Queues"), wait)
	app.WaitFor("id:finder-refused", wait)
	app.Type("id:finder", "5e1f3c6f")
	app.WaitFor(named("api"), wait)
}
