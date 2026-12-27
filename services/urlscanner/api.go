// Package urlscanner is Cloudflare's URL Scanner: what a web address leads to, opened by Cloudflare, with a verdict, a screenshot, certificates and requests.
package urlscanner

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/url_scanner"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Client scans addresses. Cloudflare opens them; nothing here does.
type Client struct {
	scans *url_scanner.ScanService
}

// NewClient returns a client on s.
func NewClient(s *session.Session) *Client {
	return &Client{scans: url_scanner.NewScanService(s.Options()...)}
}

// ErrUnfinished is the error of Report while a scan goes on, which Cloudflare does not tell from one that is not there.
var ErrUnfinished = errors.New("the scan is not finished, or not there")

// Screen is what a scan opens the page on.
type Screen string

const (
	Desktop Screen = "desktop"
	Tablet  Screen = "tablet"
	Phone   Screen = "mobile"
)

// Request is an address to scan.
type Request struct {
	Address string
	// Public puts the scan among those that everyone can find, with its screenshot and all the page asked for. Otherwise only who knows its ID sees it, which not every plan allows.
	Public bool
	// Screen is Desktop when empty.
	Screen Screen
}

// Scan is a scan as a list has it.
type Scan struct {
	ID string
	// Address is the one that was scanned, and Final where it led, "" while that is not known.
	Address, Final string
	Started        time.Time
	Public         bool
	// Malicious is what Cloudflare thought of it at that time.
	Malicious bool
	// Country is where the site answered from, as two letters, and Requests how many the page made.
	Country  string
	Requests int
}

// Certificate is one that a site showed.
type Certificate struct {
	Subject, Issuer string
	From, Until     time.Time
}

// Fetched is something that the page asked for.
type Fetched struct {
	Method, Address string
	// Status is 0 when there was no answer.
	Status int
	// Type is a MIME type, and Size in bytes.
	Type string
	Size int64
}

// Report is what a scan found.
type Report struct {
	Scan
	// Failed says that the page did not open.
	Failed bool
	// Judged says that something gave a verdict at all.
	Judged bool
	// Threats are what is wrong with the site and Categories what it is about, in Cloudflare's words.
	Threats, Categories []string
	Title, Status       string
	Host, IP, Server    string
	// Network is the name of the one that IP belongs to, and ASN its number, such as "AS13335".
	Network, ASN string
	Screens      []Screen
	Certificates []Certificate
	Fetched      []Fetched
	// Page is the report on Cloudflare's own site.
	Page string
}

// Scan begins a scan and returns its ID.
func (c *Client) Scan(ctx context.Context, accountID string, r Request) (string, error) {
	in := url_scanner.ScanNewParams{AccountID: sdk.String(accountID), URL: sdk.String(r.Address)}
	in.Visibility.Value, in.Visibility.Present = url_scanner.ScanNewParamsVisibilityUnlisted, true
	if r.Public {
		in.Visibility.Value, in.Visibility.Present = url_scanner.ScanNewParamsVisibilityPublic, true
	}
	if r.Screen != "" {
		in.ScreenshotsResolutions.Value, in.ScreenshotsResolutions.Present = []url_scanner.ScanNewParamsScreenshotsResolution{url_scanner.ScanNewParamsScreenshotsResolution(r.Screen)}, true
	}
	got, err := c.scans.New(ctx, in, session.Once())
	if err != nil {
		return "", err
	}
	if got == nil || got.UUID == "" {
		return "", errors.New("Cloudflare's answer cannot be read: it leaves out the scan's ID")
	}
	return got.UUID, nil
}

// Most is how many scans Scans returns at most. The API has no pages.
const Most = 100

