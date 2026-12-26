package email_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/services/email"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestSendingDomains(t *testing.T) {
	s := cftest.Demo()
	c, ctx := email.NewClient(s.Session()), t.Context()
	list, err := c.SendingDomains(ctx, cftest.ZoneID)
	if err != nil || len(list) != 2 || list[0].Name != "example.com" || list[1].Name != "news.example.com" || !list[0].Enabled || list[0].Created.IsZero() {
		t.Fatalf("SendingDomains = %+v, %v", list, err)
	}
	states := func(id string) (all []email.State) {
		t.Helper()
		d, err := c.SendingRecords(ctx, cftest.ZoneID, "example.com", id)
		if err != nil || !d.Checked || len(d.Records) != 6 {
			t.Fatalf("SendingRecords = %+v, %v", d, err)
		}
		for _, r := range d.Records {
			all = append(all, r.State)
		}
		return all
	}
	const found, missing, differs = email.StateFound, email.StateMissing, email.StateDiffers
	if got := states(list[0].ID); !slices.Equal(got, []email.State{found, found, found, found, found, found}) {
		t.Fatalf("states %v", got)
	}
	if got := states(list[1].ID); !slices.Equal(got, []email.State{found, found, found, found, missing, found}) {
		t.Fatalf("states %v", got)
	}
	// A DMARC record of the zone's own is as good as Cloudflare's, and two are not.
	records := dns.NewClient(s.Session())
	if _, err := records.Create(ctx, cftest.ZoneID, dns.Record{Type: "TXT", Name: "_dmarc.shop.example.com", Content: "v=DMARC1; p=none; rua=mailto:dmarc@example.com"}); err != nil {
		t.Fatal(err)
	}
	made, err := c.AddSendingDomain(ctx, cftest.ZoneID, "shop.example.com")
	if err != nil || made.ID == "" || !made.Enabled {
		t.Fatalf("AddSendingDomain = %+v, %v", made, err)
	}
	d, err := c.SendingRecords(ctx, cftest.ZoneID, "example.com", made.ID)
	if err != nil || d.Missing() || d.Records[5].State != found || !strings.Contains(d.Records[5].Content, "p=none") {
		t.Fatalf("SendingRecords = %+v, %v", d, err)
	}
	if _, err := records.Create(ctx, cftest.ZoneID, dns.Record{Type: "TXT", Name: "_dmarc.shop.example.com", Content: "v=DMARC1; p=reject;"}); err != nil {
		t.Fatal(err)
	}
	if got := states(made.ID); got[5] != differs {
		t.Fatalf("two DMARC records are %v", got)
	}
	for range 2 {
		if err := c.DeleteSendingDomain(ctx, cftest.ZoneID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	all, err := records.List(ctx, cftest.ZoneID)
	if err != nil || slices.ContainsFunc(all, func(r dns.Record) bool { return strings.HasPrefix(r.Name, "cf-bounce.shop.") }) || !slices.ContainsFunc(all, func(r dns.Record) bool { return r.Name == "_dmarc.shop.example.com" }) {
		t.Fatalf("a removed domain leaves %+v, %v", all, err)
	}
	// Without the permission to read records, the needed ones are still listed.
	s.Handle("GET /zones/{zone}/dns_records", denied)
	if d, err := c.SendingRecords(ctx, cftest.ZoneID, "example.com", list[0].ID); err != nil || d.Checked || len(d.Records) != 6 {
		t.Fatalf("SendingRecords without the permission = %+v, %v", d, err)
	}
}

func TestSuppressions(t *testing.T) {
	c, ctx := email.NewClient(cftest.Demo().Session()), t.Context()
	page, err := c.Suppressions(ctx, cftest.AccountID, "", "")
	if err != nil || len(page.List) != 5 || page.Cursor != "" {
		t.Fatalf("Suppressions = %+v, %v", page, err)
	}
	if e := page.List[0]; e.Reason != email.SuppressedSoft || e.Domain != "news.example.com" || e.Expires.IsZero() || e.ReadOnly {
		t.Errorf("the first is %+v", e)
	}
	if e := page.List[3]; e.Domain != "" || !e.Expires.IsZero() || e.Note == "" {
		t.Errorf("the one made by hand is %+v", e)
	}
	for _, search := range []string{"jonas@", "jonas@example.net"} {
		if found, err := c.Suppressions(ctx, cftest.AccountID, search, ""); err != nil || len(found.List) != 1 || found.List[0].Email != "jonas@example.net" {
			t.Errorf("a search for %s finds %+v, %v", search, found, err)
		}
	}
	for range 2 {
		if err := c.DeleteSuppression(ctx, cftest.AccountID, page.List[0].ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.DeleteSuppression(ctx, cftest.AccountID, page.List[4].ID); session.KindOf(err) != session.KindForbidden || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("one of Cloudflare's own is deleted: %v", err)
	}
	if page, err = c.Suppressions(ctx, cftest.AccountID, "", ""); err != nil || len(page.List) != 4 {
		t.Errorf("Suppressions = %+v, %v", page, err)
	}
}

// pages answers the suppressions in pages by their cursor.
func pages(s *cftest.Server, all map[string][]string, next map[string]any) {
	s.Handle("GET /accounts/{account}/email/sending/suppressions", func(r *cftest.Request) cftest.Response {
		at := r.URL.Query().Get("cursor")
		list := []string{}
		for _, name := range all[at] {
			list = append(list, fmt.Sprintf(`{"id":%q,"email":%q,"reason":"manual","expires_at":null,"note":null,"scope":null}`, name, name+"@example.net"))
		}
		after := "null"
		if n := next[at]; n != nil {
			after = fmt.Sprintf("%q", n)
		}
		return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"messages":[],"result":[`+strings.Join(list, ",")+`],"result_info":{"count":1,"per_page":100,"next_cursor":`+after+`}}`))
	})
}

// TestEmptyPages goes past pages with nothing on them, which a search answers on its way.
func TestEmptyPages(t *testing.T) {
	s := cftest.Demo()
	pages(s, map[string][]string{"b": {"ann"}, "c": {"bob"}}, map[string]any{"": "a", "a": "b", "b": "c"})
	c := email.NewClient(s.Session())
	first, err := c.Suppressions(t.Context(), cftest.AccountID, "ann@", "")
	if err != nil || len(first.List) != 1 || first.List[0].Email != "ann@example.net" || first.Cursor != "c" {
		t.Fatalf("Suppressions = %+v, %v", first, err)
	}
	if last, err := c.Suppressions(t.Context(), cftest.AccountID, "ann@", first.Cursor); err != nil || len(last.List) != 1 || last.Cursor != "" {
		t.Fatalf("the last page is %+v, %v", last, err)
	}
}

func TestSend(t *testing.T) {
	s := cftest.Demo()
	c, ctx := email.NewClient(s.Session()), t.Context()
	m := email.Outgoing{From: "test@example.com", To: "maya@acme.example", Subject: "Hello", Text: "Hi"}
	r, err := c.Send(ctx, cftest.AccountID, m)
	if err != nil || r.ID == "" || !slices.Equal(r.Delivered, []string{m.To}) || len(r.Bounced)+len(r.Queued)+len(r.Suppressed) != 0 {
		t.Fatalf("Send = %+v, %v", r, err)
	}
	for to, code := range map[string]int64{"jonas@example.net": email.CodeSuppressed, "old-inbox@supplier.example": email.CodeSuppressed} {
		m.To = to
		_, err := c.Send(ctx, cftest.AccountID, m)
		if e, ok := session.AsAPIError(err); !ok || e.Problems[0].Code != code {
			t.Errorf("sending to %s answers %v", to, err)
		}
	}
	m.From, m.To = "test@docs.example.com", "maya@acme.example"
	if _, err := c.Send(ctx, cftest.AccountID, m); err == nil || !strings.Contains(err.Error(), "10204") {
		t.Errorf("sending from a domain not set up answers %v", err)
	}
	// A message whose answer was lost may have gone out, so it is not sent again.
	broken := faulty.New(cftest.Demo())
	lost := broken.Fail(faulty.Writes, faulty.Lost)
	m.From = "test@example.com"
	if _, err := email.NewClient(broken.Session()).Send(ctx, cftest.AccountID, m); err == nil || lost.Hits() != 1 {
		t.Errorf("a lost answer is %v after %d requests", err, lost.Hits())
	}
	if _, err := email.NewClient(broken.Session()).AddSendingDomain(ctx, cftest.ZoneID, "shop.example.com"); err == nil || lost.Hits() != 2 {
		t.Errorf("a lost answer is %v after %d requests", err, lost.Hits())
	}
}

// TestSendingNulls reads answers with null for what they need not hold.
func TestSendingNulls(t *testing.T) {
	s := faulty.New(cftest.Demo())
	c := email.NewClient(s.Session())
	s.Fail(faulty.Reads, faulty.NullFields)
	if _, err := c.SendingDomains(t.Context(), cftest.ZoneID); err != nil {
		t.Error(err)
	}
	if page, err := c.Suppressions(t.Context(), cftest.AccountID, "", ""); err != nil || len(page.List) != 5 {
		t.Errorf("Suppressions = %+v, %v", page, err)
	}
	s = faulty.New(cftest.Demo())
	c = email.NewClient(s.Session())
	s.Fail(faulty.Reads, faulty.NullResult)
	if list, err := c.SendingDomains(t.Context(), cftest.ZoneID); err != nil || len(list) != 0 {
		t.Errorf("SendingDomains = %+v, %v", list, err)
	}
	if page, err := c.Suppressions(t.Context(), cftest.AccountID, "", ""); err != nil || len(page.List) != 0 || page.List == nil {
		t.Errorf("Suppressions = %+v, %v", page, err)
	}
}

// sendingTab opens the tab of the demo's zone.
func sendingTab(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	app := start(t, s, width)
	app.WaitFor("text:hello@example.com", wait)
	app.ScrollIntoView("id:tab-sending")
	app.Press("id:tab-sending")
	return app
}

// posts are the requests that s got to send mail.
func posts(s *cftest.Server) (n int) {
	for _, r := range s.Requests() {
		if r == http.MethodPost+" /accounts/"+cftest.AccountID+"/email/sending/send" {
			n++
		}
	}
	return n
}

// TestTestMessage writes, asks with both addresses, and only then sends.
func TestTestMessage(t *testing.T) {
	s := cftest.Demo()
	app := sendingTab(t, s, 900)
	app.WaitFor("id:sending-domains >> text:news.example.com", wait)
	app.Press("id:sending-domains >> text:/^example.com$/")
	app.WaitFor("id:sending-info >> id:records", wait)
	app.Press("id:write-test")
	app.WaitFor("id:test-form", wait)
	if from, to := app.Find("id:test-from").Text, app.Find("id:test-to").Text; from != "test@example.com" || to != "maya@acme.example" {
		t.Fatalf("the message goes from %q to %q", from, to)
	}
	app.Clear("id:test-from")
	app.Type("id:test-from", "shop@news.example.com")
	if app.Enabled("id:test-form-submit") || !app.Exists("text:/end in @example.com/") {
		t.Fatal("an address of another domain can be sent from")
	}
	app.Clear("id:test-from")
	app.Type("id:test-from", "shop@example.com")
	app.Press("id:test-form-submit")
	app.WaitFor("text:It is a real message, from shop@example.com to maya@acme.example.", wait)
	if posts(s) != 0 {
		t.Fatal("it is sent before the question is answered")
	}
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", wait)
	// What was written is still there.
	app.Press("id:sending-domains >> text:/^example.com$/")
	app.WaitFor("id:write-test", wait)
	app.Press("id:write-test")
	app.WaitFor("id:test-form", wait)
	if from := app.Find("id:test-from").Text; from != "shop@example.com" {
		t.Fatalf("the draft is from %q", from)
	}
	app.Press("id:test-form-submit")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:test-info", wait)
	if !app.Exists("id:test-info >> text:Delivered") || posts(s) != 1 {
		t.Fatalf("%d messages were sent", posts(s))
	}
}

// TestTestRefused explains Cloudflare's refusals, whose own texts are keys.
func TestTestRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/email/sending/send", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10208, "email.sending.error.email.recipient_plan_restricted")
	})
	app := sendingTab(t, s, 900)
	app.WaitFor("id:sending-domains >> text:news.example.com", wait)
	app.Press("id:sending-domains >> text:news.example.com")
	app.WaitFor("id:write-test", wait)
	app.Press("id:write-test")
	app.WaitFor("id:test-form", wait)
	app.Clear("id:test-to")
	app.Type("id:test-to", "someone@example.net")
	app.Press("id:test-form-submit")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("text:/sends only to its verified destination addresses/", wait)
	if app.Exists("id:test-info") {
		t.Fatal("a refused message is shown as sent")
	}
}

// TestSendingDomainFlow adds a domain, says what that does, and removes it.
func TestSendingDomainFlow(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	app := sendingTab(t, s, 900)
	app.WaitFor("id:sending-domains >> text:news.example.com", wait)
	app.Press("id:add")
	app.WaitFor("id:sending-form", wait)
	if app.Find("id:sending-name").Text != "" || app.Enabled("id:sending-form-submit") {
		t.Fatal("a domain that sends already is proposed")
	}
	app.WaitFor("text:/the policy to reject/", wait)
	app.Type("id:sending-name", "shop.example.org")
	if app.Enabled("id:sending-form-submit") || !app.Exists("text:/end in .example.com/") {
		t.Fatal("another website's domain can be added")
	}
	app.Clear("id:sending-name")
	app.Type("id:sending-name", "Shop.example.com.")
	app.Press("id:sending-form-submit")
	app.WaitFor("id:sending-domains >> text:shop.example.com", wait)
	app.WaitForGone("id:sending-form", wait)
	app.Press("id:sending-domains >> text:news.example.com")
	app.WaitFor("id:sending-info >> text:Missing", wait)
	app.Press("id:sending-info-close")
	app.WaitForGone("id:sending-info", wait)
	app.Press("id:sending-domains >> text:shop.example.com")
	app.WaitFor("id:sending-remove", wait)
	app.Press("id:sending-remove")
	app.WaitFor("text:/can no longer send mail as shop.example.com/", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:sending-domains >> text:shop.example.com", wait)
	if list, err := c.SendingDomains(t.Context(), cftest.ZoneID); err != nil || len(list) != 2 {
		t.Fatalf("SendingDomains = %+v, %v", list, err)
	}
}

// TestSuppressedAddresses finds an address, and removes one with a warning that fits its reason.
func TestSuppressedAddresses(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	app := sendingTab(t, s, 900)
	app.WaitFor("text:amira@studio-north.example", wait)
	if got := app.Find("id:suppression >> nth=0").Props.Label; !strings.HasPrefix(got, "k.brandt@example.org, Soft bounce · news.example.com · expires in ") {
		t.Errorf("a screen reader reads %q", got)
	}
	app.Type("id:search", "amira")
	app.WaitForGone("text:jonas@example.net", wait)
	app.Press("text:amira@studio-north.example")
	app.WaitFor("id:suppression-info >> text:Never", wait)
	app.Press("id:suppression-remove")
	app.WaitFor("text:/reported your mail as spam/", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:no-suppression-match", wait)
	app.Clear("id:search")
	app.WaitFor("text:trap@lists.example", wait)
	if app.Exists("text:amira@studio-north.example") {
		t.Fatal("the address is still listed")
	}
	if page, err := c.Suppressions(t.Context(), cftest.AccountID, "", ""); err != nil || len(page.List) != 4 {
		t.Fatalf("Suppressions = %+v, %v", page, err)
	}
	app.Press("text:trap@lists.example")
	app.WaitFor("text:Only Cloudflare Support can remove this entry.", wait)
	if app.Exists("id:suppression-remove") {
		t.Fatal("one of Cloudflare's own can be removed")
	}
}

// TestMoreSuppressions loads the next page on request.
func TestMoreSuppressions(t *testing.T) {
	s := cftest.Demo()
	pages(s, map[string][]string{"": {"ann", "bob"}, "b": {"bob", "cleo"}}, map[string]any{"": "b"})
	app := sendingTab(t, s, 900)
	app.WaitFor("id:load-more", wait)
	app.Press("id:load-more")
	app.WaitFor("text:cleo@example.net", wait)
	app.WaitForGone("id:load-more", wait)
	if n := len(app.Query("id:suppression")); n != 3 {
		t.Fatalf("%d addresses of 3", n)
	}
}

// TestLastSuppression removes the only address of a list, which Cloudflare goes on answering for some moments.
func TestLastSuppression(t *testing.T) {
	s := cftest.Demo()
	pages(s, map[string][]string{"": {"ann"}}, nil)
	app := sendingTab(t, s, 900)
	app.WaitFor("text:ann@example.net", wait)
	app.Press("text:ann@example.net")
	app.WaitFor("id:suppression-remove", wait)
	app.Press("id:suppression-remove")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("text:Address removed", wait)
	app.WaitFor("id:no-suppressions", wait)
	app.WaitForGone("id:confirm", wait)
	if app.Exists("text:ann@example.net") {
		t.Fatal("the removed address is listed again")
	}
}

// TestLongMessage keeps the buttons in the window under a long text.
func TestLongMessage(t *testing.T) {
	app := sendingTab(t, cftest.Demo(), 360)
	app.WaitFor("id:sending-domains", wait)
	app.Press("id:sending-domains >> text:news.example.com")
	app.WaitFor("id:write-test", wait)
	app.Press("id:write-test")
	app.WaitFor("id:test-form", wait)
	app.Type("id:test-text", strings.Repeat("\nOne more line", 60))
	app.Advance(time.Second)
	within(t, app, "id:test-form-submit", 700)
}

// within checks that a view is within a window's height.
func within(t *testing.T, app *nsgotest.App, selector string, height core.Points) {
	t.Helper()
	if b := app.Find(selector).Bounds(); b.Origin.Y < 0 || b.Origin.Y+b.Size.Height > height {
		t.Errorf("%s is at %v in a window %v high", selector, b, height)
	}
}

// TestSendingRefused says what is missing in the place of each list.
func TestSendingRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/email/sending/subdomains", denied)
	app := sendingTab(t, s, 900)
	app.WaitFor("text:amira@studio-north.example", wait)
	app.WaitFor("id:failure", wait)

	s = cftest.Demo()
	s.Handle("GET /zones/{zone}/email/sending/subdomains", func(*cftest.Request) cftest.Response { return cftest.Result([]any{}) })
	s.Handle("GET /accounts/{account}/email/sending/suppressions", denied)
	app = sendingTab(t, s, 900)
	app.WaitFor("id:no-sending-domains", wait)
	app.WaitFor("id:failure", wait)
	app.Press("id:add")
	app.WaitFor("id:sending-form", wait)
	if got := app.Find("id:sending-name").Text; got != "example.com" {
		t.Fatalf("the first domain proposed is %q", got)
	}
}

func TestSendingPhone(t *testing.T) {
	app := sendingTab(t, cftest.Demo(), 360)
	app.WaitFor("id:suppressions", wait)
	app.WaitFor("id:sending-domains", wait)
	app.Advance(time.Second)
	for _, id := range []string{"tab-sending", "search", "add", "suppressions", "sending-domains"} {
		fits(t, app, "id:"+id, 360)
	}
	app.Press("id:sending-domains >> text:news.example.com")
	app.WaitFor("id:sending-info >> id:records", wait)
	fits(t, app, "id:write-test", 360)
	fits(t, app, "id:sending-remove", 360)
}

// TestSendingUnicode knows a website whose name is not ASCII by the Punycode that DNS has.
func TestSendingUnicode(t *testing.T) {
	s := cftest.Demo()
	record := map[string]any{"id": "r1", "type": "TXT", "name": "cf-bounce.xn--bcher-kva.example", "content": "v=spf1 include:_spf.mx.cloudflare.net ~all"}
	s.Handle("GET /zones/{zone}/email/sending/subdomains/{domain}/dns", func(*cftest.Request) cftest.Response { return cftest.Result([]any{record}) })
	s.Handle("GET /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []map[string]any{record}) })
	d, err := email.NewClient(s.Session()).SendingRecords(t.Context(), cftest.ZoneID, "b\u00fccher.example", "d1")
	if err != nil || len(d.Records) != 1 || d.Records[0].State != email.StateFound || d.Records[0].Name != record["name"] {
		t.Fatalf("SendingRecords = %+v, %v", d, err)
	}
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return email.View{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "b\u00fccher.example", AccountID: cftest.AccountID}
	}, nsgotest.Size(900, 700), env("en-US", false))
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:tab-sending")
	app.WaitFor("id:sending-domains", wait)
	app.Press("id:add")
	app.WaitFor("id:sending-form", wait)
	app.Clear("id:sending-name")
	app.Type("id:sending-name", "news.b\u00fccher.example")
	if !app.Enabled("id:sending-form-submit") {
		t.Fatal("a domain under the website's cannot be added")
	}
}
