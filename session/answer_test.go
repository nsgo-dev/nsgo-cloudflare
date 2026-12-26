package session_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/r2"
	"github.com/cloudflare/cloudflare-go/v7/zones"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type reply struct {
	status      int
	contentType string
	body        io.Reader
	retryAfter  string
}

// in returns the SDK's zones, each of whose requests gets the next of answers, and how many were sent.
func in(answers ...reply) (*zones.ZoneService, *int) {
	sent := new(int)
	s := session.New(session.Credentials{Token: "t"}, session.Config{HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		a := answers[min(*sent, len(answers)-1)]
		*sent++
		h := http.Header{"Content-Type": {a.contentType}}
		if a.retryAfter != "" {
			h.Set("Retry-After", a.retryAfter)
		}
		return &http.Response{StatusCode: a.status, Header: h, Body: io.NopCloser(a.body), Request: r}, nil
	})}})
	return zones.NewZoneService(s.Options()...), sent
}

// breaking gives its text and then loses the connection.
type breaking struct{ text io.Reader }

func (b breaking) Read(p []byte) (int, error) {
	n, err := b.text.Read(p)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

const zone = `{"success":true,"result":{"id":"z","name":"example.com"}}`

func get(t *testing.T, z *zones.ZoneService) (*zones.Zone, error) {
	return z.Get(t.Context(), zones.ZoneGetParams{ZoneID: cloudflare.F("z")})
}

func pause(t *testing.T, z *zones.ZoneService) error {
	_, err := z.Edit(t.Context(), zones.ZoneEditParams{ZoneID: cloudflare.F("z"), Paused: cloudflare.F(true)})
	return err
}

// TestRefusedWithOK takes an answer for the refusal it says it is, whatever its status.
func TestRefusedWithOK(t *testing.T) {
	for name, body := range map[string]string{
		"plain":         `{"success":false,"errors":[{"code":4711,"message":"Not today"}],"messages":[],"result":null}`,
		"result first":  `{"result":{"note":"\"success\":true\\\\"},"errors":[{"code":4711,"message":"Not today"}],"success":false}`,
		"escaped key":   `{"\u0073uccess":false,"errors":[{"code":4711,"message":"Not today"}]}`,
		"duplicate key": `{"success":true,"success":false,"errors":[{"code":4711,"message":"Not today"}]}`,
		"case fold key": `{"Success":false,"errors":[{"code":4711,"message":"Not today"}]}`,
	} {
		z, _ := in(reply{status: 200, contentType: "application/json", body: strings.NewReader(body)})
		if err := pause(t, z); session.Message(err) != "Not today (4711)" {
			t.Fatalf("%s: a refusal reads as %v", name, err)
		}
	}
	// Nested "success":false inside result must not trigger a refusal when top-level success is true.
	nested := `{"result":{"id":"z","name":"example.com","meta":{"text":"{\"success\":false}","inner":{"success":false}}},"success":true,"errors":[]}`
	z, _ := in(reply{status: 200, contentType: "application/json", body: strings.NewReader(nested)})
	if got, err := get(t, z); err != nil || got.Name != "example.com" {
		t.Fatalf("nested false read as %v, %v", got, err)
	}
}

// TestNullAnswer reads an answer that is nothing but null, of which the SDK makes no page.
func TestNullAnswer(t *testing.T) {
	z, _ := in(reply{status: 200, contentType: "application/json", body: strings.NewReader("null\n")})
	if page, err := z.List(t.Context(), zones.ZoneListParams{}); page != nil || err == nil || !strings.Contains(session.Message(err), "nothing in it") {
		t.Fatalf("null reads as %v, %v", page, err)
	}
	if err := pause(t, z); err == nil {
		t.Fatal("a change answered with null passes for done")
	}
}

func TestWebPage(t *testing.T) {
	const page = "<html><body>Sign in to the hotel's network</body></html>"
	z, _ := in(reply{status: 200, contentType: "text/html; charset=utf-8", body: strings.NewReader(page)})
	if _, err := get(t, z); err == nil || !strings.Contains(session.Message(err), "web page") {
		t.Fatalf("a web page reads as %v", err)
	}
	s := session.New(session.Credentials{Token: "t"}, session.Config{HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader(page)), Request: r}, nil
	})}})
	if err := s.JSON(t.Context(), http.MethodPut, "zones/z", nil, struct{}{}, nil); err == nil || !strings.Contains(session.Message(err), "web page") {
		t.Fatalf("JSON reads a web page as %v", err)
	}
}

