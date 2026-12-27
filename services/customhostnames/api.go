// Package customhostnames manages a zone's custom hostnames, which Cloudflare for SaaS serves from the zone for its customers' own domains, and shows them as a view.
package customhostnames

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/custom_hostnames"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Client manages custom hostnames.
type Client struct {
	session *session.Session
	hosts   *custom_hostnames.CustomHostnameService
}

// NewClient returns a client that uses s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, hosts: custom_hostnames.NewCustomHostnameService(s.Options()...)}
}

// The states of a hostname, or of a fallback origin, that the view tells apart; Cloudflare has more, which pass by.
const (
	StatusActive  = "active"
	StatusPending = "pending"
	// StatusMoved is a hostname that no longer leads here, or did not within the seven days Cloudflare asks. StatusDeleted is what becomes of it seven days later.
	StatusMoved   = "moved"
	StatusDeleted = "deleted"
	// StatusBlocked is one that Cloudflare does not take, as after abuse.
	StatusBlocked = "blocked"
)

// How the owner of a hostname shows that Cloudflare may issue a certificate for it.
const (
	// ByHTTP needs nothing once the hostname leads here: Cloudflare answers for it.
	ByHTTP = "http"
	// ByTXT needs a TXT record.
	ByTXT = "txt"
	// ByEmail sends a letter to the domain's owner.
	ByEmail = "email"
)

// Methods are the ways of validation a certificate can have.
var Methods = []string{ByHTTP, ByTXT, ByEmail}

// MinTLSVersions are the oldest versions of TLS a hostname can still take.
var MinTLSVersions = []string{"1.0", "1.1", "1.2", "1.3"}

// PerPage is how many hostnames a page of List has.
const PerPage = 50

// Hostname is a customer's domain that this zone answers for.
type Hostname struct {
	ID, Name string
	// Status is StatusActive once the hostname is shown to belong here.
	Status string
	// Problems are why it is not, in Cloudflare's words.
	Problems []string
	Created  time.Time
	// Origin is the zone's record that gets the hostname's requests, empty for the fallback origin.
	Origin string
	// Ownership is the TXT record that shows whose the hostname is before it leads here, and Page a file that does the same. Either is empty once it is of no use.
	Ownership Record
	Page      File
	// Certificate is what visitors get, which is not there for a hostname without TLS.
	Certificate Certificate
}

// Ready reports whether Cloudflare's side is done: visitors reach the hostname as soon as it leads here.
func (h Hostname) Ready() bool {
	return h.Status == StatusActive && h.Certificate.Status == StatusActive
}

// Record is a DNS record to add.
type Record struct{ Type, Name, Value string }

// File is a text to serve at URL.
type File struct{ URL, Body string }

// Certificate is a hostname's.
type Certificate struct {
	ID, Status string
	// Method is one of Methods, and Authority who issues it, such as "google".
	Method, Authority string
	// Uploaded is a certificate from elsewhere, which only Cloudflare's API puts there. Its Method and MinTLS cannot change here: Cloudflare would issue one of its own in its place.
	Uploaded bool
	// MinTLS is one of MinTLSVersions, empty for the zone's.
	MinTLS   string
	Wildcard bool
	Expires  time.Time
	// Problems are why it is not issued, in Cloudflare's words.
	Problems []string
	// Records, Pages and Emails are what its Method waits for: records to add, files to serve, and addresses that got a letter. Cloudflare has them some seconds after a hostname is added.
	Records []Record
	Pages   []File
	Emails  []string
	// Delegation are records that let Cloudflare answer for this certificate and every later one. They are instead of Records.
	Delegation []Record
}

// Add is a hostname to add.
type Add struct {
	Name, Origin, Method, MinTLS string
}

// Page is a part of a zone's list.
type Page struct {
	Hostnames []Hostname
	// Number counts pages from 1. More says that there is another one, and Total how many hostnames there are.
	Number, Total int
	More          bool
}

// Fallback is the zone's record that gets the requests of every hostname without an origin of its own.
type Fallback struct {
	// Origin is empty while there is none.
	Origin string
	// Status is StatusActive once it gets requests.
	Status   string
	Problems []string
}

