package r2_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// The app's catalog decides which languages show: this one is an app's in both.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const account = cftest.AccountID

var (
	assets  = r2.Ref{Name: "acme-assets"}
	records = r2.Ref{Name: "acme-customer-records", Jurisdiction: "eu"}
)

func start(t *testing.T, s *cftest.Server, width core.Points, env ...func(*core.Environment)) *nsgotest.App {
	t.Helper()
	e := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}
	for _, change := range env {
		change(&e)
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node { return r2.View{Session: s.Session(), AccountID: account} }, nsgotest.Size(width, 700), nsgotest.Environment(e))
}

// openAssets shows the top of acme-assets.
func openAssets(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	app := start(t, s, width)
	app.WaitFor("id:bucket-acme-assets", 5*time.Second)
	app.Press("id:bucket-acme-assets")
	app.WaitFor("id:object-index.html", 5*time.Second)
	return app
}

func sent(s *cftest.Server, prefix string) int {
	n := 0
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func object(t *testing.T, s *cftest.Server, bucket r2.Ref, key string) string {
	t.Helper()
	d, err := r2.NewClient(s.Session()).Download(t.Context(), account, bucket, key)
	if err != nil {
		t.Fatalf("Download(%q): %v", key, err)
	}
	defer d.Body.Close()
	b, err := io.ReadAll(d.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestBuckets(t *testing.T) {
	c := r2.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	list, err := c.Buckets(ctx, account)
	if err != nil || len(list) != 5 || list[0].Name != "acme-assets" || list[0].Jurisdiction != "" || list[2].Jurisdiction != "eu" {
		t.Fatalf("Buckets = %+v, %v", list, err)
	}
	if b, err := c.Bucket(ctx, account, list[0].Ref); err != nil || b.Ref != list[0].Ref || b.Location != "weur" || b.StorageClass != r2.Standard || !b.Created.Equal(list[0].Created) {
		t.Fatalf("Bucket = %+v, %v", b, err)
	}
	for _, name := range []string{"", "ab", "Upper", "under_score", "-start", "end-", strings.Repeat("a", 64), "dots.in.it"} {
		if _, err := c.CreateBucket(ctx, account, r2.NewBucket{Ref: r2.Ref{Name: name}}); !errors.Is(err, r2.ErrBucketName) {
			t.Errorf("CreateBucket(%q) = %v", name, err)
		}
	}
	made, err := c.CreateBucket(ctx, account, r2.NewBucket{Ref: r2.Ref{Name: "invoices", Jurisdiction: "eu"}, StorageClass: r2.InfrequentAccess})
	if err != nil || made.Jurisdiction != "eu" || made.StorageClass != r2.InfrequentAccess {
		t.Fatalf("CreateBucket = %+v, %v", made, err)
	}
	// Another jurisdiction has names of its own, so the bucket is there only with its jurisdiction.
	if err := c.DeleteBucket(ctx, account, r2.Ref{Name: "invoices"}); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("DeleteBucket without the jurisdiction = %v", err)
	}
	if err := c.DeleteBucket(ctx, account, made.Ref); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteBucket(ctx, account, assets); err == nil || !strings.Contains(session.Message(err), "not empty") {
		t.Fatalf("DeleteBucket of a full one = %v", err)
	}
	if u, err := c.Usage(ctx, account, records); err != nil || u.Objects != 1 {
		t.Fatalf("Usage = %+v, %v", u, err)
	}
	// Its objects are in two storage classes.
	if u, err := c.Usage(ctx, account, assets); err != nil || u.Objects != 48_213 || u.Size != 91_268_055_040+48_213*180 {
		t.Fatalf("Usage = %+v, %v", u, err)
	}
}

// TestUsageClasses adds up the newest measure of each storage class, without a class that is no longer measured.
func TestUsageClasses(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	s := cftest.New()
	group := func(class string, ago time.Duration, objects int) map[string]any {
		return map[string]any{"max": map[string]any{"objectCount": objects, "payloadSize": objects * 10, "metadataSize": objects}, "dimensions": map[string]any{"datetime": now.Add(-ago).Format(time.RFC3339), "storageClass": class}}
	}
	groups := []any{group("InfrequentAccess", 5*time.Minute, 3), group("Standard", 50*time.Minute, 20), group("InfrequentAccess", time.Hour, 100), group("Archive", 20*time.Hour, 1000)}
	s.HandleGraphQL("r2StorageAdaptiveGroups", func(*cftest.Request) cftest.Response {
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"r2StorageAdaptiveGroups": groups}}}}})
		return cftest.Raw("application/json", body)
	})
	c := r2.NewClient(s.Session())
	if u, err := c.Usage(t.Context(), account, assets); err != nil || u.Objects != 23 || u.Size != 253 || !u.Measured.Equal(now.Add(-5*time.Minute)) {
		t.Errorf("Usage = %+v, %v", u, err)
	}
	groups = nil
	if u, err := c.Usage(t.Context(), account, assets); err != nil || u != (r2.Usage{}) {
		t.Errorf("Usage of a bucket without a measure = %+v, %v", u, err)
	}
}

// TestBucketsFail fails the list when a jurisdiction is out of reach, instead of hiding its buckets.
func TestBucketsFail(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/r2/buckets", func(r *cftest.Request) cftest.Response {
		if r.Header.Get("cf-r2-jurisdiction") == "eu" {
			return cftest.Refuse(http.StatusBadRequest, 10001, "no")
		}
		return cftest.Result(map[string]any{"buckets": []any{}})
	})
	if _, err := r2.NewClient(s.Session()).Buckets(t.Context(), account); err != nil {
		t.Fatalf("a refused jurisdiction fails the list: %v", err)
	}
	s.Handle("GET /accounts/{account}/r2/buckets", func(r *cftest.Request) cftest.Response {
		if r.Header.Get("cf-r2-jurisdiction") == "" {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		}
		return cftest.Result(map[string]any{"buckets": []any{}})
	})
	if _, err := r2.NewClient(s.Session()).Buckets(t.Context(), account); session.KindOf(err) != session.KindForbidden {
		t.Fatalf("Buckets = %v", err)
	}
}

// TestKeys stores, lists, reads and deletes keys that a path has to escape, in a bucket of a jurisdiction.
func TestKeys(t *testing.T) {
	s := cftest.Demo()
	c := r2.NewClient(s.Session())
	ctx := t.Context()
	for _, key := range []string{"with space.txt", "a#b?c=d&e.txt", "100%25 %.txt", "a+b=c;d,e@f.txt", "日本語/été ☂.txt", "a//b", "/leading", "trailing/", "../up/./here/..", "x/../y", `back\slash`, "\"quotes\" 'n' <tags>", "line\nbreak"} {
		body := "content of " + key
		o, err := c.Upload(ctx, account, records, r2.Upload{Key: key, Body: strings.NewReader(body), Size: int64(len(body))})
		if err != nil || o.Key != key || o.Size != int64(len(body)) {
			t.Errorf("Upload(%q) = %+v, %v", key, o, err)
			continue
		}
		if ok, err := c.Exists(ctx, account, records, key); !ok || err != nil {
			t.Errorf("Exists(%q) = %v, %v", key, ok, err)
		}
		if got := object(t, s, records, key); got != body {
			t.Errorf("Download(%q) = %q", key, got)
		}
		if err := c.DeleteObject(ctx, account, records, key); err != nil {
			t.Errorf("DeleteObject(%q) = %v", key, err)
		}
		if ok, _ := c.Exists(ctx, account, records, key); ok {
			t.Errorf("%q is still there", key)
		}
	}
	before := len(s.Requests())
	for _, key := range []string{"", ".", ".."} {
		if err := c.DeleteObject(ctx, account, records, key); !errors.Is(err, r2.ErrKey) {
			t.Errorf("DeleteObject(%q) = %v", key, err)
		}
	}
	if len(s.Requests()) != before {
		t.Fatalf("a key the path cannot carry was sent: %v", s.Requests()[before:])
	}
	if !slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.Contains(r, "/objects/a%2F%2Fb") }) {
		t.Fatalf("slashes are not escaped: %v", s.Requests())
	}
}

