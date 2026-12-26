package d1_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// TestUndelete brings a database back with its rows, under another name where its own is taken, and not after seven days.
func TestUndelete(t *testing.T) {
	c, ctx := d1.NewClient(cftest.Demo().Session()), t.Context()
	users := table(t, c, prod, "users")
	if err := c.Delete(ctx, account, prod); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Create(ctx, account, "acme-prod", d1.Location{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Undelete(ctx, account, prod, ""); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("under a name that is taken: %v", err)
	}
	back, err := c.Undelete(ctx, account, prod, "acme-prod-old")
	if err != nil || back.ID != prod || back.Name != "acme-prod-old" {
		t.Fatalf("Undelete = %+v, %v", back, err)
	}
	if rows, err := c.Rows(ctx, account, prod, users, d1.RowsOptions{Limit: 10}); err != nil || len(rows) != 10 {
		t.Fatalf("%d rows are back, %v", len(rows), err)
	}
	if _, err := c.Undelete(ctx, account, cftest.D1ForgottenID, ""); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("after eight days: %v", err)
	}
	for _, id := range []string{"", "acme-prod", "../" + prod, prod + "/raw"} {
		if _, err := c.Undelete(ctx, account, id, ""); !errors.Is(err, d1.ErrDatabaseID) {
			t.Errorf("Undelete(%q) = %v", id, err)
		}
	}
}

func TestSetReplication(t *testing.T) {
	c, ctx := d1.NewClient(cftest.Demo().Session()), t.Context()
	for _, on := range []bool{true, false} {
		if err := c.SetReplication(ctx, account, prod, on); err != nil {
			t.Fatal(err)
		}
		if got, err := c.Get(ctx, account, prod); err != nil || got.Replicated != on {
			t.Fatalf("Get after %v = %+v, %v", on, got, err)
		}
	}
}

// remove deletes the database whose page shows.
func remove(app *nsgotest.App, name string) {
	app.Press("id:tab-settings")
	app.WaitFor("id:delete", wait)
	app.Press("id:delete")
	app.Type("id:confirm-name", name)
	app.Press("id:confirm-action")
}

// TestUndoDelete takes a deletion back right after it.
func TestUndoDelete(t *testing.T) {
	for _, tt := range []struct {
		width core.Points
		env   core.Environment
		undo  string
		back  string
	}{
		{900, core.Environment{}, "Undo", "Database restored"},
		{360, core.Environment{Locale: "zh-Hans"}, "撤销", "数据库已恢复"},
	} {
		app := start(t, cftest.Demo().Session(), tt.width, tt.env)
		open(t, app, "scratch", "")
		remove(app, "scratch")
		app.WaitFor("text:legacy-import", wait)
		app.WaitForGone("id:database >> text:scratch", wait)
		app.Press("text:" + tt.undo)
		app.WaitFor("text:"+tt.back, wait)
		app.WaitFor("id:database >> text:scratch", wait)
	}
}

// TestUndoTwoDeletions takes two deletions back at once, and still knows the last one when only the first is.
func TestUndoTwoDeletions(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := start(t, s.Session(), 900, core.Environment{})
	open(t, app, "scratch", "")
	remove(app, "scratch")
	app.WaitForGone("id:database >> text:scratch", wait)
	app.WaitFor("text:Undo", wait)
	open(t, app, "legacy-import", "")
	remove(app, "legacy-import")
	app.WaitForGone("id:database >> text:legacy-import", wait)
	app.WaitUntil(wait, func() bool { return len(app.Query("text:Undo")) == 2 })

	answer := make(chan struct{})
	first := s.FailNext(faulty.At(http.MethodPost, "/undelete"), func(_ *http.Request, ask func() (*http.Response, error)) (*http.Response, error) {
		<-answer
		return ask()
	})
	app.Press("text:Undo >> nth=0")
	app.WaitUntil(wait, func() bool { return first.Hits() == 1 && len(app.Query("text:Undo")) == 1 })
	app.Press("text:Undo")
	app.WaitUntil(wait, func() bool {
		return len(app.Query("id:database >> text:scratch"))+len(app.Query("id:database >> text:legacy-import")) == 1
	})
	close(answer)
	app.WaitFor("id:database >> text:scratch", wait)
	app.WaitFor("id:database >> text:legacy-import", wait)
}

