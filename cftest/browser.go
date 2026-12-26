package cftest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, browserData) }

// browserData answers Cloudflare Browser Run: what its browsers make of any address, crawls that get further each time they are asked for, and a few browser sessions. Hosts under .invalid do not exist.
func browserData(s *Server) {
	type object = map[string]any
	const base = "/accounts/{account}/browser-rendering/"
	made := 0
	uuid := func() string {
		made++
		return fmt.Sprintf("%08x-%04x-4%03x-8%03x-%012x", 0x5c1e90b3+made*104729, (0x71a4+made*7919)&0xffff, (0x3d2+made*31)&0xfff, (0x9b+made*17)&0xfff, 0x2f8b60d1c74e+made*15485863)
	}
	bad := func(why string) Response { return Refuse(http.StatusBadRequest, 6002, why) }
	// address is the page that r asks for.
	address := func(r *Request) (*url.URL, *Response) {
		var in struct {
			URL string `json:"url"`
		}
		r.Decode(&in)
		a, err := url.Parse(in.URL)
		if err != nil || a.Scheme != "http" && a.Scheme != "https" || a.Host == "" {
			refusal := bad("Invalid url")
			return nil, &refusal
		}
		if strings.HasSuffix(a.Hostname(), ".invalid") {
			refusal := Refuse(http.StatusUnprocessableEntity, 6003, "net::ERR_NAME_NOT_RESOLVED at "+in.URL)
			return nil, &refusal
		}
		return a, nil
	}
	action := func(name string, build func(r *Request, a *url.URL) Response) {
		s.Handle("POST "+base+name, func(r *Request) Response {
			a, refusal := address(r)
			if refusal != nil {
				return *refusal
			}
			answer := build(r, a)
			answer.Header = http.Header{"X-Browser-Ms-Used": {"1840"}}
			return answer
		})
	}
	action("screenshot", func(r *Request, a *url.URL) Response {
		var in struct {
			Viewport struct{ Width, Height int }
			Options  struct{ FullPage bool } `json:"screenshotOptions"`
		}
		r.Decode(&in)
		w, h := in.Viewport.Width, in.Viewport.Height
		if w == 0 || h == 0 {
			w, h = 1920, 1080
		}
		if in.Options.FullPage {
			h *= 2
		}
		// A small one draws as fast as a test needs it.
		return Raw("image/png", demoPicture(w/3, h/3, a.Host))
	})
	action("pdf", func(_ *Request, a *url.URL) Response {
		return Raw("application/pdf", []byte("%PDF-1.4\n% "+a.String()+"\n"+strings.Repeat("0 ", 40_000)+"\n%%EOF\n"))
	})
	action("markdown", func(_ *Request, a *url.URL) Response { return Result(demoSite[0].markdown(a.Host)) })
	action("content", func(_ *Request, a *url.URL) Response { return Result(demoSite[0].html()) })
	action("links", func(_ *Request, a *url.URL) Response {
		links := []string{}
		for _, g := range demoSite {
			links = append(links, a.Scheme+"://"+a.Host+g.path)
		}
		// A page often leads to the same place twice.
		return Result(append(links, links[1], "https://www.cloudflare.com/"))
	})

	type job struct {
		id, state string
		records   []object
		finished  int
		seconds   float64
	}
	var jobs []*job
	s.Handle("POST "+base+"crawl", func(r *Request) Response {
		a, refusal := address(r)
		if refusal != nil {
			return *refusal
		}
		var in struct {
			Limit   int
			Formats []string
		}
		r.Decode(&in)
		if in.Limit == 0 {
			in.Limit = 10
		}
		j := &job{id: uuid(), state: "running"}
		for _, g := range demoSite[:min(in.Limit, len(demoSite))] {
			at := a.Scheme + "://" + a.Host + g.path
			record := object{"url": at, "status": g.state, "outcome": g.outcome, "metadata": object{"status": g.status, "title": g.title, "url": at}}
			if g.state == "completed" && slices.Contains(in.Formats, "markdown") {
				record["markdown"] = g.markdown(a.Host)
			} else if g.state == "completed" {
				record["html"] = g.html()
			}
			j.records = append(j.records, record)
		}
		jobs = append(jobs, j)
		return Result(j.id)
	})
	find := func(id string) *job {
		if at := slices.IndexFunc(jobs, func(j *job) bool { return j.id == id }); at >= 0 {
			return jobs[at]
		}
		return nil
	}
	unknown := func() Response { return Refuse(http.StatusNotFound, 6004, "Crawl job not found") }
	s.Handle("GET "+base+"crawl/{id}", func(r *Request) Response {
		j := find(r.PathValue("id"))
		if j == nil {
			return unknown()
		}
		if j.state == "running" && r.URL.Query().Get("limit") == "1" {
			j.finished = min(j.finished+3, len(j.records))
			j.seconds += 4.2
			if j.finished == len(j.records) {
				j.state = "completed"
			}
		}
		var records []object
		for i, record := range j.records {
			if i >= j.finished {
				state := "queued"
				if j.state == "cancelled_by_user" {
					state = "cancelled"
				}
				record = object{"url": record["url"], "status": state}
			}
			if want := r.URL.Query().Get("status"); want == "" || want == record["status"] {
				records = append(records, record)
			}
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		from, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
		from = min(from, len(records))
		answer := object{"id": j.id, "status": j.state, "total": len(j.records), "finished": j.finished, "browserSecondsUsed": j.seconds, "robots": []any{}}
		if limit > 0 && from+limit < len(records) {
			records, answer["cursor"] = records[from:from+limit], from+limit
		} else {
			records = records[from:]
		}
		answer["records"] = append([]object{}, records...)
		return Result(answer)
	})
	s.Handle("DELETE "+base+"crawl/{id}", func(r *Request) Response {
		j := find(r.PathValue("id"))
		if j == nil {
			return unknown()
		}
		if j.state == "running" {
			j.state = "cancelled_by_user"
		}
		return Result(object{"job_id": j.id, "message": "Crawl job cancelled successfully"})
	})

	ms := func(t time.Time) float64 { return float64(t.UnixMilli()) }
	session := func(started time.Duration) object {
		return object{"sessionId": uuid(), "startTime": ms(demoTime.Add(-started)), "lastUpdated": ms(demoTime.Add(-started))}
	}
	ended := func(o object, after time.Duration, reason int, text string) object {
		o["endTime"], o["closeReason"], o["closeReasonText"] = o["startTime"].(float64)+float64(after.Milliseconds()), reason, text
		return o
	}
	used := session(4 * time.Minute)
	used["connectionId"], used["connectionStartTime"] = uuid(), used["startTime"]
	sessions := []object{used, ended(session(26*time.Minute), 95*time.Second, 1, "NormalClosure"), session(31 * time.Minute),
		ended(session(3*time.Hour), 10*time.Minute, 2, "BrowserIdle"), ended(session(5*time.Hour), 41*time.Second, 3, "ChromiumCrashed")}
	// The sessions come without the envelope that other answers have.
	bare := func(v any) Response {
		data, err := json.Marshal(v)
		if err != nil {
			panic(fmt.Sprint("cftest: ", err))
		}
		return Raw("application/json", data)
	}
	s.Handle("GET "+base+"devtools/session", func(r *Request) Response {
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		list := sessions[min(offset, len(sessions)):]
		if limit > 0 {
			list = list[:min(limit, len(list))]
		}
		return bare(append([]object{}, list...))
	})
	s.Handle("DELETE "+base+"devtools/browser/{id}", func(r *Request) Response {
		at := slices.IndexFunc(sessions, func(o object) bool { return o["sessionId"] == r.PathValue("id") })
		if at < 0 {
			return Refuse(http.StatusNotFound, 6005, "Session not found")
		}
		if sessions[at]["endTime"] == nil {
			ended(sessions[at], time.Minute, 1, "NormalClosure")
			delete(sessions[at], "connectionId")
		}
		return bare(object{"status": "closing"})
	})
}

// demoPage is a page of the site that every address of the demo is.
type demoPage struct {
	path, title, text, state, outcome string
	status                            int
}

var demoSite = []demoPage{
	{"/", "Acme, furniture for work", "Desks and chairs that stay with you for years.", "completed", "success", 200},
	{"/products", "Products", "Standing desks, chairs and lamps, made in small runs.", "completed", "success", 200},
	{"/products/standing-desk", "Standing desk", "Goes from 62 to 128 centimetres and carries 120 kilograms.", "completed", "success", 200},
	{"/guides/assembly", "How to assemble a desk", "You need the key in the box, and about twenty minutes.", "completed", "success", 200},
	{"/cart", "", "", "disallowed", "robots_disallowed", 0},
	{"/spring-sale", "", "", "errored", "page_error", 404},
	{"/about", "About Acme", "Eleven people in a workshop by the river.", "completed", "success", 200},
	{"/catalogue.pdf", "", "", "skipped", "unsupported_content_type", 0},
}

func (g demoPage) markdown(host string) string {
	return "# " + g.title + "\n\n" + g.text + "\n\n- [Products](https://" + host + "/products)\n- [How to assemble a desk](https://" + host + "/guides/assembly)\n"
}

func (g demoPage) html() string {
	return "<!doctype html>\n<html lang=\"en\">\n<head>\n  <title>" + g.title + "</title>\n</head>\n<body>\n  <h1>" + g.title + "</h1>\n  <p>" + g.text + "</p>\n  <a href=\"/products\">Products</a>\n</body>\n</html>\n"
}