func TestListing(t *testing.T) {
	c := r2.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	top, err := c.Objects(ctx, account, assets, r2.Query{Delimiter: r2.Delimiter})
	if err != nil || !slices.Equal(top.Folders, []string{"css/", "images/", "tmp/", "video/"}) || len(top.Objects) != 4 || top.Cursor != "" {
		t.Fatalf("Objects = %+v, %v", top, err)
	}
	var keys []string
	for q := (r2.Query{Prefix: "db/", Limit: 300}); ; {
		l, err := c.Objects(ctx, account, r2.Ref{Name: "acme-backups"}, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range l.Objects {
			keys = append(keys, o.Key)
		}
		if q.Cursor = l.Cursor; q.Cursor == "" {
			break
		}
	}
	if len(keys) != 640 || !slices.IsSorted(keys) {
		t.Fatalf("paging found %d keys", len(keys))
	}
}

type onlyReader struct{ io.Reader }

func TestUpload(t *testing.T) {
	s := cftest.Demo()
	c := r2.NewClient(s.Session())
	var length int64
	var kind string
	s.Handle("PUT /accounts/{account}/r2/buckets/{bucket}/objects/{key...}", func(r *cftest.Request) cftest.Response {
		length, kind = r.ContentLength, r.Header.Get("Content-Type")
		return cftest.Result(map[string]any{"key": r.PathValue("key"), "size": "3", "etag": "e"})
	})
	var last int64
	body := bytes.Repeat([]byte("x"), 3<<20)
	if _, err := c.Upload(t.Context(), account, assets, r2.Upload{Key: "big.json", Body: onlyReader{bytes.NewReader(body)}, Size: int64(len(body)), Progress: func(n int64) { last = n }}); err != nil {
		t.Fatal(err)
	}
	if length != int64(len(body)) || last != length || kind != "application/json" {
		t.Fatalf("sent %d of %d bytes as %q, reported %d", length, len(body), kind, last)
	}
	if _, err := c.Upload(t.Context(), account, assets, r2.Upload{Key: "none", Body: strings.NewReader("")}); err != nil || length != 0 {
		t.Fatalf("an empty object: %v, length %d", err, length)
	}
	before := len(s.Requests())
	if _, err := c.Upload(t.Context(), account, assets, r2.Upload{Key: "huge", Body: strings.NewReader(""), Size: r2.MaxUpload + 1}); !errors.Is(err, r2.ErrTooLarge) || len(s.Requests()) != before {
		t.Fatalf("over the limit: %v", err)
	}
}

func TestDownloadTo(t *testing.T) {
	s := cftest.Demo()
	c := r2.NewClient(s.Session())
	dir := t.TempDir()
	path := filepath.Join(dir, "robots.txt")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.DownloadTo(t.Context(), account, assets, "missing", path, nil); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("a missing object = %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "old" {
		t.Fatalf("a failed download replaced the file by %q", b)
	}
	if err := c.DownloadTo(t.Context(), account, assets, "robots.txt", path, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.HasPrefix(string(b), "User-agent") {
		t.Fatalf("the file holds %q", b)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestDeleteObjects(t *testing.T) {
	s := cftest.Demo()
	c := r2.NewClient(s.Session())
	backups := r2.Ref{Name: "acme-backups"}
	l, err := c.Objects(t.Context(), account, backups, r2.Query{Limit: 40})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, o := range l.Objects {
		keys = append(keys, o.Key)
	}
	if n, err := c.DeleteObjects(t.Context(), account, backups, keys); n != 40 || err != nil {
		t.Fatalf("DeleteObjects = %d, %v", n, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if n, err := c.DeleteObjects(ctx, account, backups, keys); n != 0 || session.KindOf(err) != session.KindCanceled {
		t.Fatalf("a cancelled DeleteObjects = %d, %v", n, err)
	}
	if _, err := c.DeleteFolder(t.Context(), account, backups, ""); err == nil {
		t.Fatal("DeleteFolder of no folder would empty the bucket")
	}
}

// TestDeleteMany deletes thousands of objects in a few requests, of which Cloudflare allows 1,200 in five minutes, and says what it could not delete.
func TestDeleteMany(t *testing.T) {
	s := cftest.Demo()
	c := r2.NewClient(s.Session())
	keys := []string{"robots.txt"}
	for i := range 2500 {
		keys = append(keys, fmt.Sprintf("gone-%04d", i))
	}
	keys = append(keys, "css/site.css")
	if n, err := c.DeleteObjects(t.Context(), account, assets, keys); n != len(keys) || err != nil {
		t.Errorf("DeleteObjects = %d of %d, %v", n, len(keys), err)
	}
	if n := sent(s, "DELETE "); n > 3 {
		t.Errorf("%d requests", n)
	}
	for _, key := range []string{"robots.txt", "css/site.css"} {
		if there, err := c.Exists(t.Context(), account, assets, key); there || err != nil {
			t.Errorf("%s is there: %v, %v", key, there, err)
		}
	}
	s.Handle("DELETE /accounts/{account}/r2/buckets/{bucket}/objects", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":false,"result":null,"errors":[{"code":10007,"message":"The specified key does not exist."},{"code":10069,"message":"The object is locked by the bucket policy."},{"code":10069,"message":"The object is locked by the bucket policy."}]}`))
	})
	if n, err := c.DeleteObjects(t.Context(), account, assets, keys); n != 998 || err == nil || err.Error() != "The object is locked by the bucket policy. (10069)" {
		t.Errorf("with locked objects DeleteObjects = %d, %v", n, err)
	}
}

// TestDeleteManyAgain has Cloudflare out of reach once: the same request goes again, for the bucket's jurisdiction and with the check of its catalog.
func TestDeleteManyAgain(t *testing.T) {
	s := cftest.Demo()
	keys := []string{"a b/c?.txt", "d.txt"}
	var tries int
	s.Handle("DELETE /accounts/{account}/r2/buckets/{bucket}/objects", func(r *cftest.Request) cftest.Response {
		tries++
		var got []string
		r.Decode(&got)
		if !slices.Equal(got, keys) || r.Header.Get("Content-Type") != "application/json" || r.PathValue("bucket") != records.Name ||
			r.Header.Get("cf-r2-jurisdiction") != "eu" || r.Header.Get("cf-r2-data-catalog-check") != "true" {
			t.Errorf("request %d is %s of %s with %v", tries, r.URL.Path, r.Body, r.Header)
		}
		if tries == 1 {
			down := cftest.Refuse(http.StatusServiceUnavailable, 10001, "We encountered an internal error. Please try again.")
			down.Header = http.Header{"Retry-After-Ms": {"1"}}
			return down
		}
		return cftest.Result([]any{})
	})
	if n, err := r2.NewClient(s.Session()).DeleteObjects(t.Context(), account, records, keys); n != 2 || err != nil || tries != 2 {
		t.Errorf("DeleteObjects = %d, %v after %d requests", n, err, tries)
	}
}

// TestDeleteWhatIsGone deletes what somebody else did meanwhile: Cloudflare refuses each key that is not there, and the rest have to go all the same.
func TestDeleteWhatIsGone(t *testing.T) {
	c := r2.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	keys := []string{"gone-1", "gone-2", "gone-3", "gone-4", "gone-5", "gone-6", "robots.txt", "css/site.css"}
	if n, err := c.DeleteObjects(ctx, account, assets, keys); n != len(keys) || err != nil {
		t.Errorf("DeleteObjects = %d, %v", n, err)
	}
	if there, err := c.Exists(ctx, account, assets, "robots.txt"); there || err != nil {
		t.Errorf("robots.txt is there: %v, %v", there, err)
	}
	// A bucket that is not there is a mistake, and not a key that is gone.
	if err := c.DeleteObject(ctx, account, r2.Ref{Name: "nowhere"}, "robots.txt"); session.KindOf(err) != session.KindNotFound {
		t.Errorf("DeleteObject in no bucket = %v", err)
	}
}

// losing loses the answer to the first request of a method, after the server did what it asked.
type losing struct {
	*cftest.Server
	method string
}

func (l *losing) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := l.Server.RoundTrip(r)
	if r.Method == l.method {
		l.method = ""
		return nil, io.ErrUnexpectedEOF
	}
	return resp, err
}

// TestRemoveDomainAnswerLost has the SDK ask again for what the first request did.
func TestRemoveDomainAnswerLost(t *testing.T) {
	c := r2.NewClient(session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: &losing{cftest.Demo(), http.MethodDelete}}}))
	if err := c.RemoveDomain(t.Context(), account, assets, "cdn.example.com"); err != nil {
		t.Errorf("RemoveDomain = %v", err)
	}
	if left, err := c.Domains(t.Context(), account, assets); len(left) != 0 || err != nil {
		t.Errorf("Domains = %+v, %v", left, err)
	}
	if err := c.RemoveDomain(t.Context(), account, r2.Ref{Name: "nowhere"}, "cdn.example.com"); session.KindOf(err) != session.KindNotFound {
		t.Errorf("RemoveDomain in no bucket = %v", err)
	}
}

func TestRules(t *testing.T) {
	c := r2.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	cors, err := c.CORS(ctx, account, assets)
	if err != nil || len(cors.Rules) != 1 || cors.Rules[0].MaxAgeSeconds != 3600 || !strings.Contains(cors.JSON, "\n  {") {
		t.Fatalf("CORS = %+v, %v", cors, err)
	}
	// A bucket without rules answers 404, which is no failure; one that is not there is.
	if none, err := c.CORS(ctx, account, records); err != nil || none.JSON != "[]" {
		t.Fatalf("CORS of a bucket without rules = %+v, %v", none, err)
	}
	if _, err := c.CORS(ctx, account, r2.Ref{Name: "nowhere"}); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("CORS of no bucket = %v", err)
	}
	if err := c.SetCORS(ctx, account, records, "[]"); err != nil {
		t.Fatalf("SetCORS of nothing where there was nothing = %v", err)
	}
	if err := c.SetCORS(ctx, account, r2.Ref{Name: "nowhere"}, "[]"); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("SetCORS of nothing in no bucket = %v", err)
	}
	if err := c.SetCORS(ctx, account, assets, `[{"origins": []}]`); err == nil {
		t.Fatal("Cloudflare's refusal is lost")
	}
	if err := c.SetCORS(ctx, account, assets, `{"rules": [{"allowed": {"origins": ["*"], "methods": ["GET"]}, "future": 1}]}`); err != nil {
		t.Fatal(err)
	}
	if cors, err := c.CORS(ctx, account, assets); err != nil || !strings.Contains(cors.JSON, "future") {
		t.Fatalf("a field this package does not know is lost: %+v, %v", cors, err)
	}
	if err := c.SetCORS(ctx, account, assets, `[]`); err != nil {
		t.Fatal(err)
	}
	if err := c.SetCORS(ctx, account, assets, `{"rule": []}`); !errors.Is(err, r2.ErrRules) {
		t.Fatal("JSON without rules is taken for no rules")
	}
	life, err := c.Lifecycle(ctx, account, assets)
	if err != nil || len(life.Rules) != 2 || life.Rules[1].Delete.Condition.Age() != 30*24*time.Hour {
		t.Fatalf("Lifecycle = %+v, %v", life, err)
	}
}

