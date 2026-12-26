// Package browser is Cloudflare Browser Run: screenshots, PDFs and texts of web pages made by a browser at Cloudflare, crawls of whole sites, and the browser sessions of an account.
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/browser_rendering"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Client has Cloudflare's browsers open pages. Cloudflare fetches the addresses; nothing here does.
type Client struct {
	session  *session.Session
	sessions *browser_rendering.DevtoolSessionService
	browsers *browser_rendering.DevtoolBrowserService
}

// NewClient returns a client on s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, sessions: browser_rendering.NewDevtoolSessionService(s.Options()...), browsers: browser_rendering.NewDevtoolBrowserService(s.Options()...)}
}

func root(accountID string) string {
	return "accounts/" + url.PathEscape(accountID) + "/browser-rendering/"
}

// Output is what is made of a page.
type Output string

const (
	Screenshot Output = "screenshot"
	PDF        Output = "pdf"
	Markdown   Output = "markdown"
	// HTML is the page once its scripts have run.
	HTML  Output = "content"
	Links Output = "links"
)

// Wait is what a page has to reach before something is made of it.
type Wait string

const (
	// Parsed is Cloudflare's own choice: the document is there, its images and what scripts fetch may not be.
	Parsed Wait = "domcontentloaded"
	Loaded Wait = "load"
	// Quiet is half a second without a connection, and AlmostQuiet one with two at most.
	Quiet       Wait = "networkidle0"
	AlmostQuiet Wait = "networkidle2"
)

// Request is a page to open.
type Request struct {
	// Address is a web address with its scheme.
	Address string
	// Width and Height are the window's, in points; 1920 × 1080 when 0.
	Width, Height int
	// Wait is Parsed when empty.
	Wait Wait
	// Selector is a CSS selector of something to wait for as well.
	Selector string
	// WholePage has a screenshot show all of the page rather than the window.
	WholePage bool
}

// Result is what was made of a page: Data for a screenshot or PDF, Text for HTML and Markdown, Links for links.
type Result struct {
	Data []byte
	Text string
	// Links are addresses without repetitions, in the page's order.
	Links []string
	// Used is how long the browser ran, which counts against the account's hours.
	Used time.Duration
}

// errOutput is an answer without what was asked for.
var errOutput = errors.New("Cloudflare's answer cannot be read: it leaves out what was asked for")

