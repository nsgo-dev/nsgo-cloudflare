// Package keep holds objects of the API as they came, so that a service shows what it has no field for and writes it back.
package keep

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Setting is something Cloudflare keeps that no field here holds, with its value as JSON unless it is a string.
type Setting struct {
	Name, Value string
}

// Object is an object of the API as it came, so that writing it back loses nothing.
type Object map[string]json.RawMessage

// Get decodes the field name into v, and leaves v alone when it is absent, null or of another type.
func (f Object) Get(name string, v any) {
	if raw, ok := f[name]; ok {
		_ = segjson.Unmarshal(raw, v)
	}
}

// Text is the text called name, empty when there is none.
func (f Object) Text(name string) (s string) {
	f.Get(name, &s)
	return s
}

// Flag reports whether name is true.
func (f Object) Flag(name string) (on bool) {
	f.Get(name, &on)
	return on
}

// Time decodes a date, zero when there is none.
func (f Object) Time(name string) (t time.Time) {
	f.Get(name, &t)
	return t
}

// Object is the object called name, nil when there is none.
func (f Object) Object(name string) (o Object) {
	if raw, ok := f[name]; ok {
		_, _ = segjson.Parse(raw, &o, segjson.DontCopyRawMessage)
	}
	return o
}

// Set puts v in as JSON.
func (f Object) Set(name string, v any) { f[name], _ = segjson.Marshal(v) }

// SetOrDrop is Set for text whose absence means none.
func (f Object) SetOrDrop(name, v string) {
	if v == "" {
		delete(f, name)
		return
	}
	f.Set(name, v)
}

// Writable is a copy of f to send back: without the names given, which are Cloudflare's own to set, and without nulls however deep, which it answers for what is not set.
func (f Object) Writable(but ...string) Object {
	c := make(Object, len(f))
	for k, v := range f {
		if slices.Contains(but, k) {
			continue
		}
		if v = pruned(v); v != nil {
			c[k] = v
		}
	}
	return c
}

// pruned is raw without the nulls in it, nil for one that is null itself.
func pruned(raw json.RawMessage) json.RawMessage {
	r := gjson.ParseBytes(raw)
	if r.Type == gjson.Null {
		return nil
	}
	if r.IsObject() {
		var o Object
		if _, err := segjson.Parse(raw, &o, segjson.DontCopyRawMessage); err == nil {
			out, _ := segjson.Marshal(o.Writable())
			return out
		}
	}
	return raw
}

// Settings lists what f holds but for the names given, and but for what says that something is not set.
func (f Object) Settings(prefix string, but ...string) []Setting {
	if len(f) == 0 {
		return nil
	}
	var stack [32]string
	names := stack[:0]
	for name := range f {
		if !slices.Contains(but, name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	if len(names) > 1 {
		slices.Sort(names)
	}
	var list []Setting
	for _, name := range names {
		list = settingsOf(list, prefix+name, gjson.ParseBytes(f[name]))
	}
	return list
}

// settingsOf adds what r holds to list, one line for each value.
func settingsOf(list []Setting, name string, r gjson.Result) []Setting {
	switch {
	case r.IsObject():
		type entry struct {
			key string
			val gjson.Result
		}
		var stack [8]entry
		entries := stack[:0]
		r.ForEach(func(k, v gjson.Result) bool {
			entries = append(entries, entry{k.Str, v})
			return true
		})
		if len(entries) > 1 {
			slices.SortFunc(entries, func(a, b entry) int { return strings.Compare(a.key, b.key) })
		}
		for _, e := range entries {
			list = settingsOf(list, name+"."+e.key, e.val)
		}
		return list
	case r.IsArray():
		allStrings := true
		count := 0
		var joined strings.Builder
		r.ForEach(func(_, item gjson.Result) bool {
			if item.Type != gjson.String {
				allStrings = false
				return false
			}
			if count > 0 {
				joined.WriteString(", ")
			}
			joined.WriteString(item.Str)
			count++
			return true
		})
		if allStrings {
			if count > 0 {
				list = append(list, Setting{name, joined.String()})
			}
			return list
		}
		i := 0
		r.ForEach(func(_, item gjson.Result) bool {
			list = settingsOf(list, name+"["+strconv.Itoa(i)+"]", item)
			i++
			return true
		})
		return list
	case r.Type == gjson.String:
		switch r.Str {
		case "", "null", "false", "0":
			return list
		}
		return append(list, Setting{name, r.Str})
	case r.Type == gjson.Null, r.Type == gjson.False:
		return list
	}
	switch r.Raw {
	case "", "null", "false", "0":
		return list
	}
	return append(list, Setting{name, r.Raw})
}

// All reads every page of p as the API wrote it, since the SDK's types know only some settings. id is the field that tells the items apart; a page that starts over is the end too.
func All[T any](ctx context.Context, p session.Pager[T], id string, raw func(T) string) ([]Object, error) {
	var list []Object
	seen := map[string]bool{}
	p = session.Until(ctx, p)
	for p.Next() {
		var f Object
		if err := segjson.Unmarshal([]byte(raw(p.Current())), &f); err != nil {
			return nil, fmt.Errorf("reading Cloudflare's answer: %w", err)
		}
		key := string(f[id])
		if seen[key] {
			break
		}
		seen[key] = true
		list = append(list, f)
	}
	return list, p.Err()
}