func TestDomains(t *testing.T) {
	s := cftest.Demo()
	c := r2.NewClient(s.Session())
	ctx := t.Context()
	if err := c.AddDomain(ctx, account, assets, "deep.files.example.com", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.AddDomain(ctx, account, assets, "https://Bücher.example.com/", ""); err != nil {
		t.Fatal(err)
	}
	if list, err := c.Domains(ctx, account, assets); err != nil || !slices.ContainsFunc(list, func(d r2.Domain) bool { return d.Name == "xn--bcher-kva.example.com" }) {
		t.Fatalf("Domains = %+v, %v", list, err)
	}
	if err := c.AddDomain(ctx, account, assets, "files.example.org", ""); !errors.Is(err, r2.ErrNoZone) {
		t.Fatalf("a domain of no zone = %v", err)
	}
	if err := c.SetDomainEnabled(ctx, account, assets, "deep.files.example.com", false); err != nil {
		t.Fatal(err)
	}
	list, err := c.Domains(ctx, account, assets)
	if err != nil || len(list) != 3 || list[1].ZoneID != cftest.ZoneID || list[1].Enabled {
		t.Fatalf("Domains = %+v, %v", list, err)
	}
	if err := c.RemoveDomain(ctx, account, assets, "deep.files.example.com"); err != nil {
		t.Fatal(err)
	}
	if d, err := c.SetDevDomain(ctx, account, assets, false); err != nil || d.Enabled || d.Domain == "" {
		t.Fatalf("SetDevDomain = %+v, %v", d, err)
	}
}

func TestCreateBucket(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("id:bucket-staging", 5*time.Second)
	app.Press("id:add")
	app.Type("id:bucket-name", "Bad Name")
	if app.Enabled("id:bucket-form-submit") {
		t.Fatal("a name Cloudflare refuses can be sent")
	}
	app.Clear("id:bucket-name")
	app.Type("id:bucket-name", " staging ")
	app.Press("id:bucket-form-submit")
	app.WaitFor("id:bucket-form-error", 5*time.Second)
	app.Clear("id:bucket-name")
	app.Type("id:bucket-name", "new-bucket")
	app.Press("id:bucket-form-submit")
	app.WaitFor("id:objects", 5*time.Second)
	app.WaitFor("id:empty", 5*time.Second)
}

func TestDeleteBucket(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	app.Press("id:settings")
	app.WaitFor("id:usage-size", 5*time.Second)
	app.ScrollIntoView("id:delete-bucket")
	app.Press("id:delete-bucket")
	if app.Enabled("id:confirm-action") {
		t.Fatal("the bucket's name is not asked for")
	}
	app.Type("id:confirm-name", "acme-assets")
	app.Press("id:confirm-action")
	app.WaitFor("id:confirm-error", 5*time.Second)
	if got := app.Find("id:confirm-error").Text; !strings.Contains(got, "not empty") {
		t.Fatalf("the dialog says %q", got)
	}
}

// TestStorageClass shows the class the bucket has, which the list does not say, and changes it.
func TestStorageClass(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("id:bucket-acme-backups", 5*time.Second)
	app.Press("id:bucket-acme-backups")
	app.WaitFor("id:settings", 5*time.Second)
	app.Press("id:settings")
	app.WaitFor("id:class", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:class >> text:Infrequent Access") })
	app.Press("id:class")
	app.WaitFor("role:option >> text:Standard", 5*time.Second)
	app.Press("role:option >> text:Standard")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:class >> text:Standard") })
	b, err := r2.NewClient(s.Session()).Bucket(t.Context(), account, r2.Ref{Name: "acme-backups"})
	if err != nil || b.StorageClass != r2.Standard {
		t.Fatalf("Bucket = %+v, %v", b, err)
	}
}

// TestBrowse walks into folders and back up, and keeps the prefix whole.
func TestBrowse(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	app.Press("id:object-images/")
	app.WaitFor("id:object-images/products/", 5*time.Second)
	app.Press("id:object-images/products/")
	app.WaitFor("id:object-images/products/tent.webp", 5*time.Second)
	app.Press("id:path >> text:acme-assets")
	app.WaitFor("id:object-index.html", 5*time.Second)
	app.WaitForGone("id:object-images/products/tent.webp", 5*time.Second)
	app.Press("id:object-tmp/")
	app.WaitFor("id:object-tmp/été/", 5*time.Second)
	app.Press("id:object-tmp/été/")
	app.WaitFor("id:object-tmp/été/日本語 メモ.txt", 5*time.Second)
	app.Press("id:object-tmp/été/日本語 メモ.txt")
	app.WaitFor("id:preview-text", 5*time.Second)
}

func TestFilterAndLoadMore(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("id:bucket-acme-backups", 5*time.Second)
	app.Press("id:bucket-acme-backups")
	app.WaitFor("id:object-db/", 5*time.Second)
	app.Press("id:object-db/")
	app.WaitFor("id:load-more", 5*time.Second)
	app.Press("id:load-more")
	app.WaitForGone("id:load-more", 5*time.Second)
	app.Type("id:search", "2025-0")
	app.WaitUntil(2*time.Second, func() bool {
		// The filter is Cloudflare's, since not every object is here.
		return slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.Contains(r+"&", "prefix=db%2F2025-0&") })
	})
	app.WaitForGone("id:object-db/2024-12-01.sql.gz", 5*time.Second)
	app.Clear("id:search")
	app.Type("id:search", "zzz")
	app.WaitFor("id:no-match", 2*time.Second)
}

