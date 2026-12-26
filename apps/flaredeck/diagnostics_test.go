package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func openHelp(app *nsgotest.App) {
	app.Press("id:settings")
	app.WaitFor("id:settings-nav-help", 5*time.Second)
	app.ScrollIntoView("id:settings-nav-help")
	app.Press("id:settings-nav-help")
	app.WaitFor("id:log", 5*time.Second)
	app.Advance(time.Second)
}

// TestDiagnosticLog keeps nothing until it is turned on, then every request without an ID or a name, and nothing again once it is off.
func TestDiagnosticLog(t *testing.T) {
	for _, width := range []core.Points{1120, 360} {
		app := launch(t, twoPeople(), oneSaved(), nil, width)
		inUse(app, "Acme Labs")
		openHelp(app)
		if app.Find("id:log").Props.Checked || app.Exists("id:save-log") {
			t.Fatal("the log is on from the start")
		}
		app.Press("id:log")
		app.WaitFor("id:save-log", 5*time.Second)
		app.ScrollIntoView("id:save-log")
		app.Advance(time.Second)
		fits(t, app, width)
		app.Press("id:save-log")
		app.WaitUntil(5*time.Second, func() bool { return len(app.Saves) == 1 })
		save := app.Saves[0]
		if !strings.HasPrefix(save.Name, "flaredeck-log-") || !strings.HasPrefix(string(save.Data), "Flaredeck (development), ") || strings.Count(string(save.Data), "\n") != 2 {
			t.Errorf("%s has %q", save.Name, save.Data)
		}
		// The next launch keeps the log from its first request on.
		next := launch(t, twoPeople(), oneSaved(), storedBy(app), width)
		inUse(next, "Acme Labs")
		openHelp(next)
		next.ScrollIntoView("id:save-log")
		next.Press("id:save-log")
		next.WaitUntil(5*time.Second, func() bool { return len(next.Saves) == 1 })
		if got := string(next.Saves[0].Data); !regexp.MustCompile(`(?m)^\d{4}-\S+Z GET accounts 200 \d+ms$`).MatchString(got) {
			t.Errorf("the log is\n%s", got)
		}
	}
}

// TestJournal has nothing of whose a request is, whatever its path, and is empty again once it is off.
func TestJournal(t *testing.T) {
	app := nsgotest.StartApp(t, func(app *core.Scope) {
		j := newJournal(app)
		hear := func(method, path string, status int, code int64) {
			j.hear(session.Request{Method: method, Path: path, Status: status, Code: code, Duration: 128 * time.Millisecond, RayID: "8f2b3c4d5e6f7a8b"})
		}
		hear("GET", "zones", 200, 0)
		if len(j.kept) != 0 {
			t.Error("the log hears before it is on")
		}
		j.turn(true)
		const account = "accounts/0123456789abcdef0123456789abcdef/"
		hear("GET", account+"r2/buckets/secret-plans/objects/letters%2Fto-ada.txt", 200, 0)
		hear("PUT", account+"storage/kv/namespaces/abc/values/ada%40example.com", 403, 10000)
		hear("DELETE", account+"workers/scripts/payroll", 0, 0)
		hear("GET", "zones/ada.example.com/of/payroll", 404, 7003)
		got := string(j.text("Flaredeck"))
		for _, whose := range []string{"0123456789abcdef", "secret-plans", "ada", "payroll", "letters", "8f2b3c4d5e6f7a8b"} {
			if strings.Contains(got, whose) {
				t.Errorf("the log has %q", whose)
			}
		}
		for _, want := range []string{"GET accounts/{", "/r2/buckets/{", " 200 128ms\n", " 403 128ms code 10000\n", " no answer 128ms\n", "GET (another path) 404 128ms code 7003\n"} {
			if !strings.Contains(got, want) {
				t.Errorf("the log lacks %q:\n%s", want, got)
			}
		}
		for range 2 * maxJournal {
			hear(http.MethodGet, "zones", 200, 0)
		}
		if len(j.kept) > maxJournal {
			t.Errorf("the log keeps %d requests", len(j.kept))
		}
		j.turn(false)
		if len(j.kept) != 0 {
			t.Error("the log is kept after it was turned off")
		}
	})
	_ = app
}

