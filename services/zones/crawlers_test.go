package zones_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
)

// TestCrawlers adds what the crawlers did up by who they are, and by the hour or the day.
func TestCrawlers(t *testing.T) {
	c, ctx := zones.NewClient(cftest.Demo().Session()), t.Context()
	for period, points := range map[zones.Period]int{zones.Last24Hours: 24, zones.Last7Days: 7, zones.Last30Days: 30} {
		all, err := c.CrawlerTraffic(ctx, cftest.ZoneID, period, "")
		if err != nil || len(all.Points) != points || all.Requests == 0 || all.Bytes == 0 {
			t.Fatalf("%v: %+v, %v", period, all, err)
		}
		var sum, crawlers, operators int64
		for _, p := range all.Points {
			sum += p.Requests
		}
		for _, s := range all.Crawlers {
			crawlers += s.Count
		}
		for _, s := range all.Operators {
			operators += s.Count
		}
		if sum != all.Requests || crawlers != all.Requests || operators != all.Requests {
			t.Errorf("%v: %d requests are %d by time, %d by crawler and %d by company", period, all.Requests, sum, crawlers, operators)
		}
		if all.Crawlers[0].Name != "GPTBot" || all.Operators[0].Name != "OpenAI" || all.Paths[0].Name != "/" || !slices.ContainsFunc(all.Statuses, func(s zones.Share) bool { return s.Name == "403" }) {
			t.Errorf("%v: %+v", period, all)
		}
	}
	one, err := c.CrawlerTraffic(ctx, cftest.ZoneID, zones.Last24Hours, "ClaudeBot")
	if err != nil || len(one.Crawlers) != 1 || one.Crawlers[0].Name != "ClaudeBot" {
		t.Errorf("ClaudeBot alone is %+v, %v", one, err)
	}
	if list, err := c.Referrals(ctx, cftest.ZoneID, zones.Last7Days); err != nil || len(list) != 3 || list[0].Name != "OpenAI" || list[1].Name != "Perplexity" {
		t.Errorf("Referrals = %+v, %v", list, err)
	}
	if _, err := c.Referrals(ctx, otherZone, zones.Last7Days); err == nil {
		t.Error("the free plan has referrals")
	}
}

func crawlersApp(t *testing.T, s *cftest.Server, free bool, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	return show(t, zones.Crawlers{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID, Free: free}, width, append([]nsgotest.Option{nsgotest.Size(width, 1500)}, options...)...)
}

// TestCrawlersView goes from all crawlers to one, and to the visitors they send.
func TestCrawlersView(t *testing.T) {
	app := crawlersApp(t, cftest.Demo(), false, 900)
	app.WaitFor("id:share-GPTBot >> text:OpenAI · gathers for training", 5*time.Second)
	app.Press("id:by-operator")
	app.WaitFor("id:share-Anthropic", 5*time.Second)
	app.Press("id:by-status")
	app.WaitFor("id:share-403 >> text:403 Forbidden", 5*time.Second)
	app.Press("id:by-path")
	app.WaitFor("id:share-/robots.txt", 5*time.Second)
	app.Press("id:by-crawler")
	app.WaitFor("id:share-Bytespider", 5*time.Second)
	app.Press("id:share-Bytespider")
	app.WaitForGone("id:share-GPTBot", 5*time.Second)
	app.Press("id:only")
	app.Press("role:option All crawlers")
	app.WaitFor("id:share-GPTBot", 5*time.Second)
	app.Press("id:by-referral")
	app.WaitFor("id:share-Perplexity", 5*time.Second)
	app.Press("id:crawlers >> id:menu")
	app.Press("id:dashboard")
	if len(app.OpenedURLs) != 1 || !strings.HasSuffix(app.OpenedURLs[0], "/example.com/ai") {
		t.Errorf("opened %v", app.OpenedURLs)
	}
}

// TestCrawlersPlan leaves out what the free plan has no numbers of, and says what Cloudflare refuses.
func TestCrawlersPlan(t *testing.T) {
	app := crawlersApp(t, cftest.Demo(), true, 360)
	app.WaitFor("id:share-GPTBot", 5*time.Second)
	if app.Exists("id:by-referral") {
		t.Error("the free plan is shown visitors that it has no numbers of")
	}
	s := cftest.Demo()
	s.HandleGraphQL("query ZoneCrawlers", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"query time range is too large. Time range can't be wider than 86400s"}]}`))
	})
	app = crawlersApp(t, s, false, 360)
	app.WaitFor("text:/too large/ >> nth=0", 5*time.Second)
	s.HandleGraphQL("query ZoneCrawlers", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"zones":[{"agents":null,"paths":null,"hours":null}]}},"errors":null}`))
	})
	app = crawlersApp(t, s, false, 360)
	app.WaitFor("id:no-shares", 5*time.Second)
}

// TestCrawlersPhone fits in Chinese.
func TestCrawlersPhone(t *testing.T) {
	app := crawlersApp(t, cftest.Demo(), false, 360, nsgotest.Locale("zh-CN"))
	app.WaitFor("id:share-GPTBot", 5*time.Second)
	app.Advance(time.Second)
	fits(t, app, "id:shares", 360)
	fits(t, app, "id:only", 360)
	if app.Find("id:only").Props.Label == "" || app.Find("id:share-GPTBot").Props.Label == "" {
		t.Error("a control has no name")
	}
}

// TestLookCrawlers saves how the page looks.
func TestLookCrawlers(t *testing.T) {
	for width, name := range map[core.Points]string{900: "", 360: "phone-"} {
		options := []nsgotest.Option{nsgotest.Size(width, 1000)}
		if width == 360 {
			options = append(options, nsgotest.Locale("zh-CN"))
		}
		app := crawlersApp(t, cftest.Demo(), false, width, options...)
		app.WaitFor("id:share-GPTBot", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(name + "crawlers")
		app.Press("id:by-status")
		app.WaitFor("id:share-403", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(name + "crawlers-status")
	}
}
