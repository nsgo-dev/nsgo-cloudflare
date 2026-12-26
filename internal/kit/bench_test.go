package kit_test

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

func BenchmarkMatches2000Rows(b *testing.B) {
	type row struct{ name, content, comment string }
	rows := make([]row, 2000)
	for i := range rows {
		rows[i] = row{
			name:    fmt.Sprintf("service-%04d.api.example.com", i),
			content: fmt.Sprintf("192.0.2.%d", (i%250)+1),
			comment: fmt.Sprintf("Production edge node %d", i),
		}
	}
	for _, tc := range []struct {
		name  string
		query string
	}{
		{"Empty", ""},
		{"RareMatch", "service-1999"},
		{"CommonMatch", "api"},
		{"Miss", "zzzz-nomatch"},
		{"FullWidth", "ｓｅｒｖｉｃｅ－１９９９"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				hits := 0
				for _, r := range rows {
					if kit.Matches(tc.query, r.name, r.content, r.comment) {
						hits++
					}
				}
				if tc.name == "RareMatch" && hits != 1 {
					b.Fatalf("hits = %d", hits)
				}
			}
		})
	}
}

func BenchmarkTableFilterKeystroke(b *testing.B) {
	all := make([]string, 2000)
	for i := range all {
		all[i] = "record-" + strconv.Itoa(i) + ".example.com"
	}
	app := nsgotest.Start(b, func(cx *core.Scope) core.Node {
		query := core.NewSignal(cx, "")
		return core.VStack(core.Style{FlexGrow: 1},
			kit.Search(cx, query, "Filter"),
			kit.Table[string]{
				TestID: "row",
				Key:    func(s string) string { return s },
				Columns: []kit.Column[string]{
					{Title: "Name", Flex: 2, Text: func(s string) string { return s }},
					{Title: "Type", Width: 64, Text: func(string) string { return "A" }},
					{Title: "Content", Flex: 3, Mono: true, Text: func(string) string { return "192.0.2.10" }},
				},
				Rows: func() []string {
					q := query.Get()
					var shown []string
					for _, s := range all {
						if kit.Matches(q, s) {
							shown = append(shown, s)
						}
					}
					return shown
				},
			})
	}, nsgotest.Size(900, 600))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		app.Type("id:search", "199")
		app.Clear("id:search")
	}
}
