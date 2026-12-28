// Package keep holds objects of the API as they came, so that a service shows what it has no field for and writes it back.
package keep

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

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
		_ = json.Unmarshal(raw, v)
	}
}

// unquoteSimple returns the contents of a plain JSON string with no escape sequences.
func unquoteSimple(raw []byte) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	inner := raw[1 : len(raw)-1]
	for i := 0; i < len(inner); i++ {
		if c := inner[i]; c == '\\' || c == '"' || c < 0x20 {
			return "", false
		}
	}
	return string(inner), true
}

// Text is the text called name, empty when there is none.
func (f Object) Text(name string) (s string) {
	raw, ok := f[name]
	if !ok {
		return ""
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return ""
	}
	if plain, ok := unquoteSimple(trimmed); ok {
		return plain
	}
	_ = json.Unmarshal(trimmed, &s)
	return s
}

// Flag reports whether name is true.
func (f Object) Flag(name string) (on bool) {
	raw, ok := f[name]
	if !ok {
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 4 && trimmed[0] == 't' && trimmed[1] == 'r' && trimmed[2] == 'u' && trimmed[3] == 'e'
}

// Time decodes a date, zero when there is none.
func (f Object) Time(name string) (t time.Time) {
	raw, ok := f[name]
	if !ok {
		return time.Time{}
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '"' {
		return time.Time{}
	}
	if plain, ok := unquoteSimple(trimmed); ok {
		if parsed, err := time.Parse(time.RFC3339Nano, plain); err == nil {
			return parsed
		}
	}
	_ = json.Unmarshal(trimmed, &t)
	return t
}

// Object is the object called name, nil when there is none.
func (f Object) Object(name string) (o Object) {
	raw, ok := f[name]
	if !ok {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	_ = json.Unmarshal(trimmed, &o)
	return o
}

// Set puts v in as JSON.
func (f Object) Set(name string, v any) { f[name], _ = json.Marshal(v) }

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
	c := Object{}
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
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || (len(trimmed) == 4 && string(trimmed) == "null") {
		return nil
	}
	if trimmed[0] == '{' {
		var o Object
		if json.Unmarshal(trimmed, &o) == nil {
			out, _ := json.Marshal(o.Writable())
			return out
		}
	}
	return raw
}

// Settings lists what f holds but for the names given, and but for what says that something is not set.
func (f Object) Settings(prefix string, but ...string) []Setting {
	var list []Setting
	for _, name := range slices.Sorted(maps.Keys(f)) {
		if !slices.Contains(but, name) {
			list = settingsOf(list, prefix+name, f[name])
		}
	}
	return list
}

// settingsOf adds what raw holds to list, one line for each value.
func settingsOf(list []Setting, name string, raw json.RawMessage) []Setting {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return list
	}
	switch trimmed[0] {
	case '{':
		var object Object
		if json.Unmarshal(trimmed, &object) == nil && object != nil {
			return append(list, object.Settings(name+".")...)
		}
	case '[':
		var items []json.RawMessage
		if json.Unmarshal(trimmed, &items) == nil && items != nil {
			allStrings := true
			words := make([]string, len(items))
			for i, item := range items {
				it := bytes.TrimSpace(item)
				if len(it) == 0 || it[0] != '"' {
					allStrings = false
					break
				}
				if plain, ok := unquoteSimple(it); ok {
					words[i] = plain
				} else if json.Unmarshal(it, &words[i]) != nil {
					allStrings = false
					break
				}
			}
			if allStrings {
				if len(words) > 0 {
					list = append(list, Setting{name, strings.Join(words, ", ")})
				}
				return list
			}
			for i, item := range items {
				list = settingsOf(list, name+"["+strconv.Itoa(i)+"]", item)
			}
			return list
		}
	case '"':
		var text string
		if plain, ok := unquoteSimple(trimmed); ok {
			text = plain
		} else if json.Unmarshal(trimmed, &text) != nil {
			text = string(raw)
		}
		switch text {
		case "", "null", "false", "0":
			return list
		}
		return append(list, Setting{name, text})
	}
	value := string(raw)
	switch value {
	case "", "null", "false", "0":
		return list
	}
	return append(list, Setting{name, value})
}

// All reads every page of p as the API wrote it, since the SDK's types know only some settings. id is the field that tells the items apart; a page that starts over is the end too.
func All[T any](ctx context.Context, p session.Pager[T], id string, raw func(T) string) ([]Object, error) {
	var list []Object
	seen := map[string]bool{}
	p = session.Until(ctx, p)
	for p.Next() {
		var f Object
		if err := json.Unmarshal([]byte(raw(p.Current())), &f); err != nil {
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
