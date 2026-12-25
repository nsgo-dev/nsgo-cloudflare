package vectorize

import (
	"slices"
	"testing"
	"time"
)

// TestWriteDone follows a write through what the index says of itself, alone and among others' writes.
func TestWriteDone(t *testing.T) {
	const own, before = "own", "before"
	type look struct {
		mutation string
		after    time.Duration
		done     bool
	}
	for name, c := range map[string]struct {
		last  *string
		looks []look
	}{
		"its own mutation":                {looks: []look{{before, 0, false}, {before, time.Hour, false}, {own, 0, true}}},
		"the first of the index":          {looks: []look{{"", 0, false}, {own, 0, true}}},
		"passed by a batch, then another": {last: new(before), looks: []look{{before, 0, false}, {"a", time.Second, false}, {"b", 2 * time.Second, true}}},
		"passed by a batch, then no news": {last: new(before), looks: []look{{"a", 0, false}, {"a", rest - 1, false}, {"a", rest, true}}},
		"a batch seen at the first look":  {looks: []look{{"a", 0, false}, {"a", rest, false}, {"b", time.Minute, false}, {"b", time.Minute + rest, true}}},
	} {
		w := &write{mutation: own, last: c.last}
		at := time.Now()
		for i, l := range c.looks {
			if got := w.done(Info{Mutation: l.mutation}, at.Add(l.after)); got != l.done {
				t.Errorf("%s: look %d says %v", name, i, got)
			}
		}
	}
}

func TestParseVector(t *testing.T) {
	want := []float32{0.5, -1, 2e-3}
	for _, text := range []string{"[0.5, -1, 2e-3]", " 0.5,-1,\n0.002, ", "[[0.5,-1,0.002]]", `{"id": "a", "values": [0.5, -1, 0.002]}`} {
		if got, err := parseVector(text); err != nil || !slices.Equal(got, want) {
			t.Errorf("parseVector(%q) = %v, %v", text, got, err)
		}
	}
	for _, text := range []string{"[0.5", "a, b", `["0.5"]`, "[[1],[2]]", "0.5 -1", "{", "1e99", "NaN"} {
		if got, err := parseVector(text); err == nil {
			t.Errorf("parseVector(%q) = %v", text, got)
		}
	}
	if got, err := parseVector(" \n"); got != nil || err != nil {
		t.Errorf("parseVector of nothing = %v, %v", got, err)
	}
}

func TestCompactFilter(t *testing.T) {
	for text, want := range map[string]string{"": "", " {} ": "", "{ \"price\": {\n\"$lt\": 20 } }": `{"price":{"$lt":20}}`} {
		if got, err := compactFilter(text); err != nil || string(got) != want {
			t.Errorf("compactFilter(%q) = %s, %v", text, got, err)
		}
	}
	for _, text := range []string{"{", "[]", "null", "20", `{"a":1} {"b":2}`} {
		if got, err := compactFilter(text); err == nil {
			t.Errorf("compactFilter(%q) = %s", text, got)
		}
	}
}
