package cftest

import (
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func init() { services = append(services, turnstileData) }

// turnstileData answers the account's Turnstile widgets. Listing them leaves their secrets out, as Cloudflare does.
func turnstileData(s *Server) {
	var widgets []map[string]any
	key := func(prefix string) string { return prefix + strings.ToUpper(s.ID()[24:]) }
	add := func(name, mode, clearance, region string, domains ...string) map[string]any {
		w := map[string]any{"sitekey": key("0x4AAAAAAADn"), "secret": key("0x4AAAAAAADnPIDROrmt1Wwj") + "k3y", "name": name, "mode": mode, "domains": domains, "clearance_level": clearance, "region": region,
			"bot_fight_mode": false, "ephemeral_id": false, "offlabel": false, "created_on": demoTime.Add(-90 * 24 * time.Hour), "modified_on": demoTime}
		widgets = append(widgets, w)
		return w
	}
	add("Sign in", "managed", "no_clearance", "world", "example.com")["offlabel"] = true
	add("Newsletter", "invisible", "no_clearance", "world", "example.com", "blog.example.net", "news.example.net", "events.example.net")
	add("Checkout", "non-interactive", "managed", "world", "shop.example.com")
	// The first is busy, and nobody met the last yet.
	solved := map[string][]int{}
	for i, w := range widgets[:len(widgets)-1] {
		solved[w["sitekey"].(string)] = [][]int{{18420, 1310, 15240, 15980, 214}, {2960, 0, 2610, 2570, 9}}[i]
	}
	s.HandleGraphQL("turnstileAdaptiveGroups", func(r *Request) Response {
		var in struct {
			Variables struct{ Account, Sitekey string }
		}
		r.Decode(&in)
		events := []map[string]any{}
		for i, n := range solved[in.Variables.Sitekey] {
			if n > 0 {
				events = append(events, map[string]any{"count": n, "dimensions": map[string]any{"eventType": []string{"challenge_issued", "challenge_interactive_solved", "challenge_non_interactive_solved", "challenge_non_interactive_siteverify_solved", "challenge_siteverify_failed_invalid_token"}[i]}})
			}
		}
		return workersGraph(map[string]any{"events": events})
	})
	public := func(w map[string]any) map[string]any {
		shown := map[string]any{}
		for k, v := range w {
			if k != "secret" {
				shown[k] = v
			}
		}
		return shown
	}
	on := func(pattern string, do func(r *Request, w map[string]any) Response) {
		s.Handle(pattern, func(r *Request) Response {
			i := slices.IndexFunc(widgets, func(w map[string]any) bool { return w["sitekey"] == r.PathValue("sitekey") })
			if i < 0 || r.PathValue("account") != AccountID {
				return Refuse(http.StatusNotFound, 10404, "Widget not found")
			}
			return do(r, widgets[i])
		})
	}
	// refused is why a widget cannot be this, nil when it can. An account without an Enterprise plan has ten domains for each.
	refused := func(name, mode, clearance string, domains []string) *Response {
		why := ""
		switch {
		case name == "" || utf8.RuneCountInString(name) > 254:
			why = "Invalid name"
		case !slices.Contains([]string{"managed", "non-interactive", "invisible"}, mode):
			why = "Invalid mode"
		case !slices.Contains([]string{"", "no_clearance", "jschallenge", "managed", "interactive"}, clearance):
			why = "Invalid clearance level"
		case len(domains) == 0 || slices.ContainsFunc(domains, func(d string) bool { return net.ParseIP(d) == nil && strings.ContainsAny(d, "/:*") }):
			why = "Invalid domain"
		case len(domains) > 10:
			why = "A widget has at most 10 domains"
		default:
			return nil
		}
		resp := Refuse(http.StatusBadRequest, 10400, why)
		return &resp
	}
	s.Handle("GET /accounts/{account}/challenges/widgets", func(r *Request) Response {
		list := []map[string]any{}
		if r.PathValue("account") == AccountID {
			for _, w := range widgets {
				list = append(list, public(w))
			}
		}
		return Page(r, list)
	})
	s.Handle("POST /accounts/{account}/challenges/widgets", func(r *Request) Response {
		var in struct {
			Name, Mode, Region string
			Clearance          string `json:"clearance_level"`
			Domains            []string
		}
		r.Decode(&in)
		if no := refused(in.Name, in.Mode, in.Clearance, in.Domains); no != nil {
			return *no
		}
		if in.Region == "" {
			in.Region = "world"
		}
		w := add(in.Name, in.Mode, in.Clearance, in.Region, in.Domains...)
		w["created_on"], w["modified_on"] = time.Now().UTC(), time.Now().UTC()
		return Result(w)
	})
	const one = "/accounts/{account}/challenges/widgets/{sitekey}"
	on("GET "+one, func(_ *Request, w map[string]any) Response { return Result(w) })
	on("PUT "+one, func(r *Request, w map[string]any) Response {
		var in struct {
			Name, Mode string
			Clearance  string `json:"clearance_level"`
			Domains    []string
		}
		r.Decode(&in)
		if no := refused(in.Name, in.Mode, in.Clearance, in.Domains); no != nil {
			return *no
		}
		w["bot_fight_mode"], w["ephemeral_id"], w["offlabel"], w["clearance_level"] = false, false, false, "no_clearance"
		r.Decode(&w)
		w["modified_on"] = time.Now().UTC()
		return Result(w)
	})
	on("DELETE "+one, func(_ *Request, w map[string]any) Response {
		widgets = slices.DeleteFunc(widgets, func(o map[string]any) bool { return o["sitekey"] == w["sitekey"] })
		return Result(w)
	})
	on("POST "+one+"/rotate_secret", func(_ *Request, w map[string]any) Response {
		w["secret"] = key("0x4AAAAAAADnPIDROrmt1Wwj") + "k3y"
		return Result(w)
	})
}
