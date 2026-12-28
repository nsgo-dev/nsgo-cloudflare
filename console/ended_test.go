package console_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
)

// follow starts service on s in a console that hears of ends while watching holds, and returns them with what the window is doing.
func follow(t *testing.T, s *faulty.Server, service string, watching bool) (app *nsgotest.App, told *[]console.Ended, be func(core.Lifecycle)) {
	t.Helper()
	told = new([]console.Ended)
	env := core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}
	app = nsgotest.Start(t, func(*core.Scope) core.Node {
		return console.View{Session: s.Session(), Services: chosen(service), OnEnded: func(e console.Ended) { *told = append(*told, e) }, Watching: func() bool { return watching }}
	}, nsgotest.Size(1100, 800), nsgotest.Environment(env))
	return app, told, func(l core.Lifecycle) {
		env.Lifecycle = l
		app.SetEnvironment(env)
	}
}

// ends waits, as time goes by, for the one end that is told.
func ends(t *testing.T, app *nsgotest.App, told *[]console.Ended, service, title string, failed bool) {
	t.Helper()
	app.WaitUntil(wait, func() bool {
		app.Advance(3 * time.Second)
		return len(*told) > 0
	})
	e := (*told)[0]
	if e.Service != service || e.Account != cftest.AccountID || e.Title != title || e.Failed != failed || e.ID == "" {
		t.Errorf("told of %+v", e)
	}
	for _, o := range (*told)[1:] {
		if o.ID != e.ID {
			t.Errorf("told of %+v too", o)
		}
	}
}

// TestBuildEnds hears of the end of a build in the list that shows.
func TestBuildEnds(t *testing.T) {
	app, told, _ := follow(t, faulty.New(cftest.Demo()), "workers", true)
	walk(app, "id:script-acme-api", "id:tab-builds")
	app.WaitFor("text:Page orders by cursor", wait)
	ends(t, app, told, "workers", "Build of acme-api finished", false)
}

// TestDeploymentEnds hears of a deployment that fails, and nothing of one that was given up.
func TestDeploymentEnds(t *testing.T) {
	for state, title := range map[string]string{"failure": "Deployment of acme-docs failed", "canceled": ""} {
		t.Run(state, func(t *testing.T) {
			s := faulty.New(cftest.Demo())
			var over atomic.Bool
			s.Handle("GET /accounts/{account}/pages/projects/{project}/deployments", func(r *cftest.Request) cftest.Response {
				stage := map[string]any{"name": "build", "status": "active", "started_on": nil, "ended_on": nil}
				if over.Load() {
					stage["status"] = state
				}
				return cftest.Page(r, []any{map[string]any{"id": "d1", "short_id": "abcdef01", "latest_stage": stage, "stages": []any{stage}}})
			})
			app, told, _ := follow(t, s, "pages", true)
			walk(app, "id:project-acme-docs")
			app.WaitFor("id:deployment-d1", wait)
			over.Store(true)
			if title != "" {
				ends(t, app, told, "pages", title, true)
				return
			}
			app.WaitUntil(wait, func() bool {
				app.Advance(3 * time.Second)
				return app.Exists("text:Canceled")
			})
			if len(*told) != 0 {
				t.Errorf("told of %+v", *told)
			}
		})
	}
}

// TestTunnelEnds hears of a tunnel that goes down while the user is elsewhere, and asks for the tunnels then alone, and only when it is to hear.
func TestTunnelEnds(t *testing.T) {
	headless(t)
	for _, watching := range []bool{true, false} {
		s := faulty.New(cftest.Demo())
		list := faulty.At(http.MethodGet, "/cfd_tunnel")
		app, told, be := follow(t, s, "tunnels", watching)
		app.WaitFor("text:home-lab", wait)
		down := s.Fail(list, faulty.Rewritten(func(answer map[string]any) {
			for _, one := range answer["result"].([]any) {
				if one := one.(map[string]any); one["name"] == "home-lab" {
					one["status"] = "down"
				}
			}
		}))
		app.Advance(10 * time.Minute)
		if down.Hits() != 0 || len(*told) != 0 {
			t.Fatalf("the tunnels are asked for %d times while the user looks", down.Hits())
		}
		be(core.LifecycleInactive)
		if !watching {
			app.Advance(10 * time.Minute)
			if down.Hits() != 0 {
				t.Error("the tunnels are asked for though nobody is to hear")
			}
			continue
		}
		app.Advance(time.Minute)
		ends(t, app, told, "tunnels", "Tunnel home-lab is down", true)
		if n := len(*told); n != 1 {
			t.Errorf("told %d times of one tunnel", n)
		}
	}
}