func pick(t *testing.T, app *nsgotest.App, files map[string]string) {
	t.Helper()
	dir := t.TempDir()
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		var list []core.File
		for name, body := range files {
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			list = append(list, core.File{Name: name, Path: path, Size: int64(len(body))})
		}
		return list
	}
}

func TestUploadFiles(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	app.Press("id:object-css/")
	app.WaitFor("id:object-css/site.css", 5*time.Second)
	pick(t, app, map[string]string{"new & shiny #1.css": "new", "site.css": "replaced"})
	app.Press("id:upload")
	app.WaitFor("id:replace-action", 5*time.Second)
	app.WaitFor("id:object-css/new & shiny #1.css", 5*time.Second)
	if got := object(t, s, assets, "css/site.css"); got == "replaced" {
		t.Fatal("a file was replaced before the user said so")
	}
	app.Press("id:replace-action")
	app.WaitUntil(5*time.Second, func() bool { return object(t, s, assets, "css/site.css") == "replaced" })
	app.WaitForGone("id:transfers", 5*time.Second)
}

func TestDropFiles(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	path := filepath.Join(t.TempDir(), "dropped.txt")
	if err := os.WriteFile(path, []byte("dropped"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.DropFiles("id:drop", fileURL(path))
	app.WaitFor("id:object-dropped.txt", 5*time.Second)
	if got := object(t, s, assets, "dropped.txt"); got != "dropped" {
		t.Fatalf("stored %q", got)
	}
}

// TestUploadFails keeps what failed, with why, until it is tried again.
func TestUploadFails(t *testing.T) {
	s := cftest.Demo()
	const pattern = "PUT /accounts/{account}/r2/buckets/{bucket}/objects/{key...}"
	s.Handle(pattern, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10042, "The object is locked.")
	})
	app := openAssets(t, s, 900)
	pick(t, app, map[string]string{"a.txt": "a"})
	app.Press("id:upload")
	app.WaitFor("id:transfer-error", 5*time.Second)
	s.Handle(pattern, func(*cftest.Request) cftest.Response { return cftest.Result(map[string]any{}) })
	app.Press("id:transfer-retry")
	app.WaitForGone("id:transfers", 5*time.Second)

	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: "film.mov", Path: "/nowhere", Size: r2.MaxUpload + 1}}
	}
	puts := sent(s, "PUT ")
	app.Press("id:upload")
	app.WaitFor("id:transfer-error", 5*time.Second)
	if got := app.Find("id:transfer-error").Text; !strings.Contains(got, "300 MB") {
		t.Fatalf("a file over the limit says %q", got)
	}
	if app.Exists("id:transfer-retry") || sent(s, "PUT ") != puts {
		t.Fatal("a file over the limit is sent, or offers to be")
	}
	app.Press("id:transfer-stop")
	app.WaitForGone("id:transfers", 5*time.Second)
}

// blocked is a file that gives nothing until its reader is closed.
type blocked struct{ stop chan struct{} }

func (b *blocked) Read([]byte) (int, error) { <-b.stop; return 0, errors.New("closed") }
func (b *blocked) Close() error             { return nil }

func TestCancelUpload(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	files := &blocked{stop: make(chan struct{})}
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: "slow.bin", Size: 100, Opener: func() (io.ReadCloser, error) { return files, nil }}}
	}
	app.Press("id:upload")
	app.WaitFor("id:transfer-stop", 5*time.Second)
	app.Press("id:transfer-stop")
	app.WaitForGone("id:transfers", 5*time.Second)
	close(files.stop)
	app.Settle()
	if app.Exists("id:transfers") {
		t.Fatal("a cancelled upload came back")
	}
}

// TestObjectSheet opens an object as an app that takes a phone's forms does: a sheet, no wider than the window.
func TestObjectSheet(t *testing.T) {
	s := cftest.Demo()
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOn, Compact: ui.CompactAuto})
		return r2.View{Session: s.Session(), AccountID: account}
	}, nsgotest.Size(390, 780), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, Locale: "en-US"}))
	app.WaitFor("id:bucket-acme-assets", 5*time.Second)
	app.Press("id:bucket-acme-assets")
	app.WaitFor("id:object-sunrise.png", 5*time.Second)
	app.Press("id:object-sunrise.png")
	app.WaitFor("id:preview-image", 5*time.Second)
	app.Advance(time.Second)
	for _, id := range []string{"preview-image", "object-delete", "object-close"} {
		if f := app.Find("id:" + id).Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 390 {
			t.Errorf("%s stands at %v, past a window 390 points wide", id, f)
		}
	}
	app.Screenshot("phone-object-sheet")
}

func TestPreviewAndDownload(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	app.Press("id:object-sunrise.png")
	app.WaitFor("id:preview-image", 5*time.Second)
	app.Press("id:object-close")
	app.WaitForGone("id:object-info", 5*time.Second)
	app.Press("id:object-robots.txt")
	app.WaitFor("id:preview-text", 5*time.Second)
	path := filepath.Join(t.TempDir(), "robots.txt")
	app.SaveFile = func(nsgotest.FileSave) string { return path }
	app.Press("id:object-download")
	app.WaitFor("text:robots.txt downloaded", 5*time.Second)
	if b, _ := os.ReadFile(path); !strings.HasPrefix(string(b), "User-agent") {
		t.Fatalf("the file holds %q", b)
	}
	if len(app.Saves) != 1 || app.Saves[0].Name != "robots.txt" || !app.Saves[0].ChooseOnly {
		t.Fatalf("Saves = %+v", app.Saves)
	}
}

func TestDeleteSelected(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	app.Press("id:object-robots.txt >> id:select")
	app.Press("id:object-index.html >> id:select")
	if got := app.Find("id:selected").Text; got != "2 selected" {
		t.Fatalf("the bar says %q", got)
	}
	app.Press("id:delete-selected")
	app.Press("id:confirm-action")
	app.WaitForGone("id:object-robots.txt", 5*time.Second)
	if sent(s, "DELETE ") != 1 || app.Exists("id:object-index.html") || !app.Exists("id:object-sunrise.png") {
		t.Fatalf("deleted %v", s.Requests())
	}
	app.WaitFor("id:search", 5*time.Second)
}

func TestDeleteFolder(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	app.Press("id:object-tmp/")
	app.WaitFor("id:object-tmp/été/", 5*time.Second)
	app.Press("label:More")
	app.Press("id:delete-folder")
	app.Type("id:confirm-name", "tmp")
	app.Press("id:confirm-action")
	app.WaitFor("id:object-index.html", 5*time.Second)
	app.WaitFor("id:transfers", 5*time.Second)
	app.WaitForGone("id:object-tmp/", 10*time.Second)
	if !app.Exists("id:object-css/") {
		t.Fatal("another folder went too")
	}
}

