package cftest

import (
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, webAnalyticsData) }

// rumSite is a Web Analytics site: of the zone, or of host outside Cloudflare.
type rumSite struct {
	tag, token, ruleset string
	zone, zoneName      string
	auto, enabled       bool
	created             time.Time
	rules               []map[string]any
	// visits are those of an hour at noon, none for a site whose pages lack the snippet.
	visits float64
	// slow is how many times longer its pages take than those of a good site.
	slow float64
}

// rumKey is the dimension a query parts its numbers by.
var rumKey = regexp.MustCompile(`key: (\w+)`)

// webAnalyticsData answers the account's Web Analytics sites with their rules and numbers. The words of its refusals are not Cloudflare's own, which its reference leaves out.
func webAnalyticsData(s *Server) {
	const day = 24 * time.Hour
	rule := func(id, host string, inclusive, paused bool, paths ...string) map[string]any {
		return map[string]any{"id": id, "host": host, "inclusive": inclusive, "is_paused": paused, "paths": paths, "created": demoTime.Add(-90 * day), "priority": 1000}
	}
	sites := []*rumSite{
		{tag: "a3f19c0be2d44b6d8c5570e1f2b98d61", token: "5c1f8e77ab0d4e9fa2c6d318b04e7725", ruleset: "f174e90a-fafe-4643-bbbc-4a0ed4fc8415", zone: ZoneID, zoneName: "example.com", auto: true, enabled: true, created: demoTime.Add(-90 * day), visits: 610, slow: 1, rules: []map[string]any{
			rule("0c0a6f0e-7d1c-4b55-9a53-2f6b1c8d7e01", "example.com", true, false, "*"),
			rule("0c0a6f0e-7d1c-4b55-9a53-2f6b1c8d7e02", "example.com", false, false, "/admin/*", "/preview/*"),
			rule("0c0a6f0e-7d1c-4b55-9a53-2f6b1c8d7e03", "blog.example.com", true, true, "/drafts/*"),
		}},
		{tag: "b8e02d6c91f74d0ea6c3f5a7180d2b94", token: "9b7d02c4e1584f3c8e60fa1d5c7b2e38", ruleset: "2b9d6a54-0a7f-4a0e-8c3e-6f0d1b7c5e20", created: demoTime.Add(-31 * day), visits: 84, slow: 2.4, rules: []map[string]any{rule("7a1e3b90-5c2d-4f68-b0a4-9d8c7e6f5a10", "docs.acme.example", true, false, "*")}},
		{tag: "c60d47a1f3e9482bb7d15e08c29a6f73", token: "1e4a9c3fd7b2405683ce0b7fa96d2851", ruleset: "8d0f3c71-b6e2-4d19-a5c7-0e9b2f4a6d30", created: demoTime.Add(-2 * day), rules: []map[string]any{rule("7a1e3b90-5c2d-4f68-b0a4-9d8c7e6f5a11", "status.acme.example", true, false, "*")}},
	}
	// zone is a zone's name, empty for none, and whether its plan has rules.
	zone := func(id string) (name string, paid bool) {
		r, err := http.NewRequest(http.MethodGet, base+"/zones/"+id, http.NoBody)
		if id == "" || err != nil {
			return "", false
		}
		w := &recorder{header: http.Header{}}
		s.mux.ServeHTTP(w, r)
		var z struct {
			Result struct {
				Name string
				Plan struct{ ID string }
			}
		}
		_ = json.Unmarshal(w.body.Bytes(), &z)
		return z.Result.Name, z.Result.Plan.ID != "free"
	}
	// shown has what Cloudflare's reference has, which is no hostname.
	shown := func(o *rumSite) map[string]any {
		ruleset := map[string]any{"id": o.ruleset, "enabled": o.enabled}
		if o.zone != "" {
			ruleset["zone_name"], ruleset["zone_tag"] = o.zoneName, o.zone
		}
		return map[string]any{"site_tag": o.tag, "site_token": o.token, "auto_install": o.auto, "created": o.created, "rules": o.rules, "ruleset": ruleset,
			"snippet": `<!-- Cloudflare Web Analytics --><script type='module' src='https://static.cloudflareinsights.com/beacon.min.js' data-cf-beacon='{"token": "` + o.token + `"}'></script><!-- End Cloudflare Web Analytics -->`}
	}
	on := func(pattern, name string, is func(o *rumSite) string, do func(r *Request, o *rumSite) Response) {
		s.Handle(pattern, func(r *Request) Response {
			i := slices.IndexFunc(sites, func(o *rumSite) bool { return is(o) == r.PathValue(name) })
			if i < 0 || r.PathValue("account") != AccountID {
				return Refuse(http.StatusNotFound, 10014, "The Web Analytics site was not found")
			}
			return do(r, sites[i])
		})
	}
	s.Handle("GET /accounts/{account}/rum/site_info/list", func(r *Request) Response {
		list := []map[string]any{}
		if r.PathValue("account") == AccountID {
			for _, o := range sites {
				list = append(list, shown(o))
			}
		}
		return Page(r, list)
	})
	s.Handle("POST /accounts/{account}/rum/site_info", func(r *Request) Response {
		var in struct {
			Auto bool   `json:"auto_install"`
			Zone string `json:"zone_tag"`
			Host string
		}
		r.Decode(&in)
		name, _ := zone(in.Zone)
		outside := 0
		for _, o := range sites {
			if o.zone == "" {
				outside++
			}
		}
		switch {
		case in.Zone != "" && name == "":
			return Refuse(http.StatusBadRequest, 10001, "The zone does not exist")
		case in.Zone != "" && slices.ContainsFunc(sites, func(o *rumSite) bool { return o.zone == in.Zone }):
			return Refuse(http.StatusConflict, 10002, "The zone already has a site")
		case in.Zone == "" && (in.Auto || !strings.Contains(in.Host, ".") || strings.ContainsAny(in.Host, " /:*")):
			return Refuse(http.StatusBadRequest, 10003, "The host is not valid")
		case in.Zone == "" && outside >= 10:
			return Refuse(http.StatusForbidden, 10004, "The account has the most sites it may have")
		}
		o := &rumSite{tag: s.ID(), token: s.ID(), ruleset: "5e1d7c20-94b3-4f7a-8c1e-" + s.ID()[20:], zone: in.Zone, zoneName: name, auto: in.Auto, enabled: true, created: time.Now().UTC()}
		if name == "" {
			name = in.Host
		}
		o.rules = []map[string]any{rule("5e1d7c20-94b3-4f7a-8c1f-"+s.ID()[20:], name, true, false, "*")}
		sites = append(sites, o)
		return Result(shown(o))
	})
	tag := func(o *rumSite) string { return o.tag }
	on("GET /accounts/{account}/rum/site_info/{site}", "site", tag, func(_ *Request, o *rumSite) Response { return Result(shown(o)) })
	on("DELETE /accounts/{account}/rum/site_info/{site}", "site", tag, func(_ *Request, o *rumSite) Response {
		sites = slices.DeleteFunc(sites, func(p *rumSite) bool { return p == o })
		return Result(map[string]any{"site_tag": o.tag})
	})

	const rules = "/accounts/{account}/rum/v2/{ruleset}/rule"
	ruleset := func(o *rumSite) string { return o.ruleset }
	// written takes the fields of a rule out of r's body into m.
	written := func(r *Request, m map[string]any) *Response {
		var in struct {
			Host      string
			Paths     []string
			Inclusive bool
			Paused    bool `json:"is_paused"`
		}
		r.Decode(&in)
		if in.Host == "" || len(in.Paths) == 0 || slices.Contains(in.Paths, "") {
			no := Refuse(http.StatusBadRequest, 10005, "The rule needs a host and paths")
			return &no
		}
		m["host"], m["paths"], m["inclusive"], m["is_paused"] = in.Host, in.Paths, in.Inclusive, in.Paused
		return nil
	}
	one := func(r *Request, o *rumSite, do func(i int) Response) Response {
		if i := slices.IndexFunc(o.rules, func(m map[string]any) bool { return m["id"] == r.PathValue("rule") }); i >= 0 {
			return do(i)
		}
		return Refuse(http.StatusNotFound, 10015, "The rule was not found")
	}
	on("GET "+rules+"s", "ruleset", ruleset, func(_ *Request, o *rumSite) Response {
		return Result(map[string]any{"rules": o.rules, "ruleset": shown(o)["ruleset"]})
	})
	on("POST "+rules, "ruleset", ruleset, func(r *Request, o *rumSite) Response {
		_, paid := zone(o.zone)
		if !paid || len(o.rules) >= 5 {
			return Refuse(http.StatusForbidden, 10006, "The plan of this zone has no more rules")
		}
		m := rule("5e1d7c20-94b3-4f7a-8c1f-"+s.ID()[20:], "", true, false)
		if no := written(r, m); no != nil {
			return *no
		}
		m["created"] = time.Now().UTC()
		o.rules = append(o.rules, m)
		return Result(m)
	})
	on("PUT "+rules+"/{rule}", "ruleset", ruleset, func(r *Request, o *rumSite) Response {
		return one(r, o, func(i int) Response {
			if no := written(r, o.rules[i]); no != nil {
				return *no
			}
			return Result(o.rules[i])
		})
	})
	on("DELETE "+rules+"/{rule}", "ruleset", ruleset, func(r *Request, o *rumSite) Response {
		return one(r, o, func(i int) Response {
			id := o.rules[i]["id"]
			o.rules = slices.Delete(o.rules, i, i+1)
			return Result(map[string]any{"id": id})
		})
	})

	type part struct {
		name  string
		share float64
	}
	parts := map[string][]part{
		"requestPath":      {{"/", 0.34}, {"/pricing", 0.17}, {"/blog/faster-checkout", 0.13}, {"/docs", 0.09}, {"/blog", 0.07}, {"/contact", 0.05}, {"/blog/how-we-measure-page-speed-on-slow-phones", 0.04}},
		"countryName":      {{"US", 0.31}, {"DE", 0.18}, {"JP", 0.14}, {"GB", 0.09}, {"FR", 0.07}, {"BR", 0.05}, {"XX", 0.01}},
		"refererHost":      {{"", 0.46}, {"www.google.com", 0.29}, {"news.example.net", 0.08}, {"duckduckgo.com", 0.05}, {"github.com", 0.04}, {"example.com", 0}},
		"userAgentBrowser": {{"Chrome", 0.44}, {"MobileSafari", 0.27}, {"Firefox", 0.11}, {"Safari", 0.09}, {"Edge", 0.07}},
	}
	// answer gives numbers for each hour or day, or each part of them, and for all: it is given the visits and the place among the times.
	answer := func(numbers func(o *rumSite, visits float64, i int) map[string]any) Handler {
		return func(r *Request) Response {
			var in struct {
				Query     string
				Variables struct{ Account, Site, From, To string }
			}
			r.Decode(&in)
			total, groups := []map[string]any{}, []map[string]any{}
			i := slices.IndexFunc(sites, func(o *rumSite) bool { return o.tag == in.Variables.Site && o.visits > 0 })
			if in.Variables.Account == AccountID && i >= 0 {
				o, key, all := sites[i], "", 0.0
				if m := rumKey.FindStringSubmatch(in.Query); m != nil {
					key = m[1]
				}
				group := func(name string, visits float64, i int) {
					g := numbers(o, visits, i)
					g["dimensions"] = map[string]any{"key": name}
					groups = append(groups, g)
				}
				start, _ := time.Parse(time.RFC3339, in.Variables.From)
				end, _ := time.Parse(time.RFC3339, in.Variables.To)
				step, layout, scale := time.Hour, time.RFC3339, 1.0
				if key != "datetimeHour" && end.Sub(start) > 25*time.Hour || key == "date" {
					step, layout, scale = day, time.DateOnly, 14
				}
				for i := 0; !start.Add(time.Duration(i) * step).After(end); i++ {
					at := start.Add(time.Duration(i) * step)
					shape := 0.55 + 0.35*math.Sin(float64(at.Hour()-9)*math.Pi/12) + 0.1*float64(i*7%10)/10
					visits := math.Round(o.visits * shape * scale)
					all += visits
					if key == "datetimeHour" || key == "date" {
						group(at.Format(layout), visits, i)
					}
				}
				for i, p := range parts[key] {
					group(p.name, math.Round(all*p.share), i)
				}
				total = append(total, numbers(o, all, 0))
			}
			body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"total": total, "parts": groups}}}}, "errors": nil})
			return Raw("application/json", body)
		}
	}
	s.HandleGraphQL("rumPageloadEventsAdaptiveGroups", answer(func(_ *rumSite, visits float64, _ int) map[string]any {
		return map[string]any{"count": math.Round(visits*2.6) + 1, "sum": map[string]any{"visits": visits}}
	}))
	s.HandleGraphQL("rumWebVitalsEventsAdaptiveGroups", answer(func(o *rumSite, visits float64, i int) map[string]any {
		wave := 1 + 0.18*float64(i*5%7)/7
		sum := map[string]any{"lcpTotal": visits, "inpTotal": math.Round(visits / 2), "clsTotal": visits}
		p75 := map[string]any{"largestContentfulPaintP75": 1840000 * o.slow * wave, "interactionToNextPaintP75": 96000 * o.slow * wave, "cumulativeLayoutShiftP75": math.Round(48*o.slow*wave) / 1000}
		if i%9 == 5 {
			// Nobody pressed anything in that hour.
			sum["inpTotal"], p75["interactionToNextPaintP75"] = 0, -1
		}
		return map[string]any{"sum": sum, "quantiles": p75}
	}))
}
