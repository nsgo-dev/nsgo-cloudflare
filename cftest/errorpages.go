package cftest

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"
)

func init() { services = append(services, errorPagesData) }

// errorPagesData answers the error pages of zones. Only the first zone has pages of its own.
func errorPagesData(s *Server) {
	type m = map[string]any
	kinds := []struct{ id, description, target, token string }{
		{"waf_block", "WAF Block", "block:waf", ""},
		{"ip_block", "IP/Country Block", "block:ip-ban", ""},
		{"ratelimit_block", "Rate Limiting Block", "block:rate-limit", ""},
		{"500_errors", "500 Class Errors", "error:500s", "::CLOUDFLARE_ERROR_500S_BOX::"},
		{"1000_errors", "1000 Class Errors", "error:1000s", "::CLOUDFLARE_ERROR_1000S_BOX::"},
		{"managed_challenge", "Managed Challenge / I'm Under Attack Mode", "block:managed-challenge", "::CAPTCHA_BOX::"},
		{"country_challenge", "Country Challenge", "block:country-challenge", "::CAPTCHA_BOX::"},
		{"waf_challenge", "WAF Challenge", "block:waf-challenge", "::CAPTCHA_BOX::"},
		{"basic_challenge", "Interactive Challenge", "block:basic-sec-captcha", "::CAPTCHA_BOX::"},
		{"under_attack", "Non-Interactive Challenge", "challenge:under-attack", "::IM_UNDER_ATTACK_BOX::"},
	}
	type own struct {
		url      string
		modified time.Time
	}
	pages := map[string]map[string]own{ZoneID: {"500_errors": {"https://example.com/errors/500.html", demoTime.Add(-60 * 24 * time.Hour)}, "waf_block": {"https://example.com/errors/blocked.html", demoTime.Add(-60 * 24 * time.Hour)}}}
	shown := func(zone string, i int) m {
		k := kinds[i]
		page := m{"id": k.id, "description": k.description, "created_on": demoTime.Add(-400 * 24 * time.Hour), "modified_on": demoTime.Add(-400 * 24 * time.Hour), "preview_target": k.target, "required_tokens": []string{}, "state": "default", "url": nil}
		if k.token != "" {
			page["required_tokens"] = []string{k.token}
		}
		if p, ok := pages[zone][k.id]; ok {
			page["state"], page["url"], page["modified_on"] = "customized", p.url, p.modified
		}
		return page
	}
	s.Handle("GET /zones/{zone}/custom_pages", func(r *Request) Response {
		list := make([]any, len(kinds))
		for i := range kinds {
			list[i] = shown(r.PathValue("zone"), i)
		}
		return Result(list)
	})
	s.Handle("PUT /zones/{zone}/custom_pages/{kind}", func(r *Request) Response {
		var in struct{ State, URL string }
		r.Decode(&in)
		zone, kind := r.PathValue("zone"), r.PathValue("kind")
		i := -1
		for at, k := range kinds {
			if k.id == kind {
				i = at
			}
		}
		// Neither the wording nor the codes of these refusals are in the documentation, only that the Free plan has no pages of its own and that Cloudflare has to reach the page.
		u, err := url.Parse(in.URL)
		switch {
		case i < 0:
			return Refuse(http.StatusNotFound, 1001, fmt.Sprintf("Invalid custom page identifier %q", kind))
		case !slices.Contains([]string{"default", "customized"}, in.State):
			return Refuse(http.StatusBadRequest, 1002, "Invalid value for state")
		case in.State == "default":
			delete(pages[zone], kind)
			return Result(shown(zone, i))
		case s.plan(zone) == "free":
			return Refuse(http.StatusForbidden, 1003, "Custom pages are not available on the Free plan")
		case err != nil || u.Host == "":
			return Refuse(http.StatusBadRequest, 1004, "Invalid value for url")
		}
		if pages[zone] == nil {
			pages[zone] = map[string]own{}
		}
		pages[zone][kind] = own{in.URL, time.Now().UTC()}
		return Result(shown(zone, i))
	})
}
