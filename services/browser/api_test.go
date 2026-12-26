package browser_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/browser"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestRun(t *testing.T) {
	s := cftest.Demo()
	c, ctx := browser.NewClient(s.Session()), t.Context()
	page := browser.Request{Address: "https://example.com/", Width: 390, Height: 844, Wait: browser.Quiet, Selector: "h1", WholePage: true}
	for o, starts := range map[browser.Output]string{browser.Screenshot: "\x89PNG", browser.PDF: "%PDF", browser.Markdown: "# Acme", browser.HTML: "<!doctype html>"} {
		got, err := c.Run(ctx, cftest.AccountID, o, page)
		if err != nil || !strings.HasPrefix(string(got.Data)+got.Text, starts) || got.Used != 1840*time.Millisecond {
			t.Errorf("%s made %.40q in %v, %v", o, string(got.Data)+got.Text, got.Used, err)
		}
	}
	if got, err := c.Run(ctx, cftest.AccountID, browser.Links, page); err != nil || len(got.Links) != 9 {
		t.Errorf("the links are %v, %v", got.Links, err)
	}
	_, err := c.Run(ctx, cftest.AccountID, browser.Screenshot, browser.Request{Address: "https://nowhere.invalid"})
	if e, ok := session.AsAPIError(err); !ok || e.Status != http.StatusUnprocessableEntity {
		t.Errorf("a site that is not there gives %v", err)
	}
}

// TestRunBody asks for no more than was chosen, and as Cloudflare names it.
func TestRunBody(t *testing.T) {
	s := cftest.Demo()
	var body string
	s.Handle("POST /accounts/{account}/browser-rendering/screenshot", func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Raw("image/png", []byte("x"))
	})
	c := browser.NewClient(s.Session())
	if _, err := c.Run(t.Context(), cftest.AccountID, browser.Screenshot, browser.Request{Address: "https://example.com"}); err != nil || body != `{"url":"https://example.com"}` {
		t.Errorf("sent %s, %v", body, err)
	}
	if _, err := c.Run(t.Context(), cftest.AccountID, browser.Screenshot, browser.Request{Address: "https://example.com", Width: 390, Height: 844, Wait: browser.Loaded, Selector: "h1", WholePage: true}); err != nil || body != `{"gotoOptions":{"waitUntil":"load"},"screenshotOptions":{"fullPage":true},"url":"https://example.com","viewport":{"height":844,"width":390},"waitForSelector":{"selector":"h1"}}` {
		t.Errorf("sent %s, %v", body, err)
	}
}

