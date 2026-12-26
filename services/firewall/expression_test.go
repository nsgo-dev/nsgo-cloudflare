package firewall

import (
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
)

func TestHighlight(t *testing.T) {
	lines := []string{`starts_with(http.host, "a \" and`, `b") and ip.src in $office or cf.waf.score <= 20`}
	got := highlighter{}.Highlight(lines, 0, 2)
	kinds := func(line int) (list []string) {
		for _, token := range got[line] {
			list = append(list, token.Kind+" "+lines[line][token.Start:token.End])
		}
		return list
	}
	if want := []string{"built starts_with", "attr http.host", `string "a \" and`}; !slices.Equal(kinds(0), want) {
		t.Errorf("line 1 is %q", kinds(0))
	}
	if want := []string{`string b"`, "keyword and", "attr ip.src", "keyword in", "title $office", "keyword or", "attr cf.waf.score", "keyword <=", "number 20"}; !slices.Equal(kinds(1), want) {
		t.Errorf("line 2 is %q", kinds(1))
	}
	if second := (highlighter{}).Highlight(lines, 1, 2); !slices.Equal(second[0], got[1]) {
		t.Error("a line reads otherwise when it is asked for alone")
	}
}

func TestCompletions(t *testing.T) {
	has := func(before, query, label, insert string) bool {
		return slices.ContainsFunc(completions(before, query, fields), func(c editor.CompletionItem) bool { return c.Label == label && c.InsertText == insert })
	}
	if !has("not ip.src.cou", "cou", "ip.src.country", "country") {
		t.Error("ip.src. does not offer country")
	}
	if !has("sta", "sta", "starts_with", "starts_with") || !has("", "", "http.host", "http.host") {
		t.Error("an empty place does not offer functions and fields")
	}
	if has("ip.src.", "", "starts_with", "starts_with") {
		t.Error("a field offers functions")
	}
	if got := completions(`http.host eq "ip.`, "", fields); got != nil {
		t.Errorf("a string offers %d names", len(got))
	}
}