// Quota is how many hostnames the zone can have.
type Quota struct{ Allocated, Used int }

// wire is a hostname as Cloudflare writes it.
type wire struct {
	ID        string   `json:"id"`
	Hostname  string   `json:"hostname"`
	Status    string   `json:"status"`
	Problems  []string `json:"verification_errors"`
	Created   string   `json:"created_at"`
	Origin    string   `json:"custom_origin_server"`
	Ownership struct {
		Name  string `json:"name"`
		Type  string `json:"type"`
		Value string `json:"value"`
	} `json:"ownership_verification"`
	Page struct {
		URL  string `json:"http_url"`
		Body string `json:"http_body"`
	} `json:"ownership_verification_http"`
	SSL struct {
		ID        string       `json:"id"`
		Status    string       `json:"status"`
		Method    string       `json:"method"`
		Authority string       `json:"certificate_authority"`
		Wildcard  bool         `json:"wildcard"`
		Uploaded  string       `json:"custom_certificate"`
		Pack      []any        `json:"custom_cert_bundle"`
		Expires   string       `json:"expires_on"`
		Records   []validation `json:"validation_records"`
		Delegated []validation `json:"dcv_delegation_records"`
		Problems  []struct {
			Message string `json:"message"`
		} `json:"validation_errors"`
		Settings struct {
			MinTLS string `json:"min_tls_version"`
		} `json:"settings"`
	} `json:"ssl"`
}

type validation struct {
	TXTName  string   `json:"txt_name"`
	TXTValue string   `json:"txt_value"`
	URL      string   `json:"http_url"`
	Body     string   `json:"http_body"`
	CNAME    string   `json:"cname"`
	Target   string   `json:"cname_target"`
	Emails   []string `json:"emails"`
}

func (w wire) hostname() Hostname {
	h := Hostname{ID: w.ID, Name: w.Hostname, Status: w.Status, Problems: w.Problems, Origin: w.Origin, Page: File{w.Page.URL, w.Page.Body},
		Certificate: Certificate{ID: w.SSL.ID, Status: w.SSL.Status, Method: w.SSL.Method, Authority: w.SSL.Authority, MinTLS: w.SSL.Settings.MinTLS, Wildcard: w.SSL.Wildcard, Uploaded: w.SSL.Uploaded != "" || len(w.SSL.Pack) > 0}}
	if w.Ownership.Name != "" {
		h.Ownership = Record{strings.ToUpper(w.Ownership.Type), w.Ownership.Name, w.Ownership.Value}
	}
	h.Created, _ = time.Parse(time.RFC3339, w.Created)
	c := &h.Certificate
	// It is empty for a certificate that is not issued yet.
	c.Expires, _ = time.Parse(time.RFC3339, w.SSL.Expires)
	for _, p := range w.SSL.Problems {
		c.Problems = append(c.Problems, p.Message)
	}
	for _, v := range w.SSL.Records {
		switch {
		case v.TXTName != "":
			c.Records = append(c.Records, Record{"TXT", v.TXTName, v.TXTValue})
		case v.CNAME != "":
			c.Records = append(c.Records, Record{"CNAME", v.CNAME, v.Target})
		case v.URL != "":
			c.Pages = append(c.Pages, File{v.URL, v.Body})
		}
		c.Emails = append(c.Emails, v.Emails...)
	}
	for _, v := range w.SSL.Delegated {
		if v.CNAME != "" {
			c.Delegation = append(c.Delegation, Record{"CNAME", v.CNAME, v.Target})
		}
	}
	return h
}

