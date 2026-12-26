package workers_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
)

func TestPreviews(t *testing.T) {
	c := workers.NewClient(cftest.Demo().Session())
	list, err := c.Previews(t.Context(), account, "acme-api")
	if err != nil || len(list) != 3 || list[0].Name != "feature/orders-by-cursor" || !slices.Equal(list[0].URLs, []string{"https://feature-orders-by-cursor-acme-api.acme-labs.workers.dev"}) || !list[2].Deployed.IsZero() {
		t.Fatalf("Previews = %+v, %v", list, err)
	}
	deployments, err := c.PreviewDeployments(t.Context(), account, "acme-api", list[0].ID)
	if err != nil || len(deployments) != 4 || deployments[0].Number != 4 || len(deployments[0].URLs) != 1 || deployments[0].Author == "" {
		t.Errorf("PreviewDeployments = %+v, %v", deployments, err)
	}
	for range 2 {
		if err := c.DeletePreview(t.Context(), account, "acme-api", list[0].ID); err != nil {
			t.Errorf("DeletePreview = %v", err)
		}
	}
	if list, err := c.Previews(t.Context(), account, "auth"); err != nil || len(list) != 0 {
		t.Errorf("a script without previews has %+v, %v", list, err)
	}
}

// openPreviews opens the previews of acme-api.
func openPreviews(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	app := start(t, s, width)
	open(t, app, "acme-api", "overview")
	app.Press("id:more")
	app.WaitFor("id:previews", wait)
	app.Press("id:previews")
	return app
}

func TestPreviewsView(t *testing.T) {
	app := openPreviews(t, cftest.Demo(), 900)
	app.WaitFor("text:upgrade_runtime", wait)
	app.Press("text:feature/orders-by-cursor")
	app.WaitFor("id:preview-deployment-4", wait)
	app.Press("id:preview-url-1 >> id:visit")
	if !slices.Contains(app.OpenedURLs, "https://feature-orders-by-cursor-acme-api.acme-labs.workers.dev") {
		t.Errorf("opened %v", app.OpenedURLs)
	}
	app.Press("id:preview-deployment-4 >> id:visit")
	if last := app.OpenedURLs[len(app.OpenedURLs)-1]; strings.Contains(last, "orders-by-cursor") || !strings.HasSuffix(last, "-acme-api.acme-labs.workers.dev") {
		t.Errorf("the deployment opened %s", last)
	}
	app.Press("id:preview-page >> id:more")
	app.WaitFor("id:delete-preview", wait)
	app.Press("id:delete-preview")
	app.WaitFor("id:confirm-name", wait)
	if app.Enabled("id:confirm-action") {
		t.Error("a preview goes without its name")
	}
	app.Type("id:confirm-name", "feature/orders-by-cursor")
	app.Press("id:confirm-action")
	app.WaitForGone("id:preview-page", wait)
	app.WaitForGone("text:feature/orders-by-cursor", wait)
	app.WaitFor("text:fix/burst-limit", wait)
	app.Press("text:upgrade_runtime")
	app.WaitFor("id:no-preview-deployments", wait)
}

func TestPreviewsRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/workers/workers/{script}/previews", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := openPreviews(t, s, 900)
	app.WaitFor("id:failure", wait)
	s.Handle("GET /accounts/{account}/workers/workers/{script}/previews", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	app.Press("id:retry")
	app.WaitFor("id:no-previews", wait)
}

func TestPreviewsPhone(t *testing.T) {
	app := openPreviews(t, cftest.Demo(), 360)
	app.WaitFor("text:feature/orders-by-cursor", wait)
	app.Press("text:feature/orders-by-cursor")
	app.WaitFor("id:preview-deployment-4", wait)
	for _, id := range []string{"id:preview-url-1", "id:preview-deployment-4", "id:preview-deployment-4 >> id:visit"} {
		if f := app.Find(id).WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
			t.Errorf("%s spans %v", id, f)
		}
	}
	if label := app.Find("id:preview-url-1 >> id:visit").Props.Label; !strings.HasPrefix(label, "Open feature-orders") {
		t.Errorf("the button is called %q", label)
	}
}

// TestLookPreviews saves how the previews look; only a run on a platform draws.
func TestLookPreviews(t *testing.T) {
	for name, width := range map[string]core.Points{"": 960, "-phone": 390} {
		app := openPreviews(t, cftest.Demo(), width)
		app.WaitFor("text:upgrade_runtime", wait)
		app.Advance(time.Second)
		app.Screenshot("previews" + name)
		app.Press("text:feature/orders-by-cursor")
		app.WaitFor("id:preview-deployment-4", wait)
		app.Advance(time.Second)
		app.Screenshot("preview" + name)
	}
}