func TestSettings(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	app.Press("id:settings")
	app.WaitFor("id:dev-switch", 5*time.Second)
	app.Press("id:dev-switch")
	app.WaitUntil(5*time.Second, func() bool { return sent(s, "PUT ") == 1 })
	app.WaitUntil(5*time.Second, func() bool { return !app.Exists("text:/^https:.*r2.dev/") })
	app.Press("id:dev-switch")
	app.WaitFor("id:confirm-action", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("text:/^https:.*r2.dev/", 5*time.Second)

	app.ScrollIntoView("id:add-domain")
	app.Press("id:add-domain")
	app.Type("id:domain-name", "files.elsewhere.net")
	app.Press("id:domain-form-submit")
	app.WaitFor("text:/in no zone/", 5*time.Second)
	app.Clear("id:domain-name")
	app.Type("id:domain-name", "https://files.example.com/")
	app.Press("id:domain-form-submit")
	app.WaitFor("id:domain-files.example.com", 5*time.Second)
	if !app.Exists("id:domain-files.example.com >> text:TLS 1.0 or later") {
		t.Error("the new domain does not say its version of TLS")
	}
	app.Press("id:domain-files.example.com >> id:domain-menu")
	app.WaitFor("id:domain-remove", 5*time.Second)
	app.Press("id:domain-remove")
	app.WaitFor("id:confirm-action", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:domain-files.example.com", 5*time.Second)
}

// TestDomainTLS turns old versions of TLS away from a domain, which stays as it was otherwise.
func TestDomainTLS(t *testing.T) {
	for _, width := range []core.Points{900, 360} {
		s := cftest.Demo()
		app := openAssets(t, s, width)
		app.Press("id:settings")
		app.WaitFor("id:domain-cdn.example.com >> text:TLS 1.2 or later", 5*time.Second)
		app.ScrollIntoView("id:domain-cdn.example.com")
		app.Press("label:More for cdn.example.com")
		app.WaitFor("id:domain-tls", 5*time.Second)
		app.Press("id:domain-tls")
		app.WaitFor("id:tls-form", 5*time.Second)
		if app.Enabled("id:tls-form-submit") {
			t.Error("what the domain has already can be saved")
		}
		app.Press("id:tls-version")
		app.WaitFor("id:tls-1.3", 5*time.Second)
		app.Press("id:tls-1.3")
		app.Press("id:tls-form-submit")
		app.WaitForGone("id:tls-form", 5*time.Second)
		app.WaitFor("id:domain-cdn.example.com >> text:TLS 1.3 or later", 5*time.Second)
		list, err := r2.NewClient(s.Session()).Domains(t.Context(), cftest.AccountID, r2.Ref{Name: "acme-assets"})
		if err != nil || len(list) != 1 || !list[0].Enabled || list[0].MinTLS != "1.3" {
			t.Errorf("Domains = %+v, %v", list, err)
		}
	}
}

func TestEditRules(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	app.Press("id:settings")
	app.WaitFor("text:Expire temporary files", 5*time.Second)
	app.WaitFor("text:/Delete after 30 days/", 5*time.Second)
	app.ScrollIntoView("id:edit-lifecycle")
	app.Press("id:edit-lifecycle")
	app.WaitFor("id:rules-json", 5*time.Second)
	if app.Enabled("id:save-rules") {
		t.Fatal("nothing changed, yet it can be saved")
	}
	app.Press("id:add-rule")
	app.Press("id:save-rules")
	app.WaitForGone("id:rules-page", 5*time.Second)
	app.WaitFor("text:New rule", 5*time.Second)
	// Cloudflare wants an id for each rule of its own.
	app.ScrollIntoView("id:edit-lifecycle")
	app.Press("id:edit-lifecycle")
	app.WaitFor("id:rules-json", 5*time.Second)
	app.Press("id:add-rule")
	app.Press("id:add-rule")
	app.Press("id:save-rules")
	app.WaitForGone("id:rules-page", 5*time.Second)
	app.WaitFor("text:New rule 3", 5*time.Second)
	app.ScrollIntoView("id:edit-lifecycle")
	app.Press("id:edit-lifecycle")
	app.WaitFor("id:rules-json", 5*time.Second)
	app.Clear("id:rules-json")
	app.Type("id:rules-json", "[3, x")
	app.WaitFor("text:/^Line 1: /", 5*time.Second)
	if app.Enabled("id:save-rules") || app.Enabled("id:add-rule") {
		t.Fatal("malformed JSON can be saved")
	}
	app.Press("label:Back")
	app.WaitFor("text:Discard your changes?", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:rules-json", 5*time.Second)
}

func TestFailure(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/r2/buckets", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	s.Handle("GET /accounts/{account}/r2/buckets", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"buckets": []any{}})
	})
	app.Press("id:retry")
	app.WaitFor("id:empty", 5*time.Second)
}

// TestPhone puts what a row says under its name in a narrow window, and takes a file there too.
func TestPhone(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 360)
	if app.Exists("text:Modified") || !app.Exists("id:object-robots.txt >> text:/^30 bytes · /") {
		t.Fatalf("a row says %q", app.Texts())
	}
	pick(t, app, map[string]string{"photo.txt": "p"})
	app.Press("id:upload")
	app.WaitFor("id:object-photo.txt", 5*time.Second)
}

// TestSettingsFail says what of a bucket's settings does not load, and loads it on the row's button.
func TestSettingsFail(t *testing.T) {
	s := cftest.Demo()
	const pattern = "GET /accounts/{account}/r2/buckets/{bucket}/domains/custom"
	s.Handle(pattern, func(*cftest.Request) cftest.Response { return cftest.Refuse(http.StatusBadRequest, 10001, "Not now.") })
	app := openAssets(t, s, 900)
	app.Press("id:settings")
	app.WaitFor("text:/Not now/", 5*time.Second)
	s.Handle(pattern, func(*cftest.Request) cftest.Response { return cftest.Result(map[string]any{"domains": []any{}}) })
	app.Press("id:row-retry")
	app.WaitForGone("id:row-failure", 5*time.Second)
}