// List returns page number of the zone's hostnames whose names hold search, all when it is empty, in Cloudflare's order.
func (c *Client) List(ctx context.Context, zoneID, search string, number int) (Page, error) {
	params := custom_hostnames.CustomHostnameListParams{ZoneID: sdk.String(zoneID), Page: sdk.Float(float64(number)), PerPage: sdk.Float(float64(PerPage))}
	if search != "" {
		params.Hostname.Value, params.Hostname.Present = custom_hostnames.CustomHostnameListParamsHostname{Contain: sdk.String(search)}, true
	}
	found, err := c.hosts.List(ctx, params)
	if err != nil {
		return Page{}, err
	}
	var info struct {
		Total int `json:"total_count"`
	}
	// The SDK has no name for the total. An answer without one leaves it zero.
	_ = json.Unmarshal([]byte(found.ResultInfo.JSON.RawJSON()), &info)
	p := Page{Hostnames: make([]Hostname, len(found.Result)), Number: number, Total: info.Total}
	for i := range found.Result {
		// The SDK has no names for some of what an answer holds, such as why validation failed in the list.
		var w wire
		if err := json.Unmarshal([]byte(found.Result[i].JSON.RawJSON()), &w); err != nil {
			return Page{}, err
		}
		p.Hostnames[i] = w.hostname()
	}
	p.More = len(p.Hostnames) > 0 && (number*PerPage < p.Total || p.Total == 0 && len(p.Hostnames) == PerPage)
	return p, nil
}

// Get returns the hostname id with all its records.
func (c *Client) Get(ctx context.Context, zoneID, id string) (Hostname, error) {
	var w wire
	err := c.session.JSON(ctx, http.MethodGet, path(zoneID, id), nil, nil, &w)
	return w.hostname(), err
}

// longestName is how long the common name of a certificate can be. One for a longer hostname gets a name of Cloudflare's in that place.
const longestName = 64

// Create adds a hostname, whose certificate Cloudflare then begins to validate.
func (c *Client) Create(ctx context.Context, zoneID string, a Add) (Hostname, error) {
	ssl := map[string]any{"method": a.Method, "type": "dv"}
	if a.MinTLS != "" {
		ssl["settings"] = map[string]any{"min_tls_version": a.MinTLS}
	}
	if len(a.Name) > longestName {
		ssl["cloudflare_branding"] = true
	}
	body := map[string]any{"hostname": a.Name, "ssl": ssl}
	if a.Origin != "" {
		body["custom_origin_server"] = a.Origin
	}
	var w wire
	err := c.session.JSON(ctx, http.MethodPost, path(zoneID), nil, body, &w)
	return w.hostname(), err
}

// errUploaded keeps an uploaded certificate from being replaced by a change of what does not hold for it.
var errUploaded = errors.New("the certificate of this hostname was uploaded, and cannot be changed here")

// Update reads the hostname id again, has change edit its Origin and its certificate's Method and MinTLS, and saves those of them that then differ. An error of change saves nothing.
func (c *Client) Update(ctx context.Context, zoneID, id string, change func(*Hostname) error) (Hostname, error) {
	raw, old, err := c.whole(ctx, zoneID, id)
	if err != nil {
		return Hostname{}, err
	}
	next := old
	if err := change(&next); err != nil {
		return Hostname{}, err
	}
	body := map[string]any{}
	if next.Origin != old.Origin {
		body["custom_origin_server"] = nil
		if next.Origin != "" {
			body["custom_origin_server"] = next.Origin
		}
	}
	if next.Certificate.Method != old.Certificate.Method || next.Certificate.MinTLS != old.Certificate.MinTLS {
		if old.Certificate.Uploaded {
			return Hostname{}, errUploaded
		}
		body["ssl"] = sslOf(raw, next.Certificate)
	}
	if len(body) == 0 {
		return old, nil
	}
	return c.patch(ctx, zoneID, id, body)
}

// whole is the hostname id with all that Cloudflare says of it.
func (c *Client) whole(ctx context.Context, zoneID, id string) (raw map[string]any, h Hostname, err error) {
	if err = c.session.JSON(ctx, http.MethodGet, path(zoneID, id), nil, nil, &raw); err != nil {
		return nil, Hostname{}, err
	}
	text, err := json.Marshal(raw)
	if err != nil {
		return nil, Hostname{}, err
	}
	var w wire
	err = json.Unmarshal(text, &w)
	return raw, w.hostname(), err
}

