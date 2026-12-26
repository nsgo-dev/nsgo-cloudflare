package cftest

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"
)

func init() { services = append(services, speedTestsData) }

// speedTestsData answers the zones' speed tests: the first zone has a few pages, one tested every day with a history, and one that failed.
func speedTestsData(s *Server) {
	type object = map[string]any
	n := 0
	id := func() string { n++; return fmt.Sprintf("b5c0f1de-7a3e-4d21-9a60-%012d", n) }
	regions := []object{{"value": "us-central1", "label": "Iowa, USA"}, {"value": "europe-west3", "label": "Frankfurt, Germany"}, {"value": "asia-northeast1", "label": "Tokyo, Japan"}}
	region := func(value string) object {
		if i := slices.IndexFunc(regions, func(r object) bool { return r["value"] == value }); i >= 0 {
			return regions[i]
		}
		return nil
	}
	report := func(device string, score int) object {
		slow := float64(110 - score)
		return object{"deviceType": device, "state": "COMPLETE", "performanceScore": score, "ttfb": 40 + 4*slow, "fcp": 400 + 28*slow, "lcp": 600 + 62*slow, "si": 700 + 50*slow, "tbt": 6 * slow, "tti": 900 + 70*slow, "cls": float64(100-score) / 400,
			"jsonReportUrl": "", "error": nil}
	}
	test := func(url, from string, at time.Time, mobile, desktop int) object {
		return object{"id": id(), "url": url, "date": at, "region": region(from), "scheduleFrequency": nil, "mobileReport": report("MOBILE", mobile), "desktopReport": report("DESKTOP", desktop)}
	}
	started := func(url, from string) object {
		t := test(url, from, time.Now().UTC(), 0, 0)
		t["mobileReport"], t["desktopReport"] = object{"deviceType": "MOBILE", "state": "RUNNING"}, object{"deviceType": "DESKTOP", "state": "RUNNING"}
		return t
	}
	type page struct {
		url, from, every string
		tests            []object
	}
	home := &page{url: "example.com", from: "us-central1", every: "DAILY"}
	for i, score := range []int{58, 61, 55, 63, 72, 78, 76, 81} {
		home.tests = slices.Insert(home.tests, 0, test(home.url, home.from, demoTime.AddDate(0, 0, i-8), score, score+16))
	}
	docs := &page{url: "docs.example.com/start", from: "europe-west3", tests: []object{test("docs.example.com/start", "europe-west3", demoTime.AddDate(0, 0, -2), 92, 99)}}
	old := &page{url: "staging.example.com", from: "us-central1", tests: []object{test("staging.example.com", "us-central1", demoTime.AddDate(0, 0, -5), 0, 0)}}
	for _, device := range []string{"mobileReport", "desktopReport"} {
		old.tests[0][device] = object{"state": "FAILED", "error": object{"code": "NOT_REACHABLE", "detail": "Details: net::ERR_CONNECTION_CLOSED", "finalDisplayedUrl": "staging.example.com"}}
	}
	pages := map[string][]*page{ZoneID: {home, docs, old}}
	left := map[string]int{ZoneID: 42}
	remaining := func(zone string) int {
		if v, ok := left[zone]; ok {
			return v
		}
		return 1
	}
	schedules := func(zone string) int {
		of := 1
		if zone == ZoneID {
			of = 5
		}
		for _, p := range pages[zone] {
			if p.every != "" {
				of--
			}
		}
		return max(of, 0)
	}
	find := func(r *Request, from string) *page {
		for _, p := range pages[r.PathValue("zone")] {
			if p.url == r.PathValue("url") && (from == "" || p.from == from) {
				return p
			}
		}
		return nil
	}
	// start adds a running test to the page, which it makes if there is none.
	start := func(r *Request, from string) (*page, *Response) {
		zone := r.PathValue("zone")
		switch {
		case region(from) == nil:
			no := Refuse(http.StatusBadRequest, 1001, "invalid region")
			return nil, &no
		case remaining(zone) == 0:
			no := Refuse(http.StatusForbidden, 1002, "the quota of tests for this month is used up")
			return nil, &no
		}
		left[zone] = remaining(zone) - 1
		p := find(r, from)
		if p == nil {
			p = &page{url: r.PathValue("url"), from: from}
			pages[zone] = append(pages[zone], p)
		}
		p.tests = slices.Insert(p.tests, 0, started(p.url, from))
		return p, nil
	}
	s.Handle("GET /zones/{zone}/speed_api/availabilities", func(r *Request) Response {
		plans := func(free, pro, business, enterprise int) object {
			return object{"value": object{"free": free, "pro": pro, "business": business, "enterprise": enterprise}}
		}
		plan := "free"
		if r.PathValue("zone") == ZoneID {
			plan = "pro"
		}
		return Result(object{"quota": object{"plan": plan, "quotasPerPlan": plans(5, 50, 100, 150), "scheduleQuotasPerPlan": plans(1, 5, 10, 15), "remainingTests": remaining(r.PathValue("zone")), "remainingSchedules": schedules(r.PathValue("zone"))},
			"regions": regions, "regionsPerPlan": object{"free": regions, "pro": regions, "business": regions, "enterprise": regions}})
	})
	s.Handle("GET /zones/{zone}/speed_api/pages", func(r *Request) Response {
		list := []object{}
		for _, p := range pages[r.PathValue("zone")] {
			o := object{"url": p.url, "region": region(p.from), "scheduleFrequency": nil, "tests": p.tests[:min(len(p.tests), 1)]}
			if p.every != "" {
				o["scheduleFrequency"] = p.every
			}
			list = append(list, o)
		}
		return Result(list)
	})
	s.Handle("GET /zones/{zone}/speed_api/pages/{url}/tests", func(r *Request) Response {
		p := find(r, r.URL.Query().Get("region"))
		if p == nil {
			return Page(r, []object{})
		}
		answer := Page(r, slices.Clone(p.tests))
		// Whoever looks a second time finds it done.
		if t := p.tests[0]; t["mobileReport"].(object)["state"] == "RUNNING" {
			done := test(p.url, p.from, t["date"].(time.Time), 84, 97)
			done["id"] = t["id"]
			p.tests[0] = done
		}
		return answer
	})
	s.Handle("POST /zones/{zone}/speed_api/pages/{url}/tests", func(r *Request) Response {
		var in struct {
			Region string `json:"region"`
		}
		r.Decode(&in)
		p, no := start(r, in.Region)
		if no != nil {
			return *no
		}
		return Result(p.tests[0])
	})
	s.Handle("POST /zones/{zone}/speed_api/schedule/{url}", func(r *Request) Response {
		q := r.URL.Query()
		if every := q.Get("frequency"); every != "DAILY" && every != "WEEKLY" {
			return Refuse(http.StatusBadRequest, 1001, "invalid frequency "+strconv.Quote(every))
		}
		if schedules(r.PathValue("zone")) == 0 {
			return Refuse(http.StatusForbidden, 1003, "the quota of scheduled tests is used up")
		}
		p, no := start(r, q.Get("region"))
		if no != nil {
			return *no
		}
		p.every = q.Get("frequency")
		return Result(object{"schedule": object{"url": p.url, "region": p.from, "frequency": p.every}, "test": p.tests[0]})
	})
	s.Handle("DELETE /zones/{zone}/speed_api/schedule/{url}", func(r *Request) Response {
		p := find(r, r.URL.Query().Get("region"))
		if p == nil || p.every == "" {
			return Refuse(http.StatusNotFound, 1004, "schedule not found")
		}
		p.every = ""
		return Result(object{"count": 1})
	})
}
