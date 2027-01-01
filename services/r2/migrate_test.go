package r2_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const slurper = " /accounts/{account}/slurper/"

var (
	fullID     = strings.Repeat("0a", 16)
	fullSecret = strings.Repeat("1b", 32)
	written    = r2.S3Key{ID: fullID, Secret: fullSecret}
)

const googleKey = `{"type": "service_account", "client_email": "copy@acme.iam.gserviceaccount.com", "private_key": "made-up"}`

// TestSippyBodies sends each store as the reference has it.
func TestSippyBodies(t *testing.T) {
	s := cftest.New()
	var body map[string]any
	var jurisdiction string
	s.Handle("PUT /accounts/{account}/r2/buckets/{bucket}/sippy", func(r *cftest.Request) cftest.Response {
		body, jurisdiction = nil, r.Header.Get("cf-r2-jurisdiction")
		r.Decode(&body)
		return cftest.Result(map[string]any{"enabled": true})
	})
	google, err := r2.ServiceAccount(googleKey)
	if err != nil {
		t.Fatal(err)
	}
	pair := r2.SourceKey{S3Key: r2.S3Key{ID: "id", Secret: "key"}}
	c := r2.NewClient(s.Session())
	for _, one := range []struct {
		from r2.Source
		key  r2.SourceKey
		want map[string]any
	}{
		{r2.Source{Provider: r2.AWS, Bucket: "old", Region: "us-east-1"}, pair, map[string]any{"provider": "aws", "bucket": "old", "region": "us-east-1", "accessKeyId": "id", "secretAccessKey": "key"}},
		{r2.Source{Provider: r2.GCS, Bucket: "old"}, google, map[string]any{"provider": "gcs", "bucket": "old", "clientEmail": "copy@acme.iam.gserviceaccount.com", "privateKey": "made-up"}},
		{r2.Source{Provider: r2.S3, Endpoint: "https://old.s3.example.com"}, pair, map[string]any{"provider": "s3", "bucketUrl": "https://old.s3.example.com", "accessKeyId": "id", "secretAccessKey": "key"}},
		{r2.Source{Provider: r2.Azure, Bucket: "old"}, r2.SourceKey{Account: "acme", AccountKey: "key"}, map[string]any{"provider": "azure", "container": "old", "accountName": "acme", "accountKey": "key"}},
	} {
		if err := c.TurnOnSippy(t.Context(), cftest.AccountID, r2.Ref{Name: "new", Jurisdiction: "eu"}, one.from, one.key, written); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(body["source"], any(one.want)) || !reflect.DeepEqual(body["destination"], any(map[string]any{"provider": "r2", "accessKeyId": fullID, "secretAccessKey": fullSecret})) || jurisdiction != "eu" {
			t.Errorf("%s is sent as %v for %q", one.from.Provider, body, jurisdiction)
		}
	}
}

func TestSippy(t *testing.T) {
	c, ctx := r2.NewClient(cftest.Demo().Session()), t.Context()
	backups := r2.Ref{Name: "acme-backups"}
	if got, err := c.Sippy(ctx, cftest.AccountID, backups); err != nil || got != (r2.Sippy{On: true, Source: r2.Source{Provider: r2.AWS, Bucket: "acme-nightly", Region: "us-east-1"}}) {
		t.Errorf("Sippy = %+v, %v", got, err)
	}
	if got, err := c.Sippy(ctx, cftest.AccountID, r2.Ref{Name: "staging"}); err != nil || got.On {
		t.Errorf("Sippy of a bucket without = %+v, %v", got, err)
	}
	if _, err := c.Sippy(ctx, cftest.AccountID, r2.Ref{Name: "none"}); session.KindOf(err) != session.KindNotFound {
		t.Errorf("Sippy of no bucket: %v", err)
	}
	if err := c.TurnOffSippy(ctx, cftest.AccountID, backups); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Sippy(ctx, cftest.AccountID, backups); err != nil || got.On {
		t.Errorf("turned off it is %+v, %v", got, err)
	}
}