// sslOf is c as a change of the certificate that raw, a whole hostname, has. A change replaces the certificate's settings, so those that Certificate does not hold go with it.
func sslOf(raw map[string]any, c Certificate) map[string]any {
	now, _ := raw["ssl"].(map[string]any)
	ssl := map[string]any{"method": c.Method, "type": "dv"}
	for _, kept := range []string{"type", "wildcard", "bundle_method", "custom_csr_id"} {
		if v := now[kept]; v != nil && v != "" {
			ssl[kept] = v
		}
	}
	if name, _ := raw["hostname"].(string); len(name) > longestName {
		ssl["cloudflare_branding"] = true
	}
	settings := map[string]any{}
	if had, _ := now["settings"].(map[string]any); had != nil {
		for name, v := range had {
			settings[name] = v
		}
	}
	delete(settings, "min_tls_version")
	if c.MinTLS != "" {
		settings["min_tls_version"] = c.MinTLS
	}
	if len(settings) > 0 {
		ssl["settings"] = settings
	}
	return ssl
}

// Refresh has Cloudflare look at once for what the hostname id and its certificate wait for, in place of at the next of its own times. One that was given up starts over. An uploaded certificate stays: there is nothing to look for.
func (c *Client) Refresh(ctx context.Context, zoneID, id string) (Hostname, error) {
	raw, h, err := c.whole(ctx, zoneID, id)
	if err != nil {
		return Hostname{}, err
	}
	body := map[string]any{}
	if h.Certificate.Method != "" && !h.Certificate.Uploaded {
		body["ssl"] = sslOf(raw, h.Certificate)
	}
	return c.patch(ctx, zoneID, id, body)
}

func (c *Client) patch(ctx context.Context, zoneID, id string, body map[string]any) (Hostname, error) {
	var w wire
	err := c.session.JSON(ctx, http.MethodPatch, path(zoneID, id), nil, body, &w)
	return w.hostname(), err
}

// Delete removes the hostname id with its certificates: visitors no longer reach it here.
func (c *Client) Delete(ctx context.Context, zoneID, id string) error {
	_, err := c.hosts.Delete(ctx, id, custom_hostnames.CustomHostnameDeleteParams{ZoneID: sdk.String(zoneID)})
	return session.Gone(err)
}

type fallbackWire struct {
	Origin string   `json:"origin"`
	Status string   `json:"status"`
	Errors []string `json:"errors"`
}

func (w fallbackWire) fallback() Fallback { return Fallback{w.Origin, w.Status, w.Errors} }

// Fallback returns the zone's fallback origin, an empty one when it has none.
func (c *Client) Fallback(ctx context.Context, zoneID string) (Fallback, error) {
	var w *fallbackWire
	err := c.session.JSON(ctx, http.MethodGet, path(zoneID, "fallback_origin"), nil, nil, &w)
	if session.KindOf(err) == session.KindNotFound || err == nil && w == nil {
		return Fallback{}, nil
	}
	if err != nil {
		return Fallback{}, err
	}
	return w.fallback(), nil
}

// SetFallback makes origin, the name of a proxied record of the zone, its fallback origin.
func (c *Client) SetFallback(ctx context.Context, zoneID, origin string) (Fallback, error) {
	var w fallbackWire
	err := c.session.JSON(ctx, http.MethodPut, path(zoneID, "fallback_origin"), nil, map[string]any{"origin": origin}, &w)
	return w.fallback(), err
}

// DeleteFallback leaves the zone without a fallback origin.
func (c *Client) DeleteFallback(ctx context.Context, zoneID string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, path(zoneID, "fallback_origin"), nil, nil, nil))
}

// Quota returns how many hostnames the zone can have. One without Cloudflare for SaaS, which is turned on in the dashboard, can have none.
func (c *Client) Quota(ctx context.Context, zoneID string) (Quota, error) {
	var w struct {
		Allocated float64 `json:"allocated"`
		Used      float64 `json:"used"`
	}
	err := c.session.JSON(ctx, http.MethodGet, path(zoneID, "quota"), nil, nil, &w)
	return Quota{int(w.Allocated), int(w.Used)}, err
}

func path(zoneID string, rest ...string) string {
	p := "zones/" + url.PathEscape(zoneID) + "/custom_hostnames"
	for _, one := range rest {
		p += "/" + url.PathEscape(one)
	}
	return p
}