// TestRunRefused tells a refusal that comes with HTTP 200 from a picture.
func TestRunRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/browser-rendering/screenshot", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":false,"errors":[{"code":2001,"message":"Rate limit exceeded"}]}`))
	})
	s.Handle("POST /accounts/{account}/browser-rendering/markdown", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	c := browser.NewClient(s.Session())
	if _, err := c.Run(t.Context(), cftest.AccountID, browser.Screenshot, browser.Request{Address: "https://example.com"}); err == nil || !strings.Contains(err.Error(), "Rate limit exceeded") {
		t.Errorf("Run = %v", err)
	}
	if got, err := c.Run(t.Context(), cftest.AccountID, browser.Markdown, browser.Request{Address: "https://example.com"}); err != nil || got.Text != "" {
		t.Errorf("Run = %+v, %v", got, err)
	}
}

func TestCrawl(t *testing.T) {
	s := cftest.Demo()
	c, ctx := browser.NewClient(s.Session()), t.Context()
	id, err := c.StartCrawl(ctx, cftest.AccountID, browser.CrawlRequest{Address: "https://example.com/", Format: browser.AsMarkdown, Subdomains: true})
	if err != nil {
		t.Fatal(err)
	}
	now, err := c.Crawl(ctx, cftest.AccountID, id)
	if err != nil || now.State != browser.Running || now.Finished != 3 || now.Total != 8 || now.Address != "https://example.com/" {
		t.Fatalf("Crawl = %+v, %v", now, err)
	}
	for now.State == browser.Running {
		if now, err = c.Crawl(ctx, cftest.AccountID, id); err != nil {
			t.Fatal(err)
		}
	}
	all, err := c.CrawlPages(ctx, cftest.AccountID, id, "", "")
	if err != nil || len(all.Pages) != 8 || all.Next != "" || all.Pages[0].Status != 200 || !strings.HasPrefix(all.Pages[0].Text, "# Acme") {
		t.Fatalf("CrawlPages = %+v, %v", all, err)
	}
	failed, err := c.CrawlPages(ctx, cftest.AccountID, id, browser.PageErrored, "")
	if err != nil || len(failed.Pages) != 1 || failed.Pages[0].Status != 404 || failed.Pages[0].Outcome != "page_error" {
		t.Errorf("the pages that failed are %+v, %v", failed, err)
	}

	id, err = c.StartCrawl(ctx, cftest.AccountID, browser.CrawlRequest{Address: "https://example.com/", Pages: 7, Format: browser.AsHTML, Static: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CancelCrawl(ctx, cftest.AccountID, id); err != nil {
		t.Fatal(err)
	}
	if now, err := c.Crawl(ctx, cftest.AccountID, id); err != nil || now.State != browser.Cancelled || now.Total != 7 {
		t.Errorf("a crawl that was cancelled is %+v, %v", now, err)
	}
	if _, err := c.Crawl(ctx, cftest.AccountID, "gone"); session.KindOf(err) != session.KindNotFound {
		t.Errorf("a crawl that is not there gives %v", err)
	}
}

// TestCrawlCursor follows a cursor that is a number, as in the documentation, or a string, as in the reference, and ends where there is none.
func TestCrawlCursor(t *testing.T) {
	s := cftest.Demo()
	c := browser.NewClient(s.Session())
	for cursor, want := range map[string]string{"10": "10", `"abc"`: "abc", "null": "", `""`: ""} {
		s.Handle("GET /accounts/{account}/browser-rendering/crawl/{id}", func(*cftest.Request) cftest.Response {
			return cftest.Raw("application/json", []byte(`{"success":true,"result":{"status":"completed","records":[{"url":"https://example.com/","metadata":null}],"cursor":`+cursor+`}}`))
		})
		if got, err := c.CrawlPages(t.Context(), cftest.AccountID, "id", "", ""); err != nil || got.Next != want || len(got.Pages) != 1 {
			t.Errorf("after %s comes %q, %v", cursor, got.Next, err)
		}
	}
}

func TestSessions(t *testing.T) {
	s := cftest.Demo()
	c, ctx := browser.NewClient(s.Session()), t.Context()
	got, err := c.Sessions(ctx, cftest.AccountID, nil)
	if err != nil || len(got.Sessions) != 5 || !got.More || !got.Sessions[0].Connected || !got.Sessions[2].Open() || got.Sessions[2].Connected {
		t.Fatalf("Sessions = %+v, %v", got, err)
	}
	if ended := got.Sessions[1]; ended.Open() || ended.Reason != "NormalClosure" || ended.Ended.Sub(ended.Started) != 95*time.Second {
		t.Errorf("a session that ended is %+v", ended)
	}
	if rest, err := c.Sessions(ctx, cftest.AccountID, got.Sessions); err != nil || len(rest.Sessions) != 0 || rest.More {
		t.Errorf("after the last one come %+v, %v", rest, err)
	}
	if err := c.CloseSession(ctx, cftest.AccountID, got.Sessions[0].ID); err != nil {
		t.Fatal(err)
	}
	if now, err := c.Sessions(ctx, cftest.AccountID, nil); err != nil || now.Sessions[0].Open() {
		t.Errorf("the session is %+v, %v", now.Sessions[0], err)
	}
	if err := c.CloseSession(ctx, cftest.AccountID, "gone"); err != nil {
		t.Errorf("closing one that is gone: %v", err)
	}
}