// Scans returns the latest scans made with the session's credentials, public and not. How far back they go depends on the account's plan.
func (c *Client) Scans(ctx context.Context, accountID string) ([]Scan, error) {
	got, err := c.scans.List(ctx, url_scanner.ScanListParams{AccountID: sdk.String(accountID), Q: sdk.String("apikey:me"), Size: sdk.Int(int64(Most))})
	if err != nil || got == nil {
		return nil, err
	}
	var out []Scan
	for _, r := range got.Results {
		id := r.Task.UUID
		if id == "" {
			id = r.ID
		}
		if id == "" {
			continue
		}
		out = append(out, Scan{ID: id, Address: r.Task.URL, Final: r.Page.URL, Started: when(r.Task.Time), Public: public(r.Task.Visibility), Malicious: r.Verdicts.Malicious, Country: r.Page.Country, Requests: int(r.Stats.Requests)})
	}
	slices.SortStableFunc(out, func(a, b Scan) int { return b.Started.Compare(a.Started) })
	return out, nil
}

// public reads a visibility, which is asked for with a capital and answered without.
func public(visibility string) bool { return visibility == "public" || visibility == "Public" }

func when(text string) time.Time {
	t, _ := time.Parse(time.RFC3339, text)
	return t
}

// Report returns what a scan found, or ErrUnfinished while it goes on, which takes some ten seconds and more.
func (c *Client) Report(ctx context.Context, accountID, id string) (Report, error) {
	got, err := c.scans.Get(ctx, id, url_scanner.ScanGetParams{AccountID: sdk.String(accountID)})
	if session.KindOf(err) == session.KindNotFound {
		return Report{}, ErrUnfinished
	} else if err != nil {
		return Report{}, err
	}
	task, page := got.Task, got.Page
	if task.UUID == "" {
		return Report{}, ErrUnfinished
	}
	out := Report{
		Scan:   Scan{ID: id, Address: task.URL, Final: page.URL, Started: when(task.Time), Public: public(task.Visibility), Malicious: got.Verdicts.Overall.Malicious, Country: page.Country, Requests: len(got.Data.Requests)},
		Failed: !task.Success, Judged: got.Verdicts.Overall.HasVerdicts, Title: page.Title, Status: page.Status, Host: page.Domain, IP: page.IP, Server: page.Server, Network: page.Asnname, ASN: page.ASN, Page: task.ReportURL,
	}
	add := func(to *[]string, names ...string) {
		for _, n := range names {
			if n != "" && !slices.Contains(*to, n) {
				*to = append(*to, n)
			}
		}
	}
	add(&out.Threats, got.Verdicts.Overall.Categories...)
	add(&out.Threats, got.Verdicts.Overall.Tags...)
	add(&out.Threats, got.Meta.Processors.Phishing.Data...)
	for _, d := range got.Meta.Processors.DomainCategories.Data {
		add(&out.Categories, d.Name)
	}
	for _, s := range task.Options.ScreenshotsResolutions {
		out.Screens = append(out.Screens, Screen(s))
	}
	if len(out.Screens) == 0 {
		out.Screens = []Screen{Desktop}
	}
	// They are seconds since 1970.
	at := func(seconds float64) time.Time {
		if seconds <= 0 {
			return time.Time{}
		}
		return time.Unix(int64(seconds), 0)
	}
	for _, l := range got.Lists.Certificates {
		out.Certificates = append(out.Certificates, Certificate{Subject: l.SubjectName, Issuer: l.Issuer, From: at(l.ValidFrom), Until: at(l.ValidTo)})
	}
	for _, r := range got.Data.Requests {
		out.Fetched = append(out.Fetched, Fetched{Method: r.Request.Request.Method, Address: r.Request.Request.URL, Status: int(r.Response.Response.Status), Type: r.Response.Response.MimeType, Size: int64(r.Response.EncodedDataLength)})
	}
	return out, nil
}

// maxPicture bounds what is read of a screenshot.
const maxPicture = 20 << 20

// Screenshot returns the PNG that a scan took on screen, one of its report's.
func (c *Client) Screenshot(ctx context.Context, accountID, id string, screen Screen) ([]byte, error) {
	params := url_scanner.ScanScreenshotParams{AccountID: sdk.String(accountID)}
	params.Resolution.Value, params.Resolution.Present = url_scanner.ScanScreenshotParamsResolution(screen), true
	resp, err := c.scans.Screenshot(ctx, id, params)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("the screenshot's address answers " + resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxPicture))
}
