package audit

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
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
	if json.Unmarshal([]byte(answer), &envelope) == nil && len(envelope.Result) > 0 {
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
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return map[string]string{}, true
	}
	if first := trimmed[0]; first != '{' && first != '[' && trimmed != "null" {
		return nil, false
	}
	d := json.NewDecoder(strings.NewReader(trimmed))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return nil, false
	}
	out := make(map[string]string, 16)
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for key, value := range v {
				next := key
				if path != "" {
					next = path + "." + key
				}
				walk(next, value)
			}
		case []any:
			for i, value := range v {
				walk(path+"["+strconv.Itoa(i)+"]", value)
			}
		case string:
			out[path] = v
		case json.Number:
			out[path] = v.String()
		case bool:
			out[path] = strconv.FormatBool(v)
		}
	}
	walk("", v)
	_, plain := out[""]
	return out, !plain
}
