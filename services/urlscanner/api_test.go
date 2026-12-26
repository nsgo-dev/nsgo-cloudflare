package urlscanner_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/urlscanner"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestScans(t *testing.T) {
	s := cftest.Demo()
	c, ctx := urlscanner.NewClient(s.Session()), t.Context()
	all, err := c.Scans(ctx, cftest.AccountID)
	if err != nil || len(all) != 4 || !all[0].Malicious || all[0].Public || !all[1].Public || all[1].Requests != 7 || all[1].Started.IsZero() {
		t.Fatalf("Scans = %+v, %v", all, err)
	}
	r, err := c.Report(ctx, cftest.AccountID, all[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Judged || !r.Malicious || !slices.Equal(r.Threats, []string{"Phishing", "Credential Harvester"}) || r.Address == r.Final || r.Title != "Confirm your delivery" || !slices.Equal(r.Screens, []urlscanner.Screen{urlscanner.Phone}) {
		t.Errorf("the report is %+v", r)
	}
	if len(r.Certificates) != 1 || r.Certificates[0].Until.Before(r.Certificates[0].From) || r.Certificates[0].From.IsZero() {
		t.Errorf("the certificates are %+v", r.Certificates)
	}
	if last := r.Fetched[5]; len(r.Fetched) != 7 || last.Method != http.MethodPost || last.Status != 401 || last.Size != 64 || last.Type != "application/json" {
		t.Errorf("it asked for %+v", r.Fetched)
	}
	if data, err := c.Screenshot(ctx, cftest.AccountID, r.ID, r.Screens[0]); err != nil || !strings.HasPrefix(string(data), "\x89PNG") {
		t.Errorf("Screenshot = %.10q, %v", data, err)
	}
	if r, err := c.Report(ctx, cftest.AccountID, all[3].ID); err != nil || !r.Failed || r.Judged || len(r.Fetched) != 0 {
		t.Errorf("the report of a page that did not open is %+v, %v", r, err)
	}
}

func TestScan(t *testing.T) {
	s := cftest.Demo()
	c, ctx := urlscanner.NewClient(s.Session()), t.Context()
	id, err := c.Scan(ctx, cftest.AccountID, urlscanner.Request{Address: "https://example.org/", Screen: urlscanner.Tablet})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Report(ctx, cftest.AccountID, id); err != urlscanner.ErrUnfinished {
		t.Errorf("a scan that goes on gives %v", err)
	}
	if all, err := c.Scans(ctx, cftest.AccountID); err != nil || len(all) != 4 {
		t.Errorf("the list has %d scans, %v", len(all), err)
	}
	_, _ = c.Report(ctx, cftest.AccountID, id)
	if r, err := c.Report(ctx, cftest.AccountID, id); err != nil || r.Address != "https://example.org/" || r.Public || r.Screens[0] != urlscanner.Tablet {
		t.Errorf("the report is %+v, %v", r, err)
	}
	if _, err := c.Scan(ctx, cftest.AccountID, urlscanner.Request{Address: "nothing"}); err == nil {
		t.Error("what is no address is scanned")
	} else if e, ok := session.AsAPIError(err); !ok || e.Status != http.StatusBadRequest {
		t.Errorf("a refusal reads %v", err)
	}
}

// TestUnlisted asks for no public scan unless told to: Cloudflare makes one of a request that says nothing.
func TestUnlisted(t *testing.T) {
	s := cftest.Demo()
	var body string
	s.Handle("POST /accounts/{account}/urlscanner/v2/scan", func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Raw("application/json", []byte(`{"uuid":"1"}`))
	})
	c := urlscanner.NewClient(s.Session())
	for public, want := range map[bool]string{false: `"visibility":"Unlisted"`, true: `"visibility":"Public"`} {
		if _, err := c.Scan(t.Context(), cftest.AccountID, urlscanner.Request{Address: "https://example.com", Public: public}); err != nil || !strings.Contains(body, want) {
			t.Errorf("sent %s, %v", body, err)
		}
	}
}

// TestHoles reads answers that leave out most, or have null in its place.
func TestHoles(t *testing.T) {
	s := cftest.Demo()
	answer := ""
	s.Handle("GET /accounts/{account}/urlscanner/v2/search", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(answer))
	})
	s.Handle("GET /accounts/{account}/urlscanner/v2/result/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"task":{"uuid":"1","url":"https://example.com/","success":true,"options":null},"page":null,"data":{"requests":[{"request":null,"response":null}]},"lists":null,"meta":null,"verdicts":null}`))
	})
	c := urlscanner.NewClient(s.Session())
	for text, n := range map[string]int{`{"results":null}`: 0, `{}`: 0, `{"results":[{"_id":"1","task":null,"page":null},{"task":{}}]}`: 1} {
		answer = text
		if got, err := c.Scans(t.Context(), cftest.AccountID); err != nil || len(got) != n {
			t.Errorf("%s reads as %+v, %v", text, got, err)
		}
	}
	if r, err := c.Report(t.Context(), cftest.AccountID, "1"); err != nil || r.Address != "https://example.com/" || len(r.Fetched) != 1 || r.Judged || len(r.Screens) != 1 {
		t.Errorf("Report = %+v, %v", r, err)
	}
}