// TestEmptyDeletion has a deletion that answers with nothing succeed, and nothing else.
func TestEmptyDeletion(t *testing.T) {
	for _, a := range []reply{{status: 200, contentType: "application/json"}, {status: 204}} {
		a.body = strings.NewReader("")
		z, _ := in(a)
		if _, err := z.Delete(t.Context(), zones.ZoneDeleteParams{ZoneID: cloudflare.F("z")}); err != nil {
			t.Errorf("status %d: %v", a.status, err)
		}
		if err := pause(t, z); err == nil {
			t.Errorf("status %d: a change without an answer is taken for done", a.status)
		}
	}
}

// TestBrokenAnswer reads again what broke off, and does not change again what may have been changed.
func TestBrokenAnswer(t *testing.T) {
	half := func() reply {
		return reply{status: 200, contentType: "application/json", body: breaking{strings.NewReader(zone[:20])}}
	}
	z, sent := in(half(), reply{status: 200, contentType: "application/json", body: strings.NewReader(zone)})
	if got, err := get(t, z); err != nil || got.Name != "example.com" || *sent != 2 {
		t.Errorf("read %v and %v in %d requests", got, err, *sent)
	}
	z, sent = in(half())
	if err := pause(t, z); session.KindOf(err) != session.KindOffline || *sent != 1 {
		t.Errorf("a change ended with %v after %d requests", err, *sent)
	}
}

// TestFile hands a file over as it is, whatever it looks like.
func TestFile(t *testing.T) {
	for kind, want := range map[string]string{"text/html": "<html></html>", "application/json": `{"success":false}`} {
		s := session.New(session.Credentials{Token: "t"}, session.Config{HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {kind}}, Body: io.NopCloser(strings.NewReader(want)), Request: r}, nil
		})}})
		resp, err := r2.NewBucketObjectService(s.Options()...).Get(t.Context(), "b", "k", r2.BucketObjectGetParams{AccountID: cloudflare.F("a")})
		if err != nil {
			t.Errorf("%s: %v", kind, err)
			continue
		}
		if got, err := io.ReadAll(resp.Body); err != nil || string(got) != want {
			t.Errorf("%s: read %q, %v", kind, got, err)
		}
	}
}

// TestNoResult tells one thing that is missing from an answer from one without settings.
func TestNoResult(t *testing.T) {
	for _, body := range []string{`{"success":true}`, `{"success":true,"result":null}`} {
		s := session.New(session.Credentials{Token: "t"}, session.Config{HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		})}})
		var one struct{ Name string }
		var many []string
		if err := s.JSON(t.Context(), http.MethodGet, "x", nil, nil, &one); err == nil {
			t.Errorf("%s: read as %+v", body, one)
		}
		if err := s.JSON(t.Context(), http.MethodGet, "x", nil, nil, &many); err != nil {
			t.Errorf("%s: an empty list reads as %v", body, err)
		}
		if err := s.JSON(t.Context(), http.MethodPut, "x", nil, one, &one); err != nil {
			t.Errorf("%s: a change that was made reads as %v", body, err)
		}
	}
}

// TestRetryAfter waits a few seconds when asked to and says so when it would be minutes, rather than show a spinner for them.
func TestRetryAfter(t *testing.T) {
	limited := func(after string) reply {
		return reply{status: 429, contentType: "application/json", retryAfter: after, body: strings.NewReader(`{"success":false,"errors":[{"code":971,"message":"Please wait"}],"result":null}`)}
	}
	z, sent := in(limited("0"), reply{status: 200, contentType: "application/json", body: strings.NewReader(zone)})
	if _, err := get(t, z); err != nil || *sent != 2 {
		t.Errorf("a short wait ended with %v after %d requests", err, *sent)
	}
	for _, after := range []string{"20", time.Now().Add(20 * time.Second).UTC().Format(http.TimeFormat)} {
		z, sent = in(limited(after))
		start := time.Now()
		if _, err := get(t, z); session.KindOf(err) != session.KindRateLimited || *sent != 1 || time.Since(start) > 5*time.Second {
			t.Errorf("Retry-After %s: %v after %d requests and %v", after, err, *sent, time.Since(start))
		}
	}
}
