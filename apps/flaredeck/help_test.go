package main

import (
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// running matches what says which app this is and where it runs. Only an app that nsgo built, as for a run in a window, has a version, and only a test that names a system has one without a window.
var running = regexp.MustCompile(`^Flaredeck (\(development\)|\d+\.\d+\.\d+), [^,\n]*, ` + runtime.GOARCH + `$`)

// TestHelp leads to the guides and to where problems are reported, and copies what a report needs without a word of the account.
func TestHelp(t *testing.T) {
	onlyHeadless(t)
	want := "Flaredeck (development), macOS, " + runtime.GOARCH
	for _, width := range []core.Points{1120, 360} {
		app := guarded(t, &doorman{}, &counted{people: twoPeople()}, oneSaved(), nil, width)
		inUse(app, "Acme Labs")
		app.Press("id:settings")
		app.WaitFor("id:settings-nav-help", 5*time.Second)
		app.ScrollIntoView("id:settings-nav-help")
		app.Press("id:settings-nav-help")
		app.WaitFor("id:guides", 5*time.Second)
		fits(t, app, width)
		for id, address := range map[string]string{"guides": "https://nsgo.dev/cloudflare/docs/", "report": "https://github.com/nsgo-dev/nsgo-cloudflare/issues"} {
			if v := app.Find("id:" + id); v.Props.Href != address || v.Props.Label == "" {
				t.Errorf("%s leads to %q as %q", id, v.Props.Href, v.Props.Label)
			}
		}
		app.Press("role:button Copy Version")
		app.Settle()
		if app.Clipboard != want {
			t.Errorf("copied %q, want %q", app.Clipboard, want)
		}
	}
}

func TestHelpMenu(t *testing.T) {
	app := desktopApp(t, core.OSLinux, 1120)
	app.WaitFor("id:connect", 5*time.Second)
	app.ChooseMenu("Help", "Guides")
	app.ChooseMenu("Help", "Report a problem")
	if got := strings.Join(app.OpenedURLs, " "); got != "https://nsgo.dev/cloudflare/docs/ https://github.com/nsgo-dev/nsgo-cloudflare/issues" {
		t.Errorf("opened %s", got)
	}
	app.ChooseMenu("Help", "Copy version and system")
	if !running.MatchString(app.Clipboard) || nsgotest.Target() == "" && app.Clipboard != "Flaredeck (development), Linux, "+runtime.GOARCH {
		t.Errorf("copied %q", app.Clipboard)
	}
}

// TestLookHelp saves how the help looks, as TestLook does.
func TestLookHelp(t *testing.T) {
	for _, look := range []struct {
		name  string
		width core.Points
	}{{"help", 1120}, {"help-phone", 390}} {
		app := guarded(t, &doorman{}, &counted{people: twoPeople()}, oneSaved(), nil, look.width)
		inUse(app, "Acme Labs")
		app.Press("id:settings")
		app.WaitFor("id:settings-nav-help", 5*time.Second)
		app.ScrollIntoView("id:settings-nav-help")
		app.Press("id:settings-nav-help")
		app.WaitFor("id:guides", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(look.name)
	}
}
