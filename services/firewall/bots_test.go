package firewall_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
)

func bots(t *testing.T, s *cftest.Server, zone string) firewall.Bots {
	t.Helper()
	b, err := firewall.NewClient(s.Session()).Bots(t.Context(), zone)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func is(v *bool, want bool) bool { return v != nil && *v == want }

// TestBotsClient changes a setting of each kind, which leaves the others as they are.
func TestBotsClient(t *testing.T) {
	s := demoOn("business")
	c := firewall.NewClient(s.Session())
	b := bots(t, s, otherZone)
	if b.FightMode != nil || !b.Super() || b.Definitely != firewall.AllowBots || b.Likely != firewall.AllowBots || b.Verified != firewall.AllowBots || b.Training != firewall.AllowAI || !is(b.Labyrinth, false) || !is(b.PreferenceSync, false) {
		t.Fatalf("a new zone has %+v", b)
	}
	if b, err := c.SetBots(t.Context(), otherZone, firewall.Bots{Likely: firewall.Block, WordPress: new(true)}); err != nil || b.Likely != firewall.Block || !is(b.WordPress, true) || b.Definitely != firewall.AllowBots {
		t.Fatalf("%+v, %v", b, err)
	}
	if b, err := c.SetBots(t.Context(), otherZone, firewall.Bots{Labyrinth: new(true), Training: firewall.Disallow, PreferenceSync: new(true)}); err != nil || !is(b.Labyrinth, true) || b.Training != firewall.Disallow || !is(b.PreferenceSync, true) || b.Likely != firewall.Block {
		t.Fatalf("%+v, %v", b, err)
	}
	if b, err := c.SetBots(t.Context(), otherZone, firewall.Bots{Labyrinth: new(false)}); err != nil || !is(b.Labyrinth, false) || b.Training != firewall.Disallow {
		t.Fatalf("%+v, %v", b, err)
	}
	if _, err := c.SetBots(t.Context(), otherZone, firewall.Bots{FightMode: new(true)}); err == nil {
		t.Error("Bot Fight Mode goes on where the plan does not have it")
	}
}

// startBots opens the tab on a zone without settings of its own.
func startBots(t *testing.T, s *cftest.Server, zone string, width core.Points) *nsgotest.App {
	t.Helper()
	app := startZone(t, s, zone, width, false)
	app.Press("id:tab-bots")
	app.WaitFor("id:ai-training", wait)
	return app
}

func choose(app *nsgotest.App, field, option string) {
	app.Press("id:" + field)
	app.WaitFor("role:option >> text:"+option, wait)
	app.Press("role:option >> text:" + option)
	app.WaitForGone("role:option >> text:"+option, wait)
}

// TestFreeBots changes the settings of a zone on the Free plan, which has none of Super Bot Fight Mode's.
func TestFreeBots(t *testing.T) {
	s := demoOn("free")
	app := startBots(t, s, otherZone, 1000)
	for _, id := range []string{"bots-definitely", "bots-verified", "bots-javascript", "ai-bots", "ai-robots"} {
		if app.Exists("id:" + id) {
			t.Errorf("the zone shows %s", id)
		}
	}
	app.Press("id:fight-mode")
	app.WaitUntil(wait, func() bool { return is(bots(t, s, otherZone).FightMode, true) })
	app.WaitUntil(wait, func() bool { return app.Enabled("id:ai-training") })
	choose(app, "ai-training", "Disallow in robots.txt")
	app.WaitUntil(wait, func() bool { return bots(t, s, otherZone).Training == firewall.Disallow })
	app.WaitFor("text:Takes effect once Bot Preference Sync is on.", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:ai-sync") })
	app.Press("id:ai-sync")
	app.WaitUntil(wait, func() bool { return is(bots(t, s, otherZone).PreferenceSync, true) })
	app.WaitForGone("text:Takes effect once Bot Preference Sync is on.", wait)
	app.WaitFor("text:Also blocks crawlers that only train.", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:ai-agents") })
	choose(app, "ai-agents", "Block on pages with ads")
	app.WaitUntil(wait, func() bool { return bots(t, s, otherZone).Agents == firewall.BlockOnAds })
	app.WaitUntil(wait, func() bool { return app.Enabled("id:ai-labyrinth") })
	app.Press("id:ai-labyrinth")
	app.WaitUntil(wait, func() bool { return is(bots(t, s, otherZone).Labyrinth, true) })
}

// TestSuperBots changes what Super Bot Fight Mode does, whose likely automated requests take the Business plan.
func TestSuperBots(t *testing.T) {
	s := cftest.Demo()
	app := startBots(t, s, cftest.ZoneID, 1000)
	if app.Exists("id:fight-mode") || app.Exists("id:bots-likely") {
		t.Error("the Pro plan has settings of other plans")
	}
	app.WaitFor("id:bots-definitely >> text:Managed challenge", wait)
	app.Press("id:bots-verified")
	app.WaitFor("role:option >> text:Block", wait)
	if app.Exists("role:option >> text:Managed challenge") {
		t.Error("verified bots can be challenged")
	}
	app.Press("role:option >> text:Block")
	app.WaitUntil(wait, func() bool { return bots(t, s, cftest.ZoneID).Verified == firewall.Block })
	app.WaitUntil(wait, func() bool { return app.Enabled("id:bots-static") })
	app.Press("id:bots-static")
	app.WaitUntil(wait, func() bool { return is(bots(t, s, cftest.ZoneID).Static, true) })

	app = startBots(t, demoOn("business"), otherZone, 1000)
	app.WaitFor("id:bots-likely >> text:Allow", wait)
}

// TestFightModeLeft turns off the Bot Fight Mode that stayed on after an upgrade, which cannot come back.
func TestFightModeLeft(t *testing.T) {
	s := cftest.Demo()
	plan := "free"
	s.Handle("GET /zones/{zone}", func(r *cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": r.PathValue("zone"), "plan": map[string]any{"legacy_id": plan}})
	})
	if _, err := firewall.NewClient(s.Session()).SetBots(t.Context(), otherZone, firewall.Bots{FightMode: new(true)}); err != nil {
		t.Fatal(err)
	}
	plan = "pro"
	app := startBots(t, s, otherZone, 1000)
	app.WaitFor("text:/^Still on from an earlier plan/", wait)
	app.Press("id:fight-mode")
	app.WaitForGone("id:fight-mode", wait)
	app.WaitUntil(wait, func() bool { return bots(t, s, otherZone).FightMode == nil })
}

// TestOldBots shows the settings that later ones took the place of while they still do something, and turns them off.
func TestOldBots(t *testing.T) {
	s := demoOn("free")
	if _, err := firewall.NewClient(s.Session()).SetBots(t.Context(), otherZone, firewall.Bots{AIBots: firewall.Block, ManagedRobots: new(true)}); err != nil {
		t.Fatal(err)
	}
	app := startBots(t, s, otherZone, 1000)
	app.WaitFor("id:ai-bots >> text:Block", wait)
	app.Press("id:ai-robots")
	app.WaitForGone("id:ai-robots", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:ai-bots") })
	choose(app, "ai-bots", "Allow")
	app.WaitForGone("id:ai-bots", wait)
	app.WaitUntil(wait, func() bool {
		b := bots(t, s, otherZone)
		return b.AIBots == firewall.AllowAI && is(b.ManagedRobots, false)
	})
}

// TestBotsRefused puts a setting back that Cloudflare did not take, and says why.
func TestBotsRefused(t *testing.T) {
	s := demoOn("free")
	s.Handle("PUT /zones/{zone}/bot_management", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := startBots(t, s, otherZone, 1000)
	app.Press("id:ai-labyrinth")
	app.WaitFor("text:/lacks the permission/", wait)
	app.WaitUntil(wait, func() bool {
		return app.Enabled("id:ai-labyrinth") && !app.Find("id:ai-labyrinth").Props.Checked
	})
}

// TestBotsUnsaid changes a setting with an answer that leaves the settings out, which are then read.
func TestBotsUnsaid(t *testing.T) {
	s := demoOn("free")
	on := false
	s.Handle("GET /zones/{zone}/bot_management", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"fight_mode": on, "ai_training": "disabled"})
	})
	s.Handle("PUT /zones/{zone}/bot_management", func(*cftest.Request) cftest.Response {
		on = true
		return cftest.Result(nil)
	})
	b, err := firewall.NewClient(s.Session()).SetBots(t.Context(), otherZone, firewall.Bots{FightMode: new(true)})
	if err != nil || !is(b.FightMode, true) || b.Training != firewall.AllowAI {
		t.Fatalf("%+v, %v", b, err)
	}
}

// TestBotsFailure shows why the settings cannot be read, as for a token without the permission, and tries again.
func TestBotsFailure(t *testing.T) {
	s := cftest.Demo()
	refuse := true
	s.Handle("GET /zones/{zone}/bot_management", func(*cftest.Request) cftest.Response {
		if refuse {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		}
		return cftest.Result(map[string]any{"fight_mode": false, "ai_bots_protection": "block", "crawler_protection": "disabled"})
	})
	app := start(t, s)
	app.Press("id:tab-bots")
	app.WaitFor("text:/lacks the permission/", wait)
	refuse = false
	app.Press("id:retry")
	// A zone that answers with the previous setting alone has that one to change.
	app.WaitFor("id:ai-bots >> text:Block", wait)
	if app.Exists("id:ai-training") || app.Exists("id:ai-sync") {
		t.Error("settings show that the zone does not have")
	}
}

// TestBotsPhone reaches the tab at a phone's width, where nothing may stick out, and names every control.
func TestBotsPhone(t *testing.T) {
	app := startBots(t, demoOn("business"), otherZone, 360)
	app.Advance(time.Second)
	for id, label := range map[string]string{"tab-bots": "Bots", "bots-definitely": "Definitely automated", "bots-likely": "Likely automated", "bots-verified": "Verified bots", "bots-static": "Protect static files", "bots-wordpress": "Optimize for WordPress", "bots-javascript": "JavaScript detections",
		"ai-search": "Search", "ai-agents": "Agents", "ai-training": "Training", "ai-sync": "Bot Preference Sync", "ai-labyrinth": "AI Labyrinth"} {
		n := app.Find("id:" + id)
		if b := n.Bounds(); b.Size.Width <= 0 || b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360 {
			t.Errorf("%s is at %v", id, b)
		}
		if !strings.HasPrefix(n.Props.Label, label) {
			t.Errorf("%s is called %q", id, n.Props.Label)
		}
	}
}

// TestLookBots saves the tab on the other plans; only a run on a platform draws.
func TestLookBots(t *testing.T) {
	for _, plan := range []string{"free", "business"} {
		for name, width := range map[string]core.Points{"": 1000, "phone-": 390} {
			t.Run(name+plan, func(t *testing.T) {
				app := startBots(t, demoOn(plan), otherZone, width)
				app.Advance(time.Second)
				app.Screenshot(name + "bots-" + plan)
			})
		}
	}
}
