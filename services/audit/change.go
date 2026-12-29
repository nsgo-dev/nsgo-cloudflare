package audit

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"
)

// Change is a value that an entry made another. Path is where it is in the resource, such as "settings.ttl", empty for the whole of it. Old is empty for what was not there, and New for what no longer is.
type Change struct{ Path, Old, New string }

// Changes are the differences between a resource before and after, by path. JSON is compared value by value, and anything else as a whole.
func Changes(old, new string) []Change {
	before, okOld := values(old)
	after, okNew := values(new)
	if !okOld || !okNew {
		if old == new {
			return nil
		}
		return []Change{{Old: old, New: new}}
	}
	return compare(before, after, true)
}

// ChangesSince are the differences between what two entries of version 2 left of one resource, earlier being Client.Before's. Cloudflare logs a request and its answer rather than the resource, so what only one of them speaks of is left out unless both answers have the whole. It reports false when they say too little to tell whether anything changed.
func ChangesSince(earlier, e Entry) ([]Change, bool) {
	old, whole := state(earlier)
	if e.Action == Deleted {
		list := compare(old, nil, true)
		return list, len(list) > 0
	}
	now, wholeNow := state(e)
	if isList(old) != isList(now) {
		return nil, false
	}
	whole = whole && wholeNow
	list := compare(old, now, whole)
	return list, whole || len(list) > 0
}

// isList reports whether v are the values of a list, which has no paths in common with an object.
func isList(v map[string]string) bool {
	for path := range v {
		return strings.HasPrefix(path, "[")
	}
	return false
}

// state is what an entry says of its resource: the result in the answer, whole, or else what the request asked for.
func state(e Entry) (v map[string]string, whole bool) {
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	answer := e.Request.Answer
	if segjson.Unmarshal([]byte(answer), &envelope) == nil && len(envelope.Result) > 0 {
		answer = string(envelope.Result)
	}
	// An answer that only names the resource says nothing of it.
	if v, ok := values(answer); ok && len(v) > 1 {
		return v, true
	}
	v, _ = values(e.Request.Body)
	return v, false
}

func compare(old, new map[string]string, whole bool) []Change {
	paths := make([]string, 0, len(old)+len(new))
	for path := range old {
		paths = append(paths, path)
	}
	for path := range new {
		if _, ok := old[path]; !ok {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	var list []Change
	for _, path := range paths {
		before, was := old[path]
		after, is := new[path]
		if before != after && (whole || was && is) {
			list = append(list, Change{path, before, after})
		}
	}
	return list
}

// values are the plain values in a JSON object or list by path.
func values(s string) (map[string]string, bool) {
	if strings.TrimSpace(s) == "" {
		return map[string]string{}, true
	}
	if !gjson.Valid(s) {
		return nil, false
	}
	r := gjson.Parse(s)
	if r.Type == gjson.Null {
		return map[string]string{}, true
	}
	if !r.IsObject() && !r.IsArray() {
		return nil, false
	}
	out := make(map[string]string, 16)
	var walk func(path string, v gjson.Result)
	walk = func(path string, v gjson.Result) {
		switch {
		case v.IsObject():
			v.ForEach(func(k, val gjson.Result) bool {
				next := k.Str
				if path != "" {
					next = path + "." + k.Str
				}
				walk(next, val)
				return true
			})
		case v.IsArray():
			i := 0
			v.ForEach(func(_, val gjson.Result) bool {
				walk(path+"["+strconv.Itoa(i)+"]", val)
				i++
				return true
			})
		case v.Type == gjson.String:
			out[path] = v.Str
		case v.Type == gjson.Number:
			out[path] = v.Raw
		case v.Type == gjson.True:
			out[path] = "true"
		case v.Type == gjson.False:
			out[path] = "false"
		}
	}
	walk("", r)
	return out, true
}