// crashing is the app after a launch that crashed.
func crashing(t *testing.T, width core.Points, stored map[string]string) (app *nsgotest.App, report string) {
	t.Helper()
	t.Setenv(tokenVariable, "")
	app = nsgotest.StartApp(t, func(app *core.Scope) {
		report = filepath.Join(app.LogsDir(), "crashes", "report-1.log")
		if err := os.MkdirAll(filepath.Dir(report), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(report, []byte(`{"platform":"linux","version":"1.0.0","build":"7","kind":"go"}`+"\npanic: out of range\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		open(app, session.Config{HTTPClient: &http.Client{Transport: twoPeople()}}, app.Secrets())
	}, nsgotest.Size(width, 720), nsgotest.Locale("en-US"), nsgotest.Storage(stored))
	app.WaitFor("id:connect", 5*time.Second)
	return app, report
}

// TestCrashReport offers the report of a crash once, keeps it in the settings, and removes it once it is saved.
func TestCrashReport(t *testing.T) {
	for _, width := range []core.Points{1120, 360} {
		app, _ := crashing(t, width, nil)
		app.WaitFor("id:crashed", 5*time.Second)
		fits(t, app, width)
		app.Press("id:crash-close")
		app.WaitForGone("id:crashed", 5*time.Second)
		if len(app.Saves) != 0 {
			t.Fatal("closing the bar saves a file")
		}

		next, report := crashing(t, width, map[string]string{"crash": stores(fmt.Sprint(time.Now().Add(time.Hour).UnixMilli()))})
		openHelp(next)
		next.WaitFor("id:save-crashes", 5*time.Second)
		if next.Exists("id:crashed") {
			t.Error("the bar comes back for a crash the user knows of")
		}
		next.ScrollIntoView("id:save-crashes")
		// Given up in the system's dialog, the report stays.
		next.Press("id:save-crashes")
		next.WaitUntil(5*time.Second, func() bool { return len(next.Saves) == 1 })
		if _, err := os.Stat(report); err != nil || !next.Exists("id:save-crashes") {
			t.Errorf("a report that was not saved is gone: %v", err)
		}
		next.SaveFile = func(nsgotest.FileSave) string { return filepath.Join(t.TempDir(), "crash.txt") }
		next.Press("id:save-crashes")
		next.WaitUntil(5*time.Second, func() bool { return len(next.Saves) == 2 })
		if got := string(next.Saves[1].Data); !strings.Contains(got, "Flaredeck 1.0.0 7, linux, go, ") || !strings.Contains(got, "panic: out of range") {
			t.Errorf("the file is %q", got)
		}
		next.WaitForGone("id:save-crashes", 5*time.Second)
		next.WaitUntil(5*time.Second, func() bool { _, err := os.Stat(report); return os.IsNotExist(err) })
	}
}

// TestCrashUnread keeps a report that could not be read, and says why, instead of saving a file without it.
func TestCrashUnread(t *testing.T) {
	app, report := crashing(t, 1120, nil)
	app.WaitFor("id:crashed", 5*time.Second)
	if err := os.Remove(report); err != nil {
		t.Fatal(err)
	}
	app.SaveFile = func(nsgotest.FileSave) string { return filepath.Join(t.TempDir(), "crash.txt") }
	app.Press("id:crash-save")
	app.WaitFor("id:notice >> text:/could not be saved/", 5*time.Second)
	if len(app.Saves) != 0 || !app.Exists("id:crashed") {
		t.Errorf("%d files are saved of a report that is not in them", len(app.Saves))
	}
}

// TestLookDiagnostics saves how the settings' diagnostics and the bar after a crash look, as TestLook does.
func TestLookDiagnostics(t *testing.T) {
	for _, width := range []core.Points{1120, 360} {
		app, _ := crashing(t, width, nil)
		app.WaitFor("id:crashed", 5*time.Second)
		app.Screenshot(fmt.Sprintf("crashed-%v", width))
		openHelp(app)
		app.Press("id:log")
		app.WaitFor("id:save-log", 5*time.Second)
		app.ScrollIntoView("id:save-crashes")
		app.Advance(time.Second)
		app.Screenshot(fmt.Sprintf("diagnostics-%v", width))
	}
}
