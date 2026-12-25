package kit_test

import (
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// TestShortBesideLong keeps a short column whole on a phone when a long one stands beside it.
func TestShortBesideLong(t *testing.T) {
	long := strings.Repeat("v=DKIM1; h=sha256; ", 20)
	column := func(width core.Points, title, text string) kit.Column[string] {
		return kit.Column[string]{Title: title, Width: width, Text: func(string) string { return text }}
	}
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return kit.Table[string]{Rows: func() []string { return []string{"a"} }, Key: func(s string) string { return s }, TestID: "row",
			Columns: []kit.Column[string]{column(0, "Name", "a"), column(64, "Type", "TXT"), column(0, "Content", long)}}
	}, nsgotest.Size(360, 600))
	short, rest := app.Find("text:TXT").Bounds(), app.Find("text:"+strings.TrimSpace(long)).Bounds()
	if short.Size.Width < 18 {
		t.Errorf("the type is %v wide", short.Size.Width)
	}
	if end := rest.Origin.X + rest.Size.Width; end > 360 || rest.Origin.X < short.Origin.X+short.Size.Width {
		t.Errorf("the content is at %+v beside the type at %+v", rest, short)
	}
}
