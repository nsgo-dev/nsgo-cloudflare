package zones_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// TestPlans orders what a zone can have by price, that of a contract last, and takes a zone without a subscription for one that pays nothing.
func TestPlans(t *testing.T) {
	s := cftest.Demo()
	c, ctx := zones.NewClient(s.Session()), t.Context()
	list, err := c.Plans(ctx, cftest.ZoneID)
	if err != nil || len(list) != 4 {
		t.Fatalf("Plans = %+v, %v", list, err)
	}
	for i, want := range []zones.Plan{
		{ID: "free", Name: "Free Website", Price: zones.Price{Currency: "USD", Frequency: "monthly"}, Open: true},
		{ID: "pro", Name: "Pro Website", Price: zones.Price{Amount: 25, Currency: "USD", Frequency: "monthly"}, Current: true},
		{ID: "business", Name: "Business Website", Price: zones.Price{Amount: 250, Currency: "USD", Frequency: "monthly"}, Open: true},
		{ID: "enterprise", Name: "Enterprise Website", Price: zones.Price{Currency: "USD", Frequency: "monthly"}, Contract: true},
	} {
		if list[i] != want {
			t.Errorf("plan %d is %+v, want %+v", i, list[i], want)
		}
	}
	if p, err := c.Subscription(ctx, cftest.ZoneID); err != nil || p.Plan != "Pro Plan" || p.Price.Amount != 25 || p.Ends.IsZero() {
		t.Errorf("Subscription = %+v, %v", p, err)
	}
	if p, err := c.Subscription(ctx, otherZone); err != nil || p != (zones.Subscription{}) {
		t.Errorf("on the free plan Subscription = %+v, %v", p, err)
	}
	s.Handle("GET /zones/{zone}/available_plans", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if list, err := c.Plans(ctx, cftest.ZoneID); err != nil || len(list) != 0 {
		t.Errorf("null is %+v, %v", list, err)
	}
	s.Handle("GET /zones/{zone}/subscription", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	if _, err := c.Subscription(ctx, cftest.ZoneID); session.KindOf(err) != session.KindForbidden {
		t.Errorf("refused, Subscription = %v", err)
	}
}

func plansApp(t *testing.T, s *cftest.Server, zone string, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	app := show(t, zones.ZoneView{Session: s.Session(), ZoneID: zone}, width, append([]nsgotest.Option{nsgotest.Size(width, 2400)}, options...)...)
	app.WaitFor("id:plan", 5*time.Second)
	app.Press("id:plan")
	app.WaitFor("id:plans", 5*time.Second)
	return app
}

// TestPlansView shows the prices and leads to the dashboard to change, which nothing here does.
func TestPlansView(t *testing.T) {
	const wait = 5 * time.Second
	s := cftest.Demo()
	app := plansApp(t, s, cftest.ZoneID, 900)
	app.WaitFor("id:plan-pro >> text:$25 a month", wait)
	app.WaitFor("id:plan-pro >> text:Current plan", wait)
	app.WaitFor("id:plan-enterprise >> text:By contract", wait)
	app.WaitFor("id:plan-free >> text:/^Free$/", wait)
	app.WaitFor("id:current >> text:Pro Plan", wait)
	app.Press("id:change-plan")
	if len(app.OpenedURLs) != 1 || !strings.HasSuffix(app.OpenedURLs[0], "/example.com") {
		t.Errorf("opened %v", app.OpenedURLs)
	}
	for _, r := range s.Requests() {
		if strings.Contains(r, "subscription") && !strings.HasPrefix(r, "GET ") {
			t.Errorf("the page sent %s", r)
		}
	}
	app.Press("id:plans >> label:Back")
	app.WaitForGone("id:plans", wait)
	all, err := zones.NewClient(s.Session()).List(t.Context(), cftest.AccountID)
	i := slices.IndexFunc(all, func(z zones.Zone) bool { return z.Name == "acme-shop.example" })
	if err != nil || i < 0 {
		t.Fatalf("the websites are %+v, %v", all, err)
	}
	app = plansApp(t, s, all[i].ID, 900)
	app.WaitFor("id:plan-free >> text:Current plan", wait)
	if app.Exists("id:current") {
		t.Error("the free plan has a bill")
	}
	s.Handle("GET /zones/{zone}/available_plans", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app = plansApp(t, s, cftest.ZoneID, 900)
	app.WaitFor("text:/lacks the permission/", wait)
}

// TestPlansPaid says that a contract has its price, and why what is paid cannot be read.
func TestPlansPaid(t *testing.T) {
	const wait = 5 * time.Second
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/subscription", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"price": 0, "currency": "USD", "frequency": "monthly", "rate_plan": map[string]any{"id": "enterprise", "public_name": "Enterprise Plan", "is_contract": true, "externally_managed": true}})
	})
	app := plansApp(t, s, cftest.ZoneID, 900)
	app.WaitFor("id:current >> text:By contract", wait)
	s.Handle("GET /zones/{zone}/subscription", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app = plansApp(t, s, cftest.ZoneID, 900)
	app.WaitFor("id:plan-business", wait)
	app.WaitFor("text:/lacks the permission/", wait)
}

// TestPlansPhone fits in Chinese.
func TestPlansPhone(t *testing.T) {
	app := plansApp(t, cftest.Demo(), cftest.ZoneID, 360, nsgotest.Locale("zh-CN"))
	app.WaitFor("id:plan-business >> text:每月 US$250", 5*time.Second)
	app.WaitFor("id:current", 5*time.Second)
	app.Advance(time.Second)
	fits(t, app, "id:plans", 360)
}

// TestLookPlans saves how the page looks.
func TestLookPlans(t *testing.T) {
	for width, name := range map[core.Points]string{900: "", 360: "phone-"} {
		var options []nsgotest.Option
		if width == 360 {
			options = append(options, nsgotest.Locale("zh-CN"))
		}
		app := plansApp(t, cftest.Demo(), cftest.ZoneID, width, options...)
		app.WaitFor("id:current", 5*time.Second)
		app.WaitFor("id:plan-business", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(name + "plans")
	}
}