// TestLook saves how the pages look; only a run on a platform draws, as `nsgo test -target macos ./r2 -run Look`.
func TestLook(t *testing.T) {
	shot := func(app *nsgotest.App, name string) {
		app.Advance(time.Second)
		app.Screenshot(name)
	}
	// keys makes a key on their page, and opens another.
	keys := func(app *nsgotest.App, prefix string) {
		app.WaitFor("text:Contract archive", 5*time.Second)
		shot(app, prefix+"keys")
		app.Press("id:add-key")
		app.WaitFor("id:key-form", 5*time.Second)
		app.Type("id:key-name", "site")
		app.Type("id:key-buckets >> role:combobox", "acme-assets")
		app.WaitFor("role:option", 5*time.Second)
		app.Press("role:option")
		app.Key("Escape")
		shot(app, prefix+"key-form")
		app.Press("id:key-form-submit")
		app.WaitFor("id:made-secret", 5*time.Second)
		shot(app, prefix+"key-made")
		app.Press("id:key-made-done")
		app.WaitForGone("id:key-made", 5*time.Second)
		app.Press("text:Contract archive")
		app.WaitFor("id:key-info", 5*time.Second)
		shot(app, prefix+"key-info")
		app.Press("id:key-info-close")
	}
	t.Run("desktop", func(t *testing.T) {
		s := cftest.Demo()
		app := start(t, s, 900)
		app.WaitFor("id:bucket-staging", 5*time.Second)
		shot(app, "buckets")
		app.Press("id:more")
		app.WaitFor("id:access-keys", 5*time.Second)
		app.Press("id:access-keys")
		keys(app, "")
		app.Press("label:Back")
		app.WaitForGone("id:keys", 5*time.Second)
		app.Press("id:add")
		app.WaitFor("id:bucket-form", 5*time.Second)
		shot(app, "create")
		app.Press("id:bucket-form-cancel")
		app.Press("id:bucket-acme-assets")
		app.WaitFor("id:object-index.html", 5*time.Second)
		app.Press("id:object-robots.txt >> id:select")
		app.Press("id:object-index.html >> id:select")
		shot(app, "objects")
		app.Press("id:deselect")
		app.Press("id:object-sunrise.png")
		app.WaitFor("id:preview-image", 5*time.Second)
		shot(app, "picture")
		app.Press("id:object-close")
		app.Press("id:object-index.html")
		app.WaitFor("id:preview-text", 5*time.Second)
		app.WaitFor("id:public-url", 5*time.Second)
		shot(app, "text")
		app.Press("id:object-link")
		app.WaitFor("id:link-form", 5*time.Second)
		typeKey(app, "link")
		shot(app, "link")
		app.Press("id:link-form-submit")
		app.WaitFor("id:link-url", 5*time.Second)
		shot(app, "link-made")
		app.Press("id:link-made-close")
		app.Press("id:more")
		app.WaitFor("id:new-folder", 5*time.Second)
		shot(app, "object-menu")
		app.Press("id:new-folder")
		app.WaitFor("id:folder-form", 5*time.Second)
		app.Type("id:folder-name", "press")
		shot(app, "new-folder")
		app.Press("id:folder-form-cancel")
		app.WaitForGone("id:folder-form", 5*time.Second)
		app.Press("id:more")
		app.Press("id:upload-as")
		app.WaitFor("id:upload-form", 5*time.Second)
		app.Type("id:upload-type", "plain")
		shot(app, "upload-as")
		app.Press("id:upload-form-cancel")
		app.WaitForGone("id:upload-form", 5*time.Second)
		app.Press("id:more")
		app.Press("id:share-upload")
		app.WaitFor("id:upload-link-form", 5*time.Second)
		app.Type("id:upload-link-name", "catalogue 2027.pdf")
		shot(app, "upload-link")
		app.Press("id:upload-link-form-cancel")
		app.Press("id:tab-metrics")
		app.WaitFor("id:chart", 5*time.Second)
		app.Press("id:metric-class-b")
		app.WaitUntil(5*time.Second, func() bool { return !metricSays(app, "size", "—") && !metricSays(app, "downloaded", "—") })
		shot(app, "metrics")
		app.Press("id:period-month")
		app.Press("id:metric-size")
		app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:chart") && !metricSays(app, "size", "—") })
		shot(app, "metrics-month")
		app.Press("id:tab-objects")
		app.Press("id:settings")
		app.WaitFor("text:Expire temporary files", 5*time.Second)
		app.WaitFor("id:usage-size", 5*time.Second)
		shot(app, "settings")
		app.ScrollIntoView("id:domain-cdn.example.com")
		app.Press("id:domain-cdn.example.com >> id:domain-menu")
		app.WaitFor("id:domain-tls", 5*time.Second)
		app.Press("id:domain-tls")
		app.WaitFor("id:tls-form", 5*time.Second)
		shot(app, "domain-tls")
		app.Press("id:tls-form-cancel")
		app.WaitForGone("id:tls-form", 5*time.Second)
		app.ScrollIntoView("id:delete-bucket")
		shot(app, "settings-end")
		app.ScrollIntoView("id:add-lock")
		shot(app, "settings-locks")
		app.Press("id:add-lock")
		app.WaitFor("id:lock-form", 5*time.Second)
		app.Type("id:lock-name", "Signed contracts")
		app.Type("id:lock-prefix", "invoices/")
		app.Press("id:lock-form-submit")
		app.WaitFor("id:lock-form-error", 5*time.Second)
		shot(app, "lock")
		app.Press("id:lock-form-cancel")
		app.WaitForGone("id:lock-form", 5*time.Second)
		app.ScrollIntoView("id:add-notification")
		app.Press("id:add-notification")
		app.WaitFor("id:notification-form", 5*time.Second)
		app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:notify-queue") })
		app.Press("id:notify-queue")
		app.Press("role:option >> text:/^orders$/")
		app.Press("id:notify-deleted")
		app.Type("id:notify-prefix", "images/products/")
		app.Press("id:notification-form-submit")
		app.WaitFor("id:notification-form-error", 5*time.Second)
		shot(app, "notification")
		app.Press("id:notification-form-cancel")
		app.WaitForGone("id:notification-form", 5*time.Second)
		app.Press("id:edit-lifecycle")
		app.WaitFor("id:rules-json", 5*time.Second)
		shot(app, "rules")
	})
	t.Run("transfers", func(t *testing.T) {
		s := cftest.Demo()
		app := openAssets(t, s, 900)
		app.Press("id:object-images/")
		app.WaitFor("id:object-images/products/", 5*time.Second)
		stop := &blocked{stop: make(chan struct{})}
		defer close(stop.stop)
		slow := func() (io.ReadCloser, error) {
			return struct {
				io.Reader
				io.Closer
			}{io.MultiReader(bytes.NewReader(make([]byte, 30<<20)), stop), stop}, nil
		}
		app.PickFiles = func(nsgotest.FilePick) []core.File {
			return []core.File{{Name: "IMG_2041.heic", Size: 48 << 20, Opener: slow}, {Name: "drone footage of the whole valley, uncut.mov", Size: 2 << 30, Opener: slow}}
		}
		app.Press("id:upload")
		app.WaitFor("id:transfer-error", 5*time.Second)
		app.WaitFor("text:/30 MB of/", 2*time.Second)
		shot(app, "transfers")
	})
	t.Run("phone", func(t *testing.T) {
		app := start(t, cftest.Demo(), 390)
		app.WaitFor("id:bucket-staging", 5*time.Second)
		shot(app, "phone-buckets")
		app.Press("id:more")
		app.WaitFor("id:access-keys", 5*time.Second)
		app.Press("id:access-keys")
		keys(app, "phone-")
		app.Press("label:Back")
		app.WaitForGone("id:keys", 5*time.Second)
		app.Press("id:bucket-acme-assets")
		app.WaitFor("id:object-index.html", 5*time.Second)
		shot(app, "phone-objects")
		app.Press("id:tab-metrics")
		app.WaitFor("id:chart", 5*time.Second)
		app.Press("id:metric-class-b")
		app.WaitUntil(5*time.Second, func() bool { return !metricSays(app, "size", "—") && !metricSays(app, "downloaded", "—") })
		shot(app, "phone-metrics")
		app.Press("id:tab-objects")
		app.WaitFor("id:object-index.html", 5*time.Second)
		app.Press("id:object-index.html")
		app.WaitFor("id:preview-text", 5*time.Second)
		app.WaitFor("id:public-url", 5*time.Second)
		shot(app, "phone-object")
		app.Press("id:object-link")
		app.WaitFor("id:link-form", 5*time.Second)
		typeKey(app, "link")
		shot(app, "phone-link")
		app.Press("id:link-form-submit")
		app.WaitFor("id:link-url", 5*time.Second)
		shot(app, "phone-link-made")
		app.Press("id:link-made-close")
		app.Press("id:settings")
		app.WaitFor("text:Expire temporary files", 5*time.Second)
		shot(app, "phone-settings")
		app.WaitFor("id:notification-image-uploads", 5*time.Second)
		app.ScrollIntoView("id:add-lock")
		shot(app, "phone-locks")
		app.Press("id:add-lock")
		app.WaitFor("id:lock-form", 5*time.Second)
		shot(app, "phone-lock")
		app.Press("id:lock-form-cancel")
		app.WaitForGone("id:lock-form", 5*time.Second)
		app.ScrollIntoView("id:add-notification")
		shot(app, "phone-notifications")
		app.Press("id:add-notification")
		app.WaitFor("id:notification-form", 5*time.Second)
		shot(app, "phone-notification")
	})
	t.Run("dark", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900, func(e *core.Environment) { e.Dark = true })
		app.WaitFor("id:bucket-staging", 5*time.Second)
		app.Press("id:bucket-acme-assets")
		app.WaitFor("id:object-index.html", 5*time.Second)
		shot(app, "dark-objects")
	})
}

var lake = r2.Ref{Name: "acme-lakehouse"}

