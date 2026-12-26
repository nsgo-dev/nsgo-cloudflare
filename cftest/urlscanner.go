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

func init() { services = append(services, urlScannerData) }

// urlScannerData answers Cloudflare's URL Scanner: a few scans, and new ones of any address that take a while. Hosts under .invalid do not open.
func urlScannerData(s *Server) {
	type object = map[string]any
	const base = "/accounts/{account}/urlscanner/v2/"
	// These answers come without the envelope that others have.
	bare := func(v any) Response {
		data, err := json.Marshal(v)
		if err != nil {
			panic(fmt.Sprint("cftest: ", err))
		}
		return Raw("application/json", data)
	}
	type scan struct {
		id, host string
		// waits is how many times it is still asked for in vain.
		waits  int
		report object
	}
	made := 0
	add := func(address, final, title, visibility string, screens []string, malicious bool, at time.Time) *scan {
		made++
		id := fmt.Sprintf("%08x-%04x-4%03x-9%03x-%012x", 0x095be615+made*104729, (0xa8ad+made*7919)&0xffff, (0xc33+made*31)&0xfff, (0xe9c+made*17)&0xfff, 0xc7612fbf6c9f+made*15485863)
		to, _ := url.Parse(final)
		gone := strings.HasSuffix(to.Hostname(), ".invalid")
		request := func(path, method, kind string, status, size int) object {
			return object{"request": object{"request": object{"method": method, "url": to.Scheme + "://" + to.Host + path}}, "response": object{"response": object{"status": status, "mimeType": kind}, "encodedDataLength": size}}
		}
		report := object{
			"task":     object{"uuid": id, "url": address, "time": at.UTC().Format(time.RFC3339Nano), "visibility": visibility, "success": !gone, "status": "Finished", "reportURL": "https://radar.cloudflare.com/scan/" + id, "options": object{"screenshotsResolutions": screens}},
			"page":     object{"url": final, "domain": to.Hostname(), "title": title, "status": "200", "ip": "192.0.2.80", "asn": "AS13335", "asnname": "CLOUDFLARENET", "country": "US", "server": "cloudflare"},
			"verdicts": object{"overall": object{"malicious": malicious, "hasVerdicts": malicious, "categories": []string{}, "tags": []string{}}},
			"meta":     object{"processors": object{"phishing": object{"data": []string{}}, "domainCategories": object{"data": []object{{"name": "Business", "isPrimary": true}, {"name": "Business & Economy", "isPrimary": false}}}}},
			"lists":    object{"certificates": []object{{"subjectName": to.Hostname(), "issuer": "WE1", "validFrom": demoTime.Add(-20 * 24 * time.Hour).Unix(), "validTo": demoTime.Add(70 * 24 * time.Hour).Unix()}}},
			"data": object{"requests": []object{request("/", "GET", "text/html", 200, 14_820), request("/assets/site.css", "GET", "text/css", 200, 38_114), request("/assets/site.js", "GET", "text/javascript", 200, 91_402),
				request("/images/desk.webp", "GET", "image/webp", 200, 182_650), request("/fonts/inter.woff2", "GET", "font/woff2", 200, 48_256), request("/api/session", "POST", "application/json", 401, 64), request("/favicon.ico", "GET", "text/html", 404, 1_204)}},
		}
		if malicious {
			report["verdicts"].(object)["overall"] = object{"malicious": true, "hasVerdicts": true, "categories": []string{"Phishing"}, "tags": []string{"Credential Harvester"}}
			report["meta"].(object)["processors"].(object)["domainCategories"] = object{"data": []object{{"name": "Phishing", "isPrimary": true}, {"name": "New Domains", "isPrimary": false}}}
		}
		if gone {
			report["page"], report["lists"], report["data"] = object{"url": ""}, object{"certificates": []any{}}, object{"requests": []any{}}
		}
		return &scan{id: id, host: to.Hostname(), report: report}
	}
	desktop := []string{"desktop"}
	// The latest are in front.
	scans := []*scan{
		add("http://acme-parcels.example/track?id=8841", "https://login.acme-parcels.example/verify", "Confirm your delivery", "unlisted", []string{"mobile"}, true, demoTime.Add(-3*time.Hour)),
		add("https://shop.example.com/", "https://shop.example.com/", "Acme, furniture for work", "public", desktop, false, demoTime.Add(-26*time.Hour)),
		add("https://partner.example.net/invoice.html", "https://partner.example.net/invoice.html", "Invoice 2026-118", "unlisted", desktop, false, demoTime.Add(-5*24*time.Hour)),
		add("https://old-campaign.invalid/", "https://old-campaign.invalid/", "", "unlisted", desktop, false, demoTime.Add(-12*24*time.Hour)),
	}
	find := func(id string) *scan {
		if at := slices.IndexFunc(scans, func(o *scan) bool { return o.id == id }); at >= 0 {
			return scans[at]
		}
		return nil
	}
	notFound := func() Response { return Refuse(http.StatusNotFound, 404, "Scan not found or not finished yet") }
	s.Handle("GET "+base+"search", func(r *Request) Response {
		size, _ := strconv.Atoi(r.URL.Query().Get("size"))
		results := []object{}
		for _, o := range scans {
			if o.waits > 0 || size > 0 && len(results) == size {
				continue
			}
			requests := o.report["data"].(object)["requests"]
			n := 0
			if list, ok := requests.([]object); ok {
				n = len(list)
			}
			results = append(results, object{"_id": o.id, "task": o.report["task"], "page": o.report["page"], "verdicts": object{"malicious": o.report["verdicts"].(object)["overall"].(object)["malicious"]}, "stats": object{"requests": n}, "result": "https://api.cloudflare.com/client/v4/accounts/" + AccountID + "/urlscanner/v2/result/" + o.id})
		}
		return bare(object{"results": results})
	})
	s.Handle("POST "+base+"scan", func(r *Request) Response {
		var in struct {
			URL, Visibility string
			Screens         []string `json:"screenshotsResolutions"`
		}
		r.Decode(&in)
		a, err := url.Parse(in.URL)
		if err != nil || a.Scheme != "http" && a.Scheme != "https" || !strings.Contains(a.Hostname(), ".") {
			return Refuse(http.StatusBadRequest, 400, "Invalid URL")
		}
		if in.Visibility == "" {
			in.Visibility = "Public"
		}
		if len(in.Screens) == 0 {
			in.Screens = desktop
		}
		o := add(in.URL, in.URL, "Acme", strings.ToLower(in.Visibility), in.Screens, false, demoTime)
		o.waits = 2
		scans = append([]*scan{o}, scans...)
		return bare(object{"uuid": o.id, "url": in.URL, "visibility": strings.ToLower(in.Visibility), "message": "Submission successful", "api": "https://api.cloudflare.com/client/v4/accounts/" + AccountID + "/urlscanner/v2/result/" + o.id, "result": "https://radar.cloudflare.com/scan/" + o.id})
	})
	s.Handle("GET "+base+"result/{id}", func(r *Request) Response {
		o := find(r.PathValue("id"))
		if o == nil {
			return notFound()
		}
		if o.waits > 0 {
			o.waits--
			return notFound()
		}
		return bare(o.report)
	})
	s.Handle("GET "+base+"screenshots/{file}", func(r *Request) Response {
		o := find(strings.TrimSuffix(r.PathValue("file"), ".png"))
		if o == nil {
			return notFound()
		}
		if r.URL.Query().Get("resolution") == "mobile" {
			return Raw("image/png", demoPicture(195, 422, o.host))
		}
		return Raw("image/png", demoPicture(480, 270, o.host))
	})
}
