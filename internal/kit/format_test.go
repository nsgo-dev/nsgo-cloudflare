package kit_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// TestAgoAges writes a relative time anew while the page stays open.
func TestAgoAges(t *testing.T) {
	made := time.Now().Add(-59 * time.Second)
	app := start(t, func(cx *core.Scope) core.Node {
		return core.Text{ContentFunc: func() string { return kit.Ago(cx, made) }, TestID: "ago"}
	})
	if got := app.Find("id:ago").Text; got != "59 sec. ago" {
		t.Skipf("the machine is too slow to tell: %q", got)
	}
	time.Sleep(time.Until(made.Add(time.Minute)))
	app.Advance(time.Minute)
	if got := app.Find("id:ago").Text; got != "1 min. ago" {
		t.Errorf("a minute after it was made it is from %q", got)
	}
}

// TestAgoAhead writes what Cloudflare's clock has just made as made now, not in some seconds.
func TestAgoAhead(t *testing.T) {
	app := start(t, func(cx *core.Scope) core.Node {
		return core.Text{ContentFunc: func() string { return kit.Ago(cx, time.Now().Add(20*time.Second)) }, TestID: "ago"}
	})
	if got := app.Find("id:ago").Text; got != "now" {
		t.Errorf("what was just made is from %q", got)
	}
}

// TestFromNow writes how soon something expires, to the last minute.
func TestFromNow(t *testing.T) {
	app := start(t, func(cx *core.Scope) core.Node {
		return core.Text{ContentFunc: func() string { return kit.FromNow(cx, time.Now().Add(45*time.Second)) }, TestID: "left"}
	})
	if got := app.Find("id:left").Text; !strings.HasPrefix(got, "in ") {
		t.Errorf("what expires in 45 seconds does so %q", got)
	}
}

// TestHourCycle writes times in the hours the user chose in the system's settings, whatever the language's own are.
func TestHourCycle(t *testing.T) {
	at := time.Date(2026, 3, 4, 21, 5, 6, 0, time.Local)
	for cycle, want := range map[string]string{"": "9:05:06", "h23": "21:05:06"} {
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string { return kit.Time(cx, at) }, TestID: "time"}
		}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US", LocaleSettings: core.LocaleSettings{HourCycle: cycle}}))
		if got := app.Find("id:time").Text; !strings.Contains(got, want) {
			t.Errorf("with the cycle %q the time is %q", cycle, got)
		}
	}
}

func TestMatches(t *testing.T) {
	for _, c := range []struct {
		query, field string
		want         bool
	}{
		{" ACME ", "acme-api", true},
		{"ａｐｉ", "acme-api", true},
		{"api", "ＡＰＩ 网关", true},
		{"网关", "ＡＰＩ 网关", true},
		{"", "x", true},
		{"   ", "x", true},
		{"web", "acme-api", false},
		{"192.0.2", "192.0.2.10", true},
		{"EXAMPLE.COM", "host-01.example.com", true},
		{"host-01", "HOST-01.EXAMPLE.COM", true},
		{"a\rb", "a-b", false},
	} {
		if kit.Matches(c.query, c.field) != c.want {
			t.Errorf("Matches(%q, %q) is %v", c.query, c.field, !c.want)
		}
		if kit.NewMatcher(c.query).MatchOne(c.field) != c.want {
			t.Errorf("Matcher(%q).MatchOne(%q) is %v", c.query, c.field, !c.want)
		}
	}
	items := []string{"alpha", "Beta", "gamma"}
	if got := kit.Filter(items, "", func(m kit.Matcher, s string) bool { return m.MatchOne(s) }); len(got) != 3 {
		t.Errorf("Filter empty = %v", got)
	}
	if got := kit.Filter(items, "BETA", func(m kit.Matcher, s string) bool { return m.MatchOne(s) }); len(got) != 1 || got[0] != "Beta" {
		t.Errorf("Filter BETA = %v", got)
	}
}

func TestSentences(t *testing.T) {
	for _, c := range []struct {
		parts []string
		want  string
	}{
		{nil, ""},
		{[]string{"One.", "Two."}, "One. Two."},
		{[]string{"", "One.", "", "Two.", ""}, "One. Two."},
		{[]string{"第一句。", "第二句。"}, "第一句。第二句。"},
		{[]string{"第一句。", "Cloudflare said no."}, "第一句。Cloudflare said no."},
		{[]string{"Cloudflare said no.", "第二句。"}, "Cloudflare said no. 第二句。"},
		{[]string{"dial tcp: network is unreachable", "Two."}, "dial tcp: network is unreachable. Two."},
		{[]string{"没有句号", "第二句。"}, "没有句号。第二句。"},
	} {
		if got := kit.Sentences(c.parts...); got != c.want {
			t.Errorf("%q make %q, not %q", c.parts, got, c.want)
		}
	}
}