// TestCatalog changes a bucket with Basin Catalog's tables only when told to, and asks once.
func TestCatalog(t *testing.T) {
	s := cftest.Demo()
	c := r2.NewClient(s.Session())
	ctx := t.Context()
	const rules = `[{"id": "x", "enabled": true, "conditions": {"prefix": ""}}]`
	for name, change := range map[string]func(c *r2.Client) error{
		"Upload": func(c *r2.Client) error {
			_, err := c.Upload(ctx, account, lake, r2.Upload{Key: "a", Body: strings.NewReader("a"), Size: 1})
			return err
		},
		"DeleteObject": func(c *r2.Client) error { return c.DeleteObject(ctx, account, lake, "a") },
		"SetLifecycle": func(c *r2.Client) error { return c.SetLifecycle(ctx, account, lake, rules) },
		"DeleteFolder": func(c *r2.Client) error { _, err := c.DeleteFolder(ctx, account, lake, "none/"); return err },
		"EmptyBucket":  func(c *r2.Client) error { _, err := c.EmptyBucket(ctx, account, lake); return err },
	} {
		before := len(s.Requests())
		if err := change(c); !errors.Is(err, r2.ErrCatalog) || len(s.Requests())-before != 1 {
			t.Errorf("%s = %v after %d requests", name, err, len(s.Requests())-before)
		}
		if err := change(c.WithoutCatalogCheck()); err != nil {
			t.Errorf("%s without the check = %v", name, err)
		}
	}
	if err := c.DeleteObject(ctx, account, assets, "robots.txt"); err != nil {
		t.Errorf("a bucket without a catalog: %v", err)
	}
}

// TestCatalogAsks stores, deletes and saves rules in a bucket of Basin Catalog's only after a question of its own.
func TestCatalogAsks(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("id:bucket-acme-lakehouse", 5*time.Second)
	app.Press("id:bucket-acme-lakehouse")
	app.WaitFor("id:object-exports/", 5*time.Second)
	app.Press("id:object-exports/")
	app.WaitFor("id:object-exports/orders.csv", 5*time.Second)
	exists := func(key string) bool {
		ok, err := r2.NewClient(s.Session()).Exists(t.Context(), account, lake, key)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	pick(t, app, map[string]string{"a.txt": "a", "b.txt": "b"})
	app.Press("id:upload")
	app.WaitUntil(5*time.Second, func() bool { return len(app.Query("id:transfer-retry")) == 2 })
	if got := app.Find("id:transfer-error >> nth=0").Text; !strings.Contains(got, "Basin Catalog") || exists("exports/a.txt") {
		t.Fatalf("the upload says %q", got)
	}
	app.Press("id:transfer-retry >> nth=0")
	app.WaitFor("text:Change a Basin Catalog bucket?", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:transfers", 5*time.Second)
	if !exists("exports/a.txt") || !exists("exports/b.txt") {
		t.Fatal("one answer does not do for both files")
	}

	// The uploads load the list again, which drops what is selected.
	app.WaitUntil(5*time.Second, func() bool {
		return app.Exists("id:object-exports/a.txt") && app.Exists("id:object-exports/b.txt") && app.Enabled("id:refresh")
	})
	app.Press("id:object-exports/orders.csv >> id:select")
	app.Press("id:delete-selected")
	app.Press("id:confirm-action")
	app.WaitFor("text:Change a Basin Catalog bucket?", 5*time.Second)
	if !exists("exports/orders.csv") {
		t.Fatal("deleted before the user said so")
	}
	app.Press("id:confirm-action")
	app.WaitForGone("id:object-exports/orders.csv", 5*time.Second)

	app.Press("label:More")
	app.Press("id:delete-folder")
	app.Type("id:confirm-name", "exports")
	app.Press("id:confirm-action")
	app.WaitFor("text:Change a Basin Catalog bucket?", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm", 5*time.Second)
	app.WaitForGone("id:object-exports/", 10*time.Second)

	app.Press("id:settings")
	// The rows move while the parts above them load, which Refresh waits for too.
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:settings-page") && app.Enabled("id:settings-page >> id:refresh") })
	app.ScrollIntoView("id:edit-lifecycle")
	app.Press("id:edit-lifecycle")
	app.WaitFor("id:rules-json", 5*time.Second)
	app.Press("id:add-rule")
	app.Press("id:save-rules")
	app.WaitFor("text:Change a Basin Catalog bucket?", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("text:New rule", 5*time.Second)
}

// gate holds back the listings of one prefix until it is opened.
type gate struct {
	next   http.RoundTripper
	prefix string
	open   chan struct{}
}

func (g *gate) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Query().Get("prefix") == g.prefix {
		select {
		case <-g.open:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return g.next.RoundTrip(r)
}

func startGated(t *testing.T, s *cftest.Server, prefix string) (*nsgotest.App, *gate) {
	t.Helper()
	g := &gate{next: s, prefix: prefix, open: make(chan struct{})}
	session := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: g}})
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return r2.View{Session: session, AccountID: account} }, nsgotest.Size(900, 700),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:bucket-acme-assets", 5*time.Second)
	app.Press("id:bucket-acme-assets")
	app.WaitFor("id:object-index.html", 5*time.Second)
	return app, g
}

func file(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return fileURL(path)
}

// fileURL is path's URL as a drop brings it, /C:/ for a Windows drive.
func fileURL(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

// TestDropWhileChecking takes files while the names of others are being asked about, and stores all of them though the user goes to another folder.
func TestDropWhileChecking(t *testing.T) {
	s := cftest.Demo()
	app, g := startGated(t, s, "slow.txt")
	app.DropFiles("id:drop", file(t, "slow.txt", "slow"))
	app.WaitFor("id:transfers", 5*time.Second)
	app.DropFiles("id:drop", file(t, "quick.txt", "quick"))
	app.WaitUntil(5*time.Second, func() bool { return sent(s, "PUT ") == 1 })
	app.Press("id:object-css/")
	app.WaitFor("id:object-css/site.css", 5*time.Second)
	close(g.open)
	app.WaitForGone("id:transfers", 5*time.Second)
	if object(t, s, assets, "slow.txt") != "slow" || object(t, s, assets, "quick.txt") != "quick" {
		t.Fatal("a file is not stored under the folder it was dropped on")
	}
}

// TestCancelWhileChecking sends nothing of a file given up before its name is known to be free.
func TestCancelWhileChecking(t *testing.T) {
	s := cftest.Demo()
	app, g := startGated(t, s, "slow.txt")
	app.DropFiles("id:drop", file(t, "slow.txt", "slow"))
	app.Press("id:transfer-stop")
	app.WaitForGone("id:transfers", 5*time.Second)
	close(g.open)
	app.Advance(time.Second)
	if sent(s, "PUT ") != 0 || app.Exists("id:transfers") {
		t.Fatal("a file that was given up is sent")
	}
}

// TestSameNameTwice asks before the second of two files of one name replaces the first.
func TestSameNameTwice(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	app.DropFiles("id:drop", file(t, "logo.txt", "first"), file(t, "logo.txt", "second"))
	app.WaitFor("text:Replace logo.txt?", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return sent(s, "PUT ") == 1 })
	app.Press("id:replace-cancel")
	app.WaitForGone("id:transfers", 5*time.Second)
	if got := object(t, s, assets, "logo.txt"); got != "first" || sent(s, "PUT ") != 1 {
		t.Fatalf("stored %q", got)
	}
	app.DropFiles("id:drop", file(t, "logo.txt", "third"), file(t, "logo.txt", "fourth"))
	app.WaitFor("text:Replace 2 objects?", 5*time.Second)
	app.Press("id:replace-action")
	app.WaitForGone("id:transfers", 5*time.Second)
	if got := object(t, s, assets, "logo.txt"); got != "fourth" {
		t.Fatalf("stored %q, not the last", got)
	}
}

// TestJobEnds starts another deletion when Cloudflare ended the first one badly, and says so in the user's language.
func TestJobEnds(t *testing.T) {
	s := cftest.Demo()
	made := 0
	const jobs = "/accounts/{account}/r2/buckets/{bucket}/jobs"
	s.Handle("POST "+jobs, func(*cftest.Request) cftest.Response {
		made++
		return cftest.Result(map[string]any{"id": "job-" + string(rune('0'+made)), "status": "ENQUEUED"})
	})
	s.Handle("GET "+jobs+"/{job}", func(r *cftest.Request) cftest.Response {
		status := "COMPLETED"
		if r.PathValue("job") == "job-1" {
			status = "FAILED"
		}
		return cftest.Result(map[string]any{"id": r.PathValue("job"), "status": status})
	})
	c := r2.NewClient(s.Session())
	if j, err := c.WaitJob(t.Context(), account, assets, "job-1", nil); !errors.Is(err, r2.ErrJobEnded) || j.Status != "FAILED" {
		t.Fatalf("WaitJob = %+v, %v", j, err)
	}
	app := start(t, s, 900, func(e *core.Environment) { e.Locale = "zh-Hans" })
	app.WaitFor("id:bucket-acme-assets", 5*time.Second)
	app.Press("id:bucket-acme-assets")
	app.WaitFor("id:object-tmp/", 5*time.Second)
	app.Press("id:object-tmp/")
	app.WaitFor("id:object-tmp/été/", 5*time.Second)
	app.Press("label:更多")
	app.Press("id:delete-folder")
	app.Type("id:confirm-name", "tmp")
	app.Press("id:confirm-action")
	app.WaitFor("id:transfer-error", 5*time.Second)
	if got := app.Find("id:transfer-error").Text; got != "Cloudflare 在删除完成之前结束了任务。" {
		t.Fatalf("the failure says %q", got)
	}
	app.Press("id:transfer-retry")
	app.WaitForGone("id:transfers", 5*time.Second)
	if made != 2 {
		t.Fatalf("%d jobs", made)
	}
}

// TestViewGoes removes a picker's copies when the view goes, of the files on their way too.
func TestViewGoes(t *testing.T) {
	s := cftest.Demo()
	var shows *core.Signal[bool]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		shows = core.NewSignal(cx, true)
		return core.Show{When: shows.Get, Then: func(*core.Scope) core.Node { return r2.View{Session: s.Session(), AccountID: account} }}
	}, nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomTablet, Locale: "en-US"}))
	app.WaitFor("id:bucket-acme-assets", 5*time.Second)
	app.Press("id:bucket-acme-assets")
	app.WaitFor("id:object-index.html", 5*time.Second)
	body := &blocked{stop: make(chan struct{})}
	opened := make(chan struct{}, 5)
	var paths []string
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		var files []core.File
		for i := range 5 {
			name := "film" + string(rune('0'+i)) + ".mov"
			path := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(path, []byte("film"), 0o644); err != nil {
				t.Fatal(err)
			}
			paths = append(paths, path)
			files = append(files, core.File{Name: name, Path: path, Size: 4, Temporary: true, Opener: func() (io.ReadCloser, error) { opened <- struct{}{}; return body, nil }})
		}
		return files
	}
	app.Press("id:upload")
	app.WaitUntil(5*time.Second, func() bool { return len(opened) == 3 })
	app.Post(func() { shows.Set(false) })
	app.WaitForGone("id:transfers", 5*time.Second)
	left := func() int {
		n := 0
		for _, p := range paths {
			if _, err := os.Stat(p); err == nil {
				n++
			}
		}
		return n
	}
	if n := left(); n != 3 {
		t.Fatalf("%d copies are left while 3 are read", n)
	}
	close(body.stop)
	for end := time.Now().Add(5 * time.Second); left() > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d copies stay behind", left())
		}
	}
}