// TestLastDeletedStays starts the form with the database deleted last, also after an earlier one was restored.
func TestLastDeletedStays(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	open(t, app, "legacy-import", "")
	remove(app, "legacy-import")
	app.WaitForGone("id:database >> text:legacy-import", wait)
	open(t, app, "scratch", "")
	remove(app, "scratch")
	app.WaitForGone("id:database >> text:scratch", wait)
	for i, id := range []string{cftest.D1LegacyID, "5b06c8d1-2e7a-4d3b-8f94-6c1a0e9b7d52"} {
		app.Press("id:menu")
		app.WaitFor("id:undelete", wait)
		app.Press("id:undelete")
		app.WaitFor("id:undelete-form", wait)
		if got := app.Find("id:undelete-id").Text; got != "5b06c8d1-2e7a-4d3b-8f94-6c1a0e9b7d52" {
			t.Fatalf("after %d restored the form starts with %q", i, got)
		}
		fill(app, "id:undelete-id", id)
		app.Press("id:undelete-form-submit")
		app.WaitForGone("id:undelete-form", wait)
	}
	app.WaitFor("id:database >> text:legacy-import", wait)
	app.WaitFor("id:database >> text:scratch", wait)
}

// TestUndeleteByID restores the database deleted last, whose ID the form has, and says why another does not come back.
func TestUndeleteByID(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 360, core.Environment{})
	app.WaitFor("text:acme-prod", wait)
	show := func() {
		app.Press("id:menu")
		app.WaitFor("id:undelete", wait)
		app.Press("id:undelete")
		app.WaitFor("id:undelete-form", wait)
	}
	show()
	if app.Enabled("id:undelete-form-submit") {
		t.Fatal("nothing can be restored")
	}
	app.Type("id:undelete-id", "scratch")
	if app.Enabled("id:undelete-form-submit") {
		t.Fatal("a name is taken for an ID")
	}
	fill(app, "id:undelete-id", " "+cftest.D1ForgottenID+" ")
	app.Press("id:undelete-form-submit")
	app.WaitFor("id:undelete-form-error", wait)
	if got := app.Find("id:undelete-form-error").Text; !strings.Contains(got, "could not be found") {
		t.Fatalf("says %q", got)
	}
	app.Press("id:undelete-form-cancel")
	app.WaitForGone("id:undelete-form", wait)

	open(t, app, "scratch", "")
	remove(app, "scratch")
	app.WaitForGone("id:database >> text:scratch", wait)
	show()
	if got := app.Find("id:undelete-id").Text; got != "5b06c8d1-2e7a-4d3b-8f94-6c1a0e9b7d52" {
		t.Fatalf("the form starts with %q", got)
	}
	app.Type("id:undelete-name", "acme-prod")
	app.Press("id:undelete-form-submit")
	app.WaitFor("text:/A database with that name already exists/", wait)
	fill(app, "id:undelete-name", "scratch-2")
	app.Press("id:undelete-form-submit")
	app.WaitForGone("id:undelete-form", wait)
	app.WaitFor("id:database >> text:scratch-2", wait)
}

// TestReplicationSwitch turns read replication on and off, and stays as it was when Cloudflare refuses.
func TestReplicationSwitch(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 360, core.Environment{})
	open(t, app, "acme-prod", "")
	app.Press("id:tab-settings")
	app.WaitFor("id:replication", wait)
	if got := app.Find("id:replication").Props; got.Label != "Read replication" || got.Checked {
		t.Fatalf("the switch is %+v", got)
	}
	app.Press("id:replication")
	app.WaitUntil(wait, func() bool { return app.Find("id:replication").Props.Checked && app.Enabled("id:replication") })
	if got, err := d1.NewClient(s.Session()).Get(t.Context(), account, prod); err != nil || !got.Replicated {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	s.Handle("PATCH /accounts/{account}/d1/database/{db}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app.Press("id:replication")
	app.WaitFor("text:/lacks the permission/", wait)
	if !app.Find("id:replication").Props.Checked {
		t.Fatal("the switch shows what was refused")
	}
}
