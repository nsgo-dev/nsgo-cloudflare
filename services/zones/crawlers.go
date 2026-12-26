package zones

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// CrawlerKind is what a crawler comes for.
type CrawlerKind uint8

const (
	// Trains is for one that gathers what models learn from.
	Trains CrawlerKind = iota
	// Assists comes when somebody asks an assistant about the page.
	Assists
	// AISearch and WebSearch fill the index of a search engine, with AI and without.
	AISearch
	WebSearch
)

// Crawler is a crawler of a company that makes AI. Its Name is in its User-Agent header.
type Crawler struct {
	Name, Operator string
	Kind           CrawlerKind
}

// KnownCrawlers are those Client.CrawlerTraffic looks for, which are the ones Cloudflare's guide to AI Crawl Control names.
var KnownCrawlers = []Crawler{
	{"GPTBot", "OpenAI", Trains}, {"ChatGPT-User", "OpenAI", Assists}, {"OAI-SearchBot", "OpenAI", AISearch},
	{"ClaudeBot", "Anthropic", Trains}, {"Claude-SearchBot", "Anthropic", AISearch}, {"Claude-User", "Anthropic", Assists},
	{"PerplexityBot", "Perplexity", AISearch}, {"Perplexity-User", "Perplexity", Assists},
	{"Googlebot", "Google", WebSearch}, {"Google-CloudVertexBot", "Google", Trains}, {"bingbot", "Microsoft", WebSearch},
	{"Bytespider", "ByteDance", Trains}, {"CCBot", "Common Crawl", Trains},
	{"meta-externalagent", "Meta", Trains}, {"meta-externalfetcher", "Meta", Assists}, {"FacebookBot", "Meta", Trains},
	{"Applebot", "Apple", AISearch}, {"Amazonbot", "Amazon", Trains}, {"DuckAssistBot", "DuckDuckGo", Assists}, {"MistralAI-User", "Mistral", Assists},
}

// referrers are the sites of AI assistants whose links bring visitors, by who runs them. The other companies' sites bring them from search and social networks too.
var referrers = []struct{ host, operator string }{{"chatgpt.com", "OpenAI"}, {"openai.com", "OpenAI"}, {"claude.ai", "Anthropic"}, {"anthropic.com", "Anthropic"}, {"perplexity.ai", "Perplexity"}}

// CrawlerPoint is what crawlers asked for in the hour or the day from Time on. Bytes is what Cloudflare sent them.
type CrawlerPoint struct {
	Time            time.Time
	Requests, Bytes int64
}

// CrawlerTraffic is what crawlers did on a zone over a period. The counts are estimates once there are many requests, and the crawlers are who their User-Agent header says, which anybody can write.
type CrawlerTraffic struct {
	Period          Period
	Requests, Bytes int64
	// Points has an hour or a day each, those without a request included, in order.
	Points []CrawlerPoint
	// The parts are the largest first: crawlers by name, companies, statuses such as "403", and the TopLimit most asked paths.
	Crawlers, Operators, Statuses, Paths []Share
}

// crawlerQuery asks for the same requests three ways. "eyeball" leaves out what Workers request themselves.
const crawlerQuery = `query ZoneCrawlers($zone: string, $since: Time, $until: Time) {
  viewer {
    zones(filter: {zoneTag: $zone}) {
      agents: httpRequestsAdaptiveGroups(limit: 5000, orderBy: [count_DESC], filter: {datetime_geq: $since, datetime_lt: $until, requestSource: "eyeball", OR: [%[1]s]}) { count sum { edgeResponseBytes } dimensions { userAgent edgeResponseStatus } }
      paths: httpRequestsAdaptiveGroups(limit: %[2]d, orderBy: [count_DESC], filter: {datetime_geq: $since, datetime_lt: $until, requestSource: "eyeball", OR: [%[1]s]}) { count dimensions { clientRequestPath } }
      hours: httpRequestsAdaptiveGroups(limit: 5000, orderBy: [count_DESC], filter: {datetime_geq: $since, datetime_lt: $until, requestSource: "eyeball", OR: [%[1]s]}) { count sum { edgeResponseBytes } dimensions { datetimeHour } }
    }
  }
}`

const referralQuery = `query ZoneReferrals($zone: string, $since: Time, $until: Time) {
  viewer {
    zones(filter: {zoneTag: $zone}) {
      referrals: httpRequestsAdaptiveGroups(limit: 5000, orderBy: [count_DESC], filter: {datetime_geq: $since, datetime_lt: $until, requestSource: "eyeball", OR: [%s]}) { count dimensions { clientRefererHost } }
    }
  }
}`

// crawlerGroup is a part of what these queries answer, with the dimensions that were asked for.
type crawlerGroup struct {
	Count int64 `json:"count"`
	Sum   struct {
		Bytes int64 `json:"edgeResponseBytes"`
	} `json:"sum"`
	Dimensions struct {
		Agent   string `json:"userAgent"`
		Status  int    `json:"edgeResponseStatus"`
		Path    string `json:"clientRequestPath"`
		Hour    string `json:"datetimeHour"`
		Referer string `json:"clientRefererHost"`
	} `json:"dimensions"`
}