// TestUploadEnds hears of a picture that is stored, by its name alone: the rest of its address may be a signature.
func TestUploadEnds(t *testing.T) {
	app, told, _ := follow(t, faulty.New(cftest.Demo()), "images", true)
	walk(app, "id:add", "id:from-address", "id:upload-address <- https://example.com/photos/cat.jpg?signature=1f0c", "id:upload-form-submit")
	ends(t, app, told, "images", "Upload of cat.jpg finished", false)
}

// TestVideoEnds hears of a video that Cloudflare took, and that it is encoded, on the page that waits for it.
func TestVideoEnds(t *testing.T) {
	app, told, _ := follow(t, faulty.New(cftest.Demo()), "stream", true)
	walk(app, "id:add", "id:from-address", "id:upload-address <- https://example.com/cat.mp4?signature=1f0c", "id:upload-name <- Cat", "id:upload-form-submit")
	ends(t, app, told, "stream", "Upload of Cat finished", false)
	*told = nil
	walk(app, "id:video >> label:/^Cat/")
	ends(t, app, told, "stream", "Encoding of Cat finished", false)
}

// TestCrawlEnds hears of the end of a crawl on its page, and in the view that the user left for another app, and nothing of one that was cancelled.
func TestCrawlEnds(t *testing.T) {
	headless(t)
	begin := func(t *testing.T) (app *nsgotest.App, told *[]console.Ended, be func(core.Lifecycle)) {
		app, told, be = follow(t, faulty.New(cftest.Demo()), "browser", true)
		walk(app, "id:tab-crawls", "id:add", "id:crawl-address <- https://shop.example.com", "id:crawl-form-submit")
		app.WaitFor("id:about", wait)
		return app, told, be
	}
	app, told, _ := begin(t)
	ends(t, app, told, "browser", "Crawl of shop.example.com finished", false)

	app, told, be := begin(t)
	app.Back()
	app.WaitForGone("id:crawl-page", wait)
	be(core.LifecycleInactive)
	ends(t, app, told, "browser", "Crawl of shop.example.com finished", false)

	app, told, _ = begin(t)
	walk(app, "id:crawl-page >> id:more", "id:cancel", "id:confirm-action")
	app.WaitFor("id:crawl-page >> text:Cancelled >> nth=0", wait)
	app.Advance(time.Minute)
	if len(*told) != 0 {
		t.Errorf("told of %+v", *told)
	}
}

// TestScanEnds hears of the end of a scan that was waited for, and of a page that did not open.
func TestScanEnds(t *testing.T) {
	for host, title := range map[string]string{"partner.example.net": "Scan of partner.example.net finished", "gone.invalid": "Scan of gone.invalid failed"} {
		app, told, _ := follow(t, faulty.New(cftest.Demo()), "urlscanner", true)
		walk(app, "id:scan >> label:/^https:..shop.example.com/")
		app.WaitFor("id:submitted", wait)
		app.Back()
		walk(app, "id:add", "id:scan-address <- https://"+host, "id:scan-form-submit")
		app.WaitFor("id:scanning", wait)
		if len(*told) != 0 {
			t.Errorf("told of %+v, which nobody waited for", *told)
		}
		ends(t, app, told, "urlscanner", title, host == "gone.invalid")
	}
}

// TestFilesEnd hears of an upload to a bucket, one that fails and one that does not, and of an export.
func TestFilesEnd(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app, told, _ := follow(t, s, "r2", true)
	path := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(path, []byte("report"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Name: "report.txt", Path: path, Size: 6}} }
	walk(app, "id:bucket-acme-assets")
	app.WaitFor("id:object-index.html", wait)
	refused := s.Fail(func(r *http.Request) bool { return r.Method == http.MethodPut }, faulty.Refused(http.StatusForbidden, 10042, "The object is locked."))
	walk(app, "id:upload")
	ends(t, app, told, "r2", "Upload of acme-assets failed", true)
	if !strings.Contains((*told)[0].Detail, "The object is locked.") {
		t.Errorf("it does not say why: %q", (*told)[0].Detail)
	}
	*told = nil
	refused.Stop()
	walk(app, "id:upload")
	ends(t, app, told, "r2", "Upload of acme-assets finished", false)

	app, told, _ = follow(t, s, "audit", true)
	walk(app, "id:export", "id:export-csv")
	app.WaitUntil(wait, func() bool { return len(*told) > 0 })
	if e := (*told)[0]; !strings.HasPrefix(e.Title, "Export of audit-") || !strings.HasSuffix(e.Title, ".csv finished") {
		t.Errorf("told of %+v", e)
	}
}