// TestMigrate copies between two buckets, and stops, goes on and ends.
func TestMigrate(t *testing.T) {
	s := cftest.Demo()
	c, ctx := r2.NewClient(s.Session()), t.Context()
	list, err := c.Migrations(ctx, cftest.AccountID)
	if err != nil || len(list) != 3 || list[0].From != (r2.Source{Provider: r2.AWS, Bucket: "acme-media-archive", Prefix: "video/"}) || list[2].From.Provider != r2.S3 || list[0].Into != (r2.Ref{Name: "acme-assets"}) || !list[0].Finished.IsZero() || list[1].Finished.IsZero() {
		t.Fatalf("Migrations = %+v, %v", list, err)
	}
	if p, err := c.Progress(ctx, cftest.AccountID, list[0].ID); err != nil || p != (r2.Progress{Status: r2.MigrationRunning, Objects: 48_210, Copied: 31_977, Skipped: 212, Failed: 4}) {
		t.Errorf("Progress = %+v, %v", p, err)
	}
	m := r2.Migration{From: r2.Source{Provider: r2.R2, Bucket: "acme-customer-records", Jurisdiction: "eu", Prefix: "2026/"}, Into: r2.Ref{Name: "staging"}, Overwrite: true}
	pair := r2.SourceKey{S3Key: written}
	id, err := c.Migrate(ctx, cftest.AccountID, m, pair, written)
	if err != nil || id == "" {
		t.Fatalf("Migrate = %q, %v", id, err)
	}
	made, err := c.Migration(ctx, cftest.AccountID, id)
	if err != nil || made.From != m.From || made.Into != m.Into || !made.Overwrite || made.Status != r2.MigrationRunning {
		t.Errorf("Migration = %+v, %v", made, err)
	}
	for _, step := range []struct {
		do   func() error
		want string
	}{
		{func() error { return c.PauseMigration(ctx, cftest.AccountID, id) }, r2.MigrationPaused},
		{func() error { return c.ResumeMigration(ctx, cftest.AccountID, id) }, r2.MigrationRunning},
		{func() error { return c.AbortMigration(ctx, cftest.AccountID, id) }, r2.MigrationAborted},
	} {
		if err := step.do(); err != nil {
			t.Fatal(err)
		}
		if now, err := c.Migration(ctx, cftest.AccountID, id); err != nil || now.Status != step.want {
			t.Errorf("it is %q, not %q: %v", now.Status, step.want, err)
		}
	}
	if err := c.ResumeMigration(ctx, cftest.AccountID, id); err == nil {
		t.Error("an aborted migration goes on")
	}

	// Nothing starts with a key that does not work.
	before := sent(s, "POST ")
	if _, err := c.Migrate(ctx, cftest.AccountID, m, r2.SourceKey{S3Key: r2.S3Key{ID: "id", Secret: "wrong"}}, written); !errors.Is(err, r2.ErrSource) {
		t.Errorf("a source that cannot be read: %v", err)
	}
	if _, err := c.Migrate(ctx, cftest.AccountID, m, pair, r2.S3Key{ID: "id", Secret: "wrong"}); !errors.Is(err, r2.ErrTarget) {
		t.Errorf("a bucket that cannot be written: %v", err)
	}
	if n := sent(s, "POST "); n != before {
		t.Errorf("%d migrations started", n-before)
	}
}

// TestMigrationPages reads every migration, also from a server that gives fewer at a time than asked, or pays no heed to offset.
func TestMigrationPages(t *testing.T) {
	s := cftest.New()
	var all []map[string]any
	for i := range 120 {
		all = append(all, map[string]any{"id": fmt.Sprint(i), "status": "completed", "source": nil, "target": nil})
	}
	heed, most := true, 100
	s.Handle("GET"+slurper+"jobs", func(r *cftest.Request) cftest.Response {
		var limit, offset int
		_, _ = fmt.Sscan(r.URL.Query().Get("limit"), &limit)
		if heed {
			_, _ = fmt.Sscan(r.URL.Query().Get("offset"), &offset)
		}
		return cftest.Result(all[min(offset, len(all)):min(offset+min(limit, most), len(all))])
	})
	c := r2.NewClient(s.Session())
	for _, most = range []int{100, 20} {
		if list, err := c.Migrations(t.Context(), cftest.AccountID); err != nil || len(list) != 120 {
			t.Errorf("%d migrations, %v", len(list), err)
		}
	}
	heed, most = false, 100
	if list, err := c.Migrations(t.Context(), cftest.AccountID); err != nil || len(list) != 50 {
		t.Errorf("%d migrations, %v", len(list), err)
	}
}