// TestRulesChangedMeanwhile asks before saving over rules that another program added since the page opened.
func TestRuleOnDay(t *testing.T) {
	s := cftest.Demo()
	rules := `[{"id": "sale", "enabled": true, "conditions": {"prefix": "sale/"}, "deleteObjectsTransition": {"condition": {"type": "Date", "date": "2027-01-31T00:00:00Z"}}}]`
	if err := r2.NewClient(s.Session()).SetLifecycle(t.Context(), account, assets, rules); err != nil {
		t.Fatal(err)
	}
	app := openAssets(t, s, 900)
	app.Press("id:settings")
	app.WaitFor("text:Jan 31, 2027", 5*time.Second)
}

func TestRulesChangedMeanwhile(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	app.Press("id:settings")
	app.WaitFor("text:Expire temporary files", 5*time.Second)
	app.ScrollIntoView("id:edit-lifecycle")
	app.Press("id:edit-lifecycle")
	app.WaitFor("id:rules-json", 5*time.Second)
	c := r2.NewClient(s.Session())
	if err := c.SetLifecycle(t.Context(), account, assets, `[{"id": "theirs", "enabled": true, "conditions": {"prefix": "logs/"}}]`); err != nil {
		t.Fatal(err)
	}
	app.Press("id:add-rule")
	app.Press("id:save-rules")
	app.WaitFor("text:Replace newer rules?", 5*time.Second)
	if now, err := c.Lifecycle(t.Context(), account, assets); err != nil || len(now.Rules) != 1 {
		t.Fatalf("the rules are %+v, %v", now, err)
	}
	app.Press("id:confirm-action")
	app.WaitForGone("id:rules-json", 2*time.Second)
	if now, err := c.Lifecycle(t.Context(), account, assets); err != nil || len(now.Rules) != 3 {
		t.Fatalf("the rules are %+v, %v", now, err)
	}
}

// lost answers a POST as a gateway does when Cloudflare's own answer never comes, after next did the work.
type lost struct {
	next http.RoundTripper
}

func (l lost) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := l.next.RoundTrip(r)
	if err != nil || r.Method != http.MethodPost {
		return resp, err
	}
	return &http.Response{Status: "502 Bad Gateway", StatusCode: http.StatusBadGateway, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
}

// TestCreateLosesAnswer shows a bucket that was made although the answer was lost.
func TestCreateLosesAnswer(t *testing.T) {
	signed := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: lost{cftest.Demo()}}})
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return r2.View{Session: signed, AccountID: account} },
		nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:bucket-acme-assets", 5*time.Second)
	app.Press("id:add")
	app.Type("id:bucket-name", "fresh-bucket")
	app.Press("id:bucket-form-submit")
	app.WaitFor("id:bucket-form-error", 5*time.Second)
	app.Press("id:bucket-form-cancel")
	app.WaitFor("id:bucket-fresh-bucket", 5*time.Second)
}

// stalled holds back what is sent to be stored until it is opened.
type stalled struct {
	next http.RoundTripper
	open chan struct{}
}

func (h stalled) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPut {
		<-h.open
	}
	return h.next.RoundTrip(r)
}

// TestManyFiles builds the rows of the transfers that show, however many files are on their way.
func TestManyFiles(t *testing.T) {
	h := stalled{cftest.Demo(), make(chan struct{})}
	s := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: h}})
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return r2.View{Session: s, AccountID: account} }, nsgotest.Size(900, 700),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:bucket-acme-assets", 5*time.Second)
	app.Press("id:bucket-acme-assets")
	app.WaitFor("id:object-index.html", 5*time.Second)
	files := map[string]string{}
	for i := range 400 {
		files[fmt.Sprintf("photo-%03d.jpg", i)] = "x"
	}
	pick(t, app, files)
	app.Press("id:upload")
	app.WaitFor("id:transfers", 5*time.Second)
	built := len(app.QueryMounted("id:transfer-stop"))
	close(h.open)
	if built == 0 || built > 40 {
		t.Errorf("%d rows are built", built)
	}
	app.WaitForGone("id:transfers", time.Minute)
	if !app.Exists("id:object-index.html") {
		t.Error("the list is gone")
	}
}

// TestDownloadPages downloads a web page and JSON as they are, also where they look like an answer of the API's.
func TestDownloadPages(t *testing.T) {
	c := r2.NewClient(cftest.Demo().Session())
	for name, want := range map[string]string{"page.html": "<!doctype html><title>Acme</title>", "answer.json": `{"success":false,"errors":[]}`, "empty.json": ""} {
		if _, err := c.Upload(t.Context(), account, assets, r2.Upload{Key: name, Body: strings.NewReader(want), Size: int64(len(want))}); err != nil {
			t.Fatal(err)
		}
		d, err := c.Download(t.Context(), account, assets, name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		got, err := io.ReadAll(d.Body)
		_ = d.Body.Close()
		if err != nil || string(got) != want {
			t.Errorf("%s: downloaded %q, %v", name, got, err)
		}
	}
}
