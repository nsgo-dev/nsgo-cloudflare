package sheet_test

import (
	"encoding/csv"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sheet"
)

// TestWrite reads back what was written, with whatever could run in a spreadsheet as text.
func TestWrite(t *testing.T) {
	var b strings.Builder
	rows := [][]string{{"plain", "a, \"b\"\nc"}, {"=1+1", "+1"}, {"-1", "@SUM(A1)"}, {" =1", "\t=1"}, {"＝1", ""}, {"a=b", "10.0.0.1"}}
	if err := sheet.Write(&b, []string{"name", "note"}, slices.Values(rows)); err != nil {
		t.Fatal(err)
	}
	got, err := csv.NewReader(strings.NewReader(b.String())).ReadAll()
	want := [][]string{{"name", "note"}, {"plain", "a, \"b\"\nc"}, {"'=1+1", "'+1"}, {"'-1", "'@SUM(A1)"}, {"' =1", "'\t=1"}, {"'＝1", ""}, {"a=b", "10.0.0.1"}}
	if err != nil || !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("the file reads %q, %v", got, err)
	}
	if rows[1][0] != "=1+1" {
		t.Error("the caller's row changed")
	}
}

func TestTime(t *testing.T) {
	if got := sheet.Time(time.Date(2026, 1, 2, 12, 4, 5, 0, time.FixedZone("", 9*3600))); got != "2026-01-02T03:04:05Z" {
		t.Error(got)
	}
	if got := sheet.Time(time.Time{}); got != "" {
		t.Error(got)
	}
}
