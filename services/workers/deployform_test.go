package workers_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
)

// traffic is what acme-api's versions take now, by their numbers.
func traffic(t *testing.T, s *cftest.Server) map[int]float64 {
	t.Helper()
	c := workers.NewClient(s.Session())
	versions, _, err := c.Versions(t.Context(), account, "acme-api", 1)
	if err != nil {
		t.Fatal(err)
	}
	deployments, _, err := c.Deployments(t.Context(), account, "acme-api", 1)
	if err != nil {
		t.Fatal(err)
	}
	shares := map[int]float64{}
	for _, share := range deployments[0].Shares {
		for _, v := range versions {
			if v.ID == share.VersionID {
				shares[v.Number] = share.Percentage
			}
		}
	}
	return shares
}

// TestChangeTraffic raises the share of the version being tried, and ends the split.
func TestChangeTraffic(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:active >> text:v31", wait)
	app.WaitFor("id:change-traffic", wait)
	app.Press("id:change-traffic")
	app.WaitFor("text:Traffic of v31", wait)
	says(app, "id:deploy-text", "v31 takes 10%, v30 takes 90%")
	if app.Enabled("id:roll-back-submit") {
		t.Fatal("the split there is can be deployed again")
	}
	for _, wrong := range []string{"0", "101", "12.345", "many"} {
		app.Clear("id:deploy-share")
		app.Type("id:deploy-share", wrong)
		app.WaitFor("text:/^Above 0 and up to 100/", wait)
		if app.Enabled("id:roll-back-submit") {
			t.Errorf("%s percent can be deployed", wrong)
		}
	}
	app.Clear("id:deploy-share")
	app.Type("id:deploy-share", "33.3")
	says(app, "id:deploy-text", "v31 takes 33.3%, v30 takes 66.7%")
	app.Type("id:roll-back-message", "A third")
	app.Press("id:roll-back-submit")
	app.WaitForGone("id:roll-back", wait)
	app.WaitFor("id:active >> text:33.3%", wait)
	if got := traffic(t, s); len(got) != 2 || got[31] != 33.3 || got[30] != 66.7 {
		t.Errorf("the traffic is %v", got)
	}

	app.Press("id:change-traffic")
	says(app, "id:deploy-text", "v31 takes 33.3%")
	app.Clear("id:deploy-share")
	app.Type("id:deploy-share", "100")
	app.WaitForGone("id:deploy-rest", wait)
	says(app, "id:deploy-text", "It takes all traffic")
	app.Press("id:roll-back-submit")
	app.WaitForGone("id:change-traffic", wait)
	if got := traffic(t, s); len(got) != 1 || got[31] != 100 {
		t.Errorf("the traffic is %v", got)
	}
}

// TestStartSplit gives an older version a part, and the rest to one that is picked.
func TestStartSplit(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "deployments")
	app.WaitFor("text:Active", wait)
	app.Press("id:show-versions")
	app.WaitFor("text:v29", wait)
	app.Press("text:v29")
	app.WaitFor("id:deploy", wait)
	app.Press("id:deploy")
	app.WaitFor("text:Roll back to v29?", wait)
	if app.Exists("id:deploy-rest") {
		t.Fatal("a version that takes all leaves a rest")
	}
	app.Clear("id:deploy-share")
	app.Type("id:deploy-share", "5")
	app.WaitFor("id:deploy-rest >> text:/^v30/", wait)
	app.Press("id:deploy-rest")
	app.Press("id:rest-v31")
	says(app, "id:deploy-text", "v29 takes 5%, v31 takes 95%")
	app.Press("id:roll-back-submit")
	app.WaitForGone("id:roll-back", wait)
	if got := traffic(t, s); len(got) != 2 || got[29] != 5 || got[31] != 95 {
		t.Errorf("the traffic is %v", got)
	}
	// Its button now changes its share.
	app.Press("text:/^v29$/")
	app.WaitFor("id:deploy >> text:Change traffic", wait)
}

// TestSplitWaits offers to change the traffic once the versions are in, for the dialog to call them by their numbers.
func TestSplitWaits(t *testing.T) {
	s := late.New(cftest.Demo())
	versions := s.Hold(http.MethodGet, "/scripts/acme-api/versions")
	app := show(t, s.Session(), 900, desktop)
	open(t, app, "acme-api", "overview")
	versions.Given()
	app.WaitFor("id:active >> text:90%", wait)
	if app.Exists("id:change-traffic") {
		t.Error("the traffic can be changed before the versions have names")
	}
	versions.Arrive()
	app.WaitFor("id:change-traffic", wait)
	app.Press("id:change-traffic")
	says(app, "id:deploy-text", "v31 takes 10%, v30 takes 90%")
}