// Run opens a page and makes o of it, which may take a minute.
func (c *Client) Run(ctx context.Context, accountID string, o Output, r Request) (Result, error) {
	in := map[string]any{"url": r.Address}
	if r.Width > 0 && r.Height > 0 {
		in["viewport"] = map[string]int{"width": r.Width, "height": r.Height}
	}
	if r.Wait != "" {
		in["gotoOptions"] = map[string]any{"waitUntil": r.Wait}
	}
	if r.Selector != "" {
		in["waitForSelector"] = map[string]any{"selector": r.Selector}
	}
	if o == Screenshot && r.WholePage {
		in["screenshotOptions"] = map[string]any{"fullPage": true}
	}
	body, err := json.Marshal(in)
	if err != nil {
		return Result{}, err
	}
	resp, err := c.session.Do(ctx, http.MethodPost, root(accountID)+string(o), nil, "application/json", bytes.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	var out Result
	if ms, err := strconv.ParseFloat(resp.Header.Get("X-Browser-Ms-Used"), 64); err == nil {
		out.Used = time.Duration(ms * float64(time.Millisecond))
	}
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	// The API reference has these two answer JSON; they are the file itself.
	if (o == Screenshot || o == PDF) && kind != "application/json" {
		defer resp.Body.Close()
		if out.Data, err = io.ReadAll(resp.Body); err == nil && len(out.Data) == 0 {
			err = errOutput
		}
		return out, err
	}
	var answer struct {
		Result json.RawMessage `json:"result"`
	}
	if err := session.Read(resp, &answer); err != nil {
		return Result{}, err
	}
	switch o {
	case Markdown, HTML:
		err = json.Unmarshal(answer.Result, &out.Text)
	case Links:
		var links []string
		err = json.Unmarshal(answer.Result, &links)
		for _, l := range links {
			if l != "" && !slices.Contains(out.Links, l) {
				out.Links = append(out.Links, l)
			}
		}
	default:
		err = errOutput
	}
	if err != nil {
		return Result{}, errOutput
	}
	return out, nil
}

// Format is how a crawl keeps the pages it finds.
type Format string

const (
	AsMarkdown Format = "markdown"
	AsHTML     Format = "html"
)

// MaxPages is how many pages a crawl may take at most. The Workers Free plan has 100.
const MaxPages = 100_000

// CrawlRequest is a site to go through.
type CrawlRequest struct {
	// Address is where the crawl begins.
	Address string
	// Pages is how many it takes at most, 10 when 0.
	Pages  int
	Format Format
	// Static reads what the server sends without running a page's scripts, in no browser.
	Static bool
	// Subdomains has it follow links to those of the site.
	Subdomains bool
}

// CrawlState is how far a crawl is.
type CrawlState string

const (
	Running   CrawlState = "running"
	Completed CrawlState = "completed"
	Errored   CrawlState = "errored"
	Cancelled CrawlState = "cancelled_by_user"
	// TimedOut is one that took more than seven days, and OverLimit one that reached a limit of the account.
	TimedOut  CrawlState = "cancelled_due_to_timeout"
	OverLimit CrawlState = "cancelled_due_to_limits"
)

// Crawl is a job that goes through a site.
type Crawl struct {
	ID    string
	State CrawlState
	// Address is the first one it opened, "" while there is none.
	Address string
	// Finished of Total addresses found so far are done with.
	Total, Finished int
	// Used is how long browsers ran for it.
	Used time.Duration
}

// PageState is what became of an address a crawl found.
type PageState string

const (
	PageQueued     PageState = "queued"
	PageCompleted  PageState = "completed"
	PageErrored    PageState = "errored"
	PageDisallowed PageState = "disallowed"
	PageSkipped    PageState = "skipped"
	PageCancelled  PageState = "cancelled"
)

// CrawledPage is an address a crawl found.
type CrawledPage struct {
	Address string
	State   PageState
	Title   string
	// Status is the site's HTTP status, 0 when it was not asked.
	Status int
	// Outcome is Cloudflare's word for why, such as "robots_disallowed", or "".
	Outcome string
	// Text is the page in the crawl's Format.
	Text   string
	Format Format
}

// CrawlPages are pages of a crawl. Next continues them, "" at their end.
type CrawlPages struct {
	Pages []CrawledPage
	Next  string
}

// StartCrawl begins a crawl and returns its ID, the only way back to it: Cloudflare lists no crawls.
func (c *Client) StartCrawl(ctx context.Context, accountID string, r CrawlRequest) (string, error) {
	in := map[string]any{"url": r.Address, "formats": []Format{r.Format}}
	if r.Pages > 0 {
		in["limit"] = r.Pages
	}
	if r.Static {
		in["render"] = false
	}
	if r.Subdomains {
		in["options"] = map[string]any{"includeSubdomains": true}
	}
	var id string
	if err := c.session.JSON(ctx, http.MethodPost, root(accountID)+"crawl", nil, in, &id); err != nil {
		return "", err
	}
	if id == "" {
		return "", errOutput
	}
	return id, nil
}

type crawlAnswer struct {
	Status   CrawlState `json:"status"`
	Total    float64    `json:"total"`
	Finished float64    `json:"finished"`
	Seconds  float64    `json:"browserSecondsUsed"`
	Records  []struct {
		URL      string    `json:"url"`
		Status   PageState `json:"status"`
		Outcome  string    `json:"outcome"`
		HTML     string    `json:"html"`
		Markdown string    `json:"markdown"`
		Metadata struct {
			Status float64 `json:"status"`
			Title  string  `json:"title"`
		} `json:"metadata"`
	} `json:"records"`
	// Cursor is a number in the documentation's example and a string in the API reference.
	Cursor json.RawMessage `json:"cursor"`
}

func (c *Client) crawl(ctx context.Context, accountID, id string, query url.Values) (crawlAnswer, error) {
	var out crawlAnswer
	err := c.session.JSON(ctx, http.MethodGet, root(accountID)+"crawl/"+url.PathEscape(id), query, nil, &out)
	return out, err
}

// Crawl returns how far a crawl is. Cloudflare keeps it for 14 days after its end.
func (c *Client) Crawl(ctx context.Context, accountID, id string) (Crawl, error) {
	got, err := c.crawl(ctx, accountID, id, url.Values{"limit": {"1"}})
	if err != nil {
		return Crawl{}, err
	}
	out := Crawl{ID: id, State: got.Status, Total: int(got.Total), Finished: int(got.Finished), Used: time.Duration(got.Seconds * float64(time.Second))}
	if len(got.Records) > 0 {
		out.Address = got.Records[0].URL
	}
	return out, nil
}

// pagesAtOnce is how many pages of a crawl are asked for: each comes with all its text.
const pagesAtOnce = 50

// CrawlPages returns the pages of a crawl in a state, or in any when state is empty. after is the Next of the ones before, "" to begin.
func (c *Client) CrawlPages(ctx context.Context, accountID, id string, state PageState, after string) (CrawlPages, error) {
	query := url.Values{"limit": {strconv.Itoa(pagesAtOnce)}}
	if state != "" {
		query.Set("status", string(state))
	}
	if after != "" {
		query.Set("cursor", after)
	}
	got, err := c.crawl(ctx, accountID, id, query)
	if err != nil {
		return CrawlPages{}, err
	}
	var out CrawlPages
	for _, r := range got.Records {
		p := CrawledPage{Address: r.URL, State: r.Status, Title: r.Metadata.Title, Status: int(r.Metadata.Status), Outcome: r.Outcome, Text: r.Markdown, Format: AsMarkdown}
		if p.Text == "" && r.HTML != "" {
			p.Text, p.Format = r.HTML, AsHTML
		}
		out.Pages = append(out.Pages, p)
	}
	if next := strings.Trim(string(got.Cursor), `"`); next != "null" && next != after && len(got.Records) > 0 {
		out.Next = next
	}
	return out, nil
}

// CancelCrawl stops a crawl. What it has found stays.
func (c *Client) CancelCrawl(ctx context.Context, accountID, id string) error {
	return c.session.JSON(ctx, http.MethodDelete, root(accountID)+"crawl/"+url.PathEscape(id), nil, nil, nil)
}

// Session is a browser that something drives, such as a Worker, or drove a while ago.
type Session struct {
	ID string
	// Started and Ended are when; Ended is zero while it is open.
	Started, Ended time.Time
	// Reason is why it ended, in Cloudflare's words.
	Reason string
	// Connected says that something is connected to it now.
	Connected bool
}

// Open says that s takes up one of the account's browsers.
func (s Session) Open() bool { return s.Ended.IsZero() }

// SessionPage is a part of the sessions, and whether there may be more.
type SessionPage struct {
	Sessions []Session
	More     bool
}

// sessionsAtOnce is how many sessions are asked for at a time.
const sessionsAtOnce = 100

// Sessions returns the browser sessions after those in have.
func (c *Client) Sessions(ctx context.Context, accountID string, have []Session) (SessionPage, error) {
	got, err := c.sessions.List(ctx, browser_rendering.DevtoolSessionListParams{AccountID: cloudflare.F(accountID), Limit: cloudflare.F(float64(sessionsAtOnce)), Offset: cloudflare.F(float64(len(have)))})
	if err != nil || got == nil {
		return SessionPage{}, err
	}
	// They are milliseconds since 1970.
	at := func(ms float64) time.Time {
		if ms <= 0 {
			return time.Time{}
		}
		return time.UnixMilli(int64(ms))
	}
	var out SessionPage
	for _, s := range *got {
		// One that began meanwhile moves the others on.
		if known := func(o Session) bool { return o.ID == s.SessionID }; s.SessionID == "" || slices.ContainsFunc(have, known) || slices.ContainsFunc(out.Sessions, known) {
			continue
		}
		out.Sessions = append(out.Sessions, Session{ID: s.SessionID, Started: at(s.StartTime), Ended: at(s.EndTime), Reason: s.CloseReasonText, Connected: s.ConnectionID != "" && s.ConnectionEndTime == 0 && s.EndTime == 0})
	}
	// How many Cloudflare gives at once is not documented, so only an answer without a new one is the end.
	out.More = len(out.Sessions) > 0
	return out, nil
}

// CloseSession ends a browser session, whatever drives it.
func (c *Client) CloseSession(ctx context.Context, accountID, id string) error {
	_, err := c.browsers.Delete(ctx, id, browser_rendering.DevtoolBrowserDeleteParams{AccountID: cloudflare.F(accountID)})
	return session.Gone(err)
}
