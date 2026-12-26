package cftest

import (
	"strings"
	"time"
)

// crawlerVisits is how a crawler comes: its User-Agent header, how many of ten thousand requests are its, and how many of a hundred of those it is refused.
var crawlerVisits = []struct {
	name, agent string
	of, refused int
}{
	{"GPTBot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; GPTBot/1.3; +https://openai.com/gptbot)", 210, 0},
	{"ClaudeBot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; ClaudeBot/1.0; +claudebot@anthropic.com)", 160, 0},
	{"Googlebot", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)", 130, 0},
	{"Bytespider", "Mozilla/5.0 (compatible; Bytespider; spider-feedback@bytedance.com)", 90, 80},
	{"ChatGPT-User", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; ChatGPT-User/1.0; +https://openai.com/bot", 60, 0},
	{"PerplexityBot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; PerplexityBot/1.0; +https://perplexity.ai/perplexitybot)", 45, 0},
	{"CCBot", "CCBot/2.0 (https://commoncrawl.org/faq/)", 24, 25},
}

// crawlerGroups answers which AI crawlers came from since to until, and whom AI assistants sent, which only the first zone's plan tells. query names those it asks for.
func crawlerGroups(query, zone string, since, until time.Time) Response {
	if strings.Contains(query, "ZoneReferrals") {
		if zone != ZoneID {
			return graph(nil, "zone '"+zone+"' does not have access to the path. Refer to this page for more details about access controls: https://developers.cloudflare.com/analytics/graphql-api/errors/")
		}
		groups := []any{}
		for i, host := range []string{"chatgpt.com", "www.perplexity.ai", "claude.ai"} {
			groups = append(groups, map[string]any{"count": int(until.Sub(since).Hours()) * 9 / (i + 1), "dimensions": map[string]any{"clientRefererHost": host}})
		}
		return trafficZone(map[string]any{"referrals": groups})
	}
	agents, paths, hours := []any{}, []any{}, []any{}
	share, sum := 0, 0
	each := map[string]int{}
	for t := since; t.Before(until); t = t.Add(time.Hour) {
		n := 0
		for _, c := range crawlerVisits {
			if strings.Contains(query, `"%`+c.name+`%"`) {
				of := int(visits(t, time.Hour)) * c.of / 10_000
				each[c.name] += of
				n += of
			}
		}
		if sum += n; n > 0 {
			hours = append(hours, map[string]any{"count": n, "sum": map[string]any{"edgeResponseBytes": n * 14_200}, "dimensions": map[string]any{"datetimeHour": t.Truncate(time.Hour).Format(time.RFC3339)}})
		}
	}
	for _, c := range crawlerVisits {
		n := each[c.name]
		refused := n * c.refused / 100
		for status, count := range map[int]int{200: n - refused, 403: refused} {
			if count > 0 {
				agents = append(agents, map[string]any{"count": count, "sum": map[string]any{"edgeResponseBytes": count * 14_200}, "dimensions": map[string]any{"userAgent": c.agent, "edgeResponseStatus": status}})
			}
		}
	}
	for i, path := range []string{"/", "/robots.txt", "/blog/launch", "/products", "/docs/start", "/pricing"} {
		if share = sum / (3 + 2*i); share > 0 {
			paths = append(paths, map[string]any{"count": share, "dimensions": map[string]any{"clientRequestPath": path}})
		}
	}
	return trafficZone(map[string]any{"agents": agents, "paths": paths, "hours": hours})
}