func TestServiceAccount(t *testing.T) {
	for _, text := range []string{"", "{}", "null", "[]", `{"client_email": "a@example.com"}`} {
		if _, err := r2.ServiceAccount(text); !errors.Is(err, r2.ErrServiceAccount) {
			t.Errorf("ServiceAccount(%s): %v", text, err)
		}
	}
}

// TestSourceKeyHidden prints a key without what it holds.
func TestSourceKeyHidden(t *testing.T) {
	k := r2.SourceKey{S3Key: r2.S3Key{ID: "ident", Secret: "s3cret"}, PrivateKey: "s3cret", AccountKey: "s3cret"}
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		if said := fmt.Sprintf(format, k); strings.Contains(said, "s3cret") {
			t.Errorf("%s says %s", format, said)
		}
	}
}

// openSettings shows the settings of a bucket of the demo's.
func openSettings(t *testing.T, s *cftest.Server, bucket string, width core.Points) *nsgotest.App {
	t.Helper()
	app := start(t, s, width)
	app.WaitFor("id:bucket-"+bucket, 5*time.Second)
	app.Press("id:bucket-" + bucket)
	app.WaitFor("id:settings", 5*time.Second)
	app.Press("id:settings")
	app.WaitFor("id:sippy", 5*time.Second)
	return app
}