// TestSplitOldest offers the versions of the later pages too.
func TestSplitOldest(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:change-traffic", wait)
	app.Press("id:change-traffic")
	app.WaitFor("id:deploy-rest", wait)
	app.WaitUntil(wait, func() bool {
		return len(sent(s, "GET /accounts/"+account+"/workers/scripts/acme-api/versions?page=2")) == 1
	})
	app.Press("id:deploy-rest")
	app.WaitFor("label:Search", wait)
	app.Type("label:Search", "v3")
	app.WaitFor("id:rest-v3", wait)
	app.Press("id:rest-v3")
	says(app, "id:deploy-text", "v31 takes 10%, v3 takes 90%")
}

// TestSplitPastSecret asks once more where the other half is from before a secret changed, and sends the same split.
func TestSplitPastSecret(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "deployments")
	app.Press("id:show-versions")
	app.WaitFor("text:v18", wait)
	app.Press("text:v18")
	app.WaitFor("id:deploy", wait)
	app.Press("id:deploy")
	app.WaitFor("id:deploy-share", wait)
	app.Clear("id:deploy-share")
	app.Type("id:deploy-share", "0.5")
	app.Press("id:roll-back-submit")
	app.WaitFor("text:Deploy v18 with today’s secrets?", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm", wait)
	if got := traffic(t, s); len(got) != 2 || got[18] != 0.5 || got[30] != 99.5 {
		t.Errorf("the traffic is %v", got)
	}
}

func TestSplitRefused(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:change-traffic", wait)
	app.Press("id:change-traffic")
	app.WaitFor("id:deploy-share", wait)
	s.Handle("POST /accounts/{account}/workers/scripts/{script}/deployments", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 10222, "The version could not be found.")
	})
	app.Clear("id:deploy-share")
	app.Type("id:deploy-share", "50")
	app.Press("id:roll-back-submit")
	says(app, "id:roll-back-error", "could not be found")
	if !app.Exists("id:deploy-share") {
		t.Error("the form is gone with what was typed")
	}
}

func TestSplitPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:change-traffic", wait)
	app.Press("id:change-traffic")
	app.WaitFor("id:deploy-rest", wait)
	app.Advance(time.Second)
	for id, label := range map[string]string{"id:deploy-share": "Share of traffic, %", "id:deploy-rest": "The rest goes to", "id:roll-back-message": "Message", "id:roll-back-submit": "Deploy", "id:roll-back-cancel": "Cancel"} {
		if !app.Exists("label:" + label) {
			t.Errorf("nothing is called %s", label)
		}
		if at := app.Find(id).WindowFrame(); at.Origin.X < 0 || at.Origin.X+at.Size.Width > 360 || at.Size.Width < 40 {
			t.Errorf("%s is at %+v", id, at)
		}
	}
}

func TestSplitChinese(t *testing.T) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	defer i18n.SetApp(nil)
	env := desktop
	env.Locale = "zh-Hans"
	app := show(t, cftest.Demo().Session(), 900, env)
	open(t, app, "acme-api", "overview")
	app.WaitFor("text:调整流量", wait)
	app.Press("id:change-traffic")
	app.WaitFor("text:/^v31 接收 10%，v30 接收 90%。/", wait)
}

// TestLookSplit saves how the split's form looks.
func TestLookSplit(t *testing.T) {
	look := func(prefix string, width core.Points) {
		app := show(t, cftest.Demo().Session(), width, desktop)
		open(t, app, "acme-api", "overview")
		app.WaitFor("id:change-traffic", wait)
		app.WaitFor("id:chart", wait)
		shot := func(app *nsgotest.App, name string) {
			app.Advance(time.Second)
			app.Screenshot(prefix + name)
		}
		app.ScrollIntoView("id:change-traffic")
		shot(app, "active-split")
		app.Press("id:change-traffic")
		app.WaitFor("id:deploy-share", wait)
		app.Clear("id:deploy-share")
		app.Type("id:deploy-share", "25")
		shot(app, "split-form")
	}
	look("", 960)
	look("phone-", 360)
}