// crawlerOf is the known crawler whose name is in the User-Agent header agent.
func crawlerOf(agent string) (Crawler, bool) {
	agent = strings.ToLower(agent)
	i := slices.IndexFunc(KnownCrawlers, func(c Crawler) bool { return strings.Contains(agent, strings.ToLower(c.Name)) })
	if i < 0 {
		return Crawler{}, false
	}
	return KnownCrawlers[i], true
}

// CrawlerTraffic returns what the crawler called only did on the zone in p, or all KnownCrawlers when that is empty.
func (c *Client) CrawlerTraffic(ctx context.Context, zoneID string, p Period, only string) (CrawlerTraffic, error) {
	var match []string
	for _, one := range KnownCrawlers {
		if only == "" || one.Name == only {
			match = append(match, fmt.Sprintf("{userAgent_like: %q}", "%"+one.Name+"%"))
		}
	}
	now := time.Now().UTC()
	w := windowOf(p, now)
	var zone struct {
		Agents []crawlerGroup `json:"agents"`
		Paths  []crawlerGroup `json:"paths"`
		Hours  []crawlerGroup `json:"hours"`
	}
	if err := adaptive(ctx, c, fmt.Sprintf(crawlerQuery, strings.Join(match, ", "), TopLimit), zoneID, w, now, &zone); err != nil {
		return CrawlerTraffic{}, err
	}
	t := CrawlerTraffic{Period: p, Points: make([]CrawlerPoint, w.count)}
	for i := range t.Points {
		t.Points[i].Time = w.at(i + 1 - w.count)
	}
	crawlers, operators, statuses, paths := map[string]int64{}, map[string]int64{}, map[string]int64{}, map[string]int64{}
	for _, g := range zone.Agents {
		one, ok := crawlerOf(g.Dimensions.Agent)
		if !ok {
			continue
		}
		crawlers[one.Name] += g.Count
		operators[one.Operator] += g.Count
		statuses[strconv.Itoa(g.Dimensions.Status)] += g.Count
	}
	for _, g := range zone.Paths {
		paths[g.Dimensions.Path] += g.Count
	}
	for _, g := range zone.Hours {
		t.Requests += g.Count
		t.Bytes += g.Sum.Bytes
		at, err := time.Parse(time.RFC3339, g.Dimensions.Hour)
		if err != nil {
			return CrawlerTraffic{}, fmt.Errorf("reading Cloudflare's analytics: %w", err)
		}
		// The last point that begins before it.
		if i := slices.IndexFunc(t.Points, func(p CrawlerPoint) bool { return p.Time.After(at) }); i != 0 {
			if i < 0 {
				i = len(t.Points)
			}
			t.Points[i-1].Requests += g.Count
			t.Points[i-1].Bytes += g.Sum.Bytes
		}
	}
	t.Crawlers, t.Operators, t.Statuses, t.Paths = largest(crawlers), largest(operators), largest(statuses), largest(paths)
	return t, nil
}

// Referrals returns the requests that links of AI assistants brought to the zone in p, by the company of each. The free plan has no such numbers.
func (c *Client) Referrals(ctx context.Context, zoneID string, p Period) ([]Share, error) {
	var match []string
	for _, r := range referrers {
		match = append(match, fmt.Sprintf("{clientRefererHost: %q}, {clientRefererHost_like: %q}", r.host, "%."+r.host))
	}
	now := time.Now().UTC()
	var zone struct {
		Referrals []crawlerGroup `json:"referrals"`
	}
	if err := adaptive(ctx, c, fmt.Sprintf(referralQuery, strings.Join(match, ", ")), zoneID, windowOf(p, now), now, &zone); err != nil {
		return nil, err
	}
	operators := map[string]int64{}
	for _, g := range zone.Referrals {
		for _, r := range referrers {
			if host := g.Dimensions.Referer; host == r.host || strings.HasSuffix(host, "."+r.host) {
				operators[r.operator] += g.Count
			}
		}
	}
	return largest(operators), nil
}

// adaptive answers query with what the zone did in w, up to now rather than to the end of the day: 30 days are all most plans may ask for at once.
func adaptive[T any](ctx context.Context, c *Client, query, zoneID string, w window, now time.Time, zone *T) error {
	var data struct {
		Viewer struct {
			Zones []T `json:"zones"`
		} `json:"viewer"`
	}
	if err := c.session.GraphQL(ctx, query, map[string]any{"zone": zoneID, "since": w.at(1 - w.count).Format(time.RFC3339), "until": now.Format(time.RFC3339)}, &data); err != nil {
		return err
	}
	if len(data.Viewer.Zones) == 0 {
		return errNoAnalytics
	}
	*zone = data.Viewer.Zones[0]
	return nil
}

func largest(parts map[string]int64) []Share {
	var list []Share
	for name, count := range parts {
		list = append(list, Share{Name: name, Count: count})
	}
	slices.SortFunc(list, func(a, b Share) int { return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Name, b.Name)) })
	return list
}