// TestSippySettings turns Sippy on from a bucket at Google, whose key comes from a file, and off again.
func TestSippySettings(t *testing.T) {
	for _, width := range []core.Points{900, 360} {
		s := cftest.Demo()
		app := openSettings(t, s, "acme-assets", width)
		app.WaitFor("id:sippy-on", 5*time.Second)
		app.ScrollIntoView("id:sippy-on")
		app.Press("id:sippy-on")
		app.WaitFor("id:sippy-form", 5*time.Second)
		app.Find("id:sippy-form-submit >> text:Turn on")
		app.Press("id:from-provider")
		app.WaitFor("id:provider-gcs", 5*time.Second)
		if app.Exists("id:provider-r2") {
			t.Error("Sippy is offered to copy from R2")
		}
		app.Press("id:provider-gcs")
		app.WaitFor("id:from-service-account", 5*time.Second)
		app.Type("id:from-bucket", "acme-old")
		app.Type("id:from-service-account", "{")
		app.WaitFor("text:/JSON file Google Cloud/", 5*time.Second)
		path := filepath.Join(t.TempDir(), "key.json")
		if err := os.WriteFile(path, []byte(googleKey), 0o600); err != nil {
			t.Fatal(err)
		}
		app.PickFiles = func(nsgotest.FilePick) []core.File {
			return []core.File{{Name: "key.json", Path: path, Size: int64(len(googleKey))}}
		}
		app.Press("id:from-service-account-file")
		app.WaitForGone("text:/JSON file Google Cloud/", 5*time.Second)
		app.Type("id:target-key-id", fullID)
		app.Type("id:target-secret", "short")
		if app.Enabled("id:sippy-form-submit") {
			t.Error("a key too short is taken")
		}
		app.Clear("id:target-secret")
		app.Type("id:target-secret", fullSecret)
		for _, id := range []string{"id:from-bucket", "id:from-service-account", "id:target-secret", "id:sippy-form-submit"} {
			if b := app.Find(id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > width {
				t.Errorf("%s at %v is outside a window of %v", id, b, width)
			}
		}
		app.Press("id:sippy-form-submit")
		app.WaitForGone("id:sippy-form", 5*time.Second)
		app.WaitFor("id:source-provider >> text:Google Cloud Storage", 5*time.Second)
		app.ScrollIntoView("id:sippy-change")
		app.Press("id:sippy-change")
		app.WaitFor("id:from-service-account", 5*time.Second)
		if app.Find("id:from-service-account").Text != "" || app.Find("id:from-bucket").Text != "acme-old" {
			t.Error("the form does not start with the source alone")
		}
		app.Find("id:sippy-form-submit >> text:Save")
		app.Press("id:sippy-form-cancel")
		app.WaitForGone("id:sippy-form", 5*time.Second)
		app.ScrollIntoView("id:sippy-off")
		app.Press("id:sippy-off")
		app.WaitFor("id:confirm-action", 5*time.Second)
		app.Press("id:confirm-action")
		app.WaitFor("id:sippy-on", 5*time.Second)
	}
}

// TestSippyRefused says what Cloudflare says of a source, and keeps the form.
func TestSippyRefused(t *testing.T) {
	app := openSettings(t, cftest.Demo(), "acme-backups", 900)
	app.WaitFor("id:source-region >> text:us-east-1", 5*time.Second)
	app.ScrollIntoView("id:sippy-change")
	app.Press("id:sippy-change")
	app.WaitFor("id:sippy-form", 5*time.Second)
	app.Type("id:from-key-id", "id")
	app.Type("id:from-secret", "wrong")
	app.Type("id:target-key-id", fullID)
	app.Type("id:target-secret", fullSecret)
	app.Press("id:sippy-form-submit")
	app.WaitFor("text:/Cannot access the source/", 5*time.Second)
	if app.Find("id:from-bucket").Text != "acme-nightly" {
		t.Error("the form lost the source")
	}
	app.Press("id:sippy-form-cancel")
	app.WaitFor("id:confirm-action", 5*time.Second)
	if !app.Exists("id:sippy-form") {
		t.Error("the form closes with the keys that were typed, and does not ask")
	}
	app.Press("id:confirm-action")
	app.WaitForGone("id:sippy-form", 5*time.Second)
}

// migrations shows the list of migrations.
func migrations(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	app := start(t, s, width)
	app.WaitFor("id:bucket-acme-assets", 5*time.Second)
	app.Press("id:more")
	app.WaitFor("id:migrations", 5*time.Second)
	app.Press("id:migrations")
	app.WaitFor("id:migration >> text:acme-exports", 5*time.Second)
	return app
}

// TestMigrationForm starts a migration from a store like S3, first with a key that does not work.
func TestMigrationForm(t *testing.T) {
	for _, width := range []core.Points{900, 360} {
		s := cftest.Demo()
		app := migrations(t, s, width)
		app.Press("label:New migration")
		app.WaitFor("id:migration-form", 5*time.Second)
		app.Press("id:from-provider")
		app.WaitFor("id:provider-s3", 5*time.Second)
		if app.Exists("id:provider-azure") {
			t.Error("Super Slurper is offered to copy from Azure")
		}
		app.Press("id:provider-s3")
		app.WaitFor("id:from-endpoint", 5*time.Second)
		app.Type("id:from-endpoint", "http://s3.example.net")
		app.WaitFor("text:/starts with https/", 5*time.Second)
		app.Clear("id:from-endpoint")
		app.Type("id:from-endpoint", "https://s3.example.net")
		app.Type("id:from-bucket", "photos")
		app.Type("id:from-prefix", "2026/")
		app.Type("id:from-key-id", "reader")
		app.Type("id:from-secret", "wrong")
		app.ScrollIntoView("id:target-bucket")
		app.Press("id:target-bucket")
		app.WaitFor("id:target-bucket-staging", 5*time.Second)
		app.Press("id:target-bucket-staging")
		app.Type("id:target-key-id", fullID)
		app.Type("id:target-secret", fullSecret)
		app.Press("id:migration-form-submit")
		app.WaitFor("text:The source cannot be read with this key.", 5*time.Second)
		app.Clear("id:from-secret")
		app.Type("id:from-secret", "right")
		app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:migration-form-submit") })
		app.Press("id:migration-form-submit")
		app.WaitFor("id:migration-page", 5*time.Second)
		app.WaitFor("id:source-prefix >> text:2026/", 5*time.Second)
		app.WaitFor("id:target-bucket >> text:staging", 5*time.Second)
		app.Press("id:migration-page >> label:Back")
		app.WaitForGone("id:migration-page", 5*time.Second)
		app.WaitFor("id:migration >> text:photos/2026/", 5*time.Second)
		app.Press("label:New migration")
		app.WaitFor("id:migration-form", 5*time.Second)
		if app.Find("id:from-secret").Text != "" || app.Find("id:target-key-id").Text != fullID {
			t.Error("the next form has the source's key, or not the bucket's")
		}
	}
}

// TestFollowMigration follows a running migration, pauses it, goes on and ends it.
func TestFollowMigration(t *testing.T) {
	s := cftest.Demo()
	app := migrations(t, s, 900)
	app.Press("id:migration >> text:acme-media-archive/video/")
	app.WaitFor("id:count-copied >> text:31,977", 5*time.Second)
	asked := func() int { return sent(s, "GET ") }
	before := asked()
	app.Advance(6 * time.Second)
	app.WaitUntil(5*time.Second, func() bool { return asked() > before })
	press := func(id string) {
		app.WaitFor("id:migration-page >> id:more", 5*time.Second)
		app.Press("id:migration-page >> id:more")
		app.WaitFor("id:"+id, 5*time.Second)
		app.Press("id:" + id)
	}
	press("pause")
	app.WaitFor("id:migration-status >> text:Paused", 5*time.Second)
	press("resume")
	app.WaitFor("id:migration-status >> text:Running", 5*time.Second)
	press("abort")
	app.WaitFor("id:confirm-action", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("id:migration-status >> text:Aborted", 5*time.Second)
	app.WaitFor("id:finished", 5*time.Second)
	app.Press("id:migration-page >> id:more")
	app.WaitFor("text:/dashboard/", 5*time.Second)
	if app.Exists("id:pause") || app.Exists("id:resume") || app.Exists("id:abort") {
		t.Error("a migration that ended can be changed")
	}
}

// TestMigrationsFail says why the list does not come, and a part of the page likewise.
func TestMigrationsFail(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET"+slurper+"jobs/{job}/progress", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := migrations(t, s, 900)
	app.Press("id:migration >> text:acme-exports")
	app.WaitFor("id:row-failure", 5*time.Second)
	app.Press("id:migration-page >> label:Back")
	app.WaitForGone("id:migration-page", 5*time.Second)
	s.Handle("GET"+slurper+"jobs", func(*cftest.Request) cftest.Response {
		return cftest.Response{Status: http.StatusOK, ContentType: "application/json", Body: json.RawMessage(`{"success": true, "result": null}`)}
	})
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:migrations >> id:refresh") })
	app.Press("id:migrations >> id:refresh")
	app.WaitFor("id:no-migrations", 5*time.Second)
}

// TestLookMigration saves how migrations look; only a run on a platform draws.
func TestLookMigration(t *testing.T) {
	for _, l := range []struct {
		prefix, locale string
		width          core.Points
	}{{"", "en-US", 900}, {"phone-", "en-US", 360}, {"chinese-", "zh-Hans-CN", 900}} {
		app := start(t, cftest.Demo(), l.width, func(e *core.Environment) { e.Locale = l.locale })
		shot := func(name string) {
			app.Advance(time.Second)
			app.Screenshot(l.prefix + name)
		}
		app.WaitFor("id:bucket-acme-assets", 5*time.Second)
		app.Press("id:more")
		app.WaitFor("id:migrations", 5*time.Second)
		app.Press("id:migrations")
		app.WaitFor("id:migration >> text:acme-exports", 5*time.Second)
		shot("migrations")
		app.Press("id:add-migration")
		app.WaitFor("id:migration-form", 5*time.Second)
		shot("migration-form")
		app.Press("id:migration-form-cancel")
		app.WaitForGone("id:migration-form", 5*time.Second)
		app.Press("id:migration >> text:acme-media-archive/video/")
		app.WaitFor("id:count-copied", 5*time.Second)
		shot("migration")
	}
	for _, l := range []struct {
		prefix, locale string
		width          core.Points
	}{{"", "en-US", 900}, {"phone-", "en-US", 360}, {"chinese-", "zh-Hans-CN", 900}} {
		app := start(t, cftest.Demo(), l.width, func(e *core.Environment) { e.Locale = l.locale })
		app.WaitFor("id:bucket-acme-backups", 5*time.Second)
		app.Press("id:bucket-acme-backups")
		app.WaitFor("id:settings", 5*time.Second)
		app.Press("id:settings")
		app.WaitFor("id:sippy-off", 5*time.Second)
		app.ScrollIntoView("id:sippy-off")
		app.Advance(time.Second)
		app.Screenshot(l.prefix + "sippy")
		app.Press("id:sippy-change")
		app.WaitFor("id:sippy-form", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(l.prefix + "sippy-form")
	}
}
