package firewall

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// Script is a file of JavaScript that visitors' browsers loaded on the zone's pages.
type Script struct {
	ID, URL string
	// Host is that of the pages.
	Host string
	// Status is ScriptActive, ScriptInfrequent or ScriptInactive.
	Status      string
	First, Last time.Time
	// Pages are some of those that load it.
	Pages []string
	// Integrity is how sure Cloudflare is that the script does no harm, from 1 to 99, or 0 where it did not look, as on the smaller plans. Malware, Magecart and Cryptomining say so for one kind of harm each.
	Integrity, Malware, Magecart, Cryptomining int
	// Reported says that its URL or domain is known to be malicious, and Categories as what.
	Reported   bool
	Categories []string
}

// How often browsers report a Script.
const (
	ScriptActive     = "active"
	ScriptInfrequent = "infrequent"
	ScriptInactive   = "inactive"
)

// maliciousBelow is the integrity score under which Cloudflare's dashboard calls a script malicious.
const maliciousBelow = 10

// Malicious reports whether Cloudflare takes s for harmful.
func (s Script) Malicious() bool {
	return s.Reported || s.Integrity > 0 && s.Integrity < maliciousBelow
}

// Scripts are what the browsers of a zone's visitors loaded in the last 30 days.
type Scripts struct {
	// Watched says that Cloudflare looks for them. Those it found before it stopped are still there for a while.
	Watched bool
	List    []Script
}

// scriptsPage is the most Cloudflare lists at once.
const scriptsPage = 100

// Scripts returns the zone's scripts, the malicious ones first.
func (c *Client) Scripts(ctx context.Context, zoneID string) (Scripts, error) {
	path := "zones/" + url.PathEscape(zoneID) + "/page_shield"
	var now struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, path, nil, nil, &now); err != nil {
		return Scripts{}, err
	}
	all := Scripts{Watched: now.Enabled}
	for page := 1; ; page++ {
		var some []struct {
			ID           string    `json:"id"`
			URL          string    `json:"url"`
			Host         string    `json:"host"`
			Status       string    `json:"status"`
			First        time.Time `json:"first_seen_at"`
			Last         time.Time `json:"last_seen_at"`
			FirstPage    string    `json:"first_page_url"`
			Pages        []string  `json:"page_urls"`
			Integrity    int       `json:"js_integrity_score"`
			Malware      int       `json:"malware_score"`
			Magecart     int       `json:"magecart_score"`
			Cryptomining int       `json:"cryptomining_score"`
			ByURL        bool      `json:"url_reported_malicious"`
			ByDomain     bool      `json:"domain_reported_malicious"`
			OfURL        []string  `json:"malicious_url_categories"`
			OfDomain     []string  `json:"malicious_domain_categories"`
		}
		q := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(scriptsPage)}, "status": {ScriptActive + "," + ScriptInfrequent + "," + ScriptInactive}, "prioritize_malicious": {"true"}}
		if err := c.session.JSON(ctx, http.MethodGet, path+"/scripts", q, nil, &some); err != nil {
			return Scripts{}, err
		}
		for _, s := range some {
			// What was found meanwhile moves the others to the next page.
			if slices.ContainsFunc(all.List, func(o Script) bool { return o.ID == s.ID }) {
				continue
			}
			pages := s.Pages
			if s.FirstPage != "" && !slices.Contains(pages, s.FirstPage) {
				pages = append([]string{s.FirstPage}, pages...)
			}
			categories := s.OfURL
			for _, name := range s.OfDomain {
				if !slices.Contains(categories, name) {
					categories = append(categories, name)
				}
			}
			all.List = append(all.List, Script{ID: s.ID, URL: s.URL, Host: s.Host, Status: s.Status, First: s.First, Last: s.Last, Pages: pages, Integrity: s.Integrity, Malware: s.Malware, Magecart: s.Magecart, Cryptomining: s.Cryptomining,
				Reported: s.ByURL || s.ByDomain, Categories: categories})
		}
		if len(some) < scriptsPage {
			return all, nil
		}
	}
}
