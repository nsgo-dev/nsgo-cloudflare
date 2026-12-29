package flagship

import (
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"

	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
)

// Operator is how a Condition compares.
type Operator string

const (
	Equals    Operator = "equals"
	NotEquals Operator = "not_equals"
	// Greater, Less, AtLeast and AtMost compare numbers, and dates and times written as 2026-01-31T00:00:00Z.
	Greater Operator = "greater_than"
	Less    Operator = "less_than"
	AtLeast Operator = "greater_than_or_equals"
	AtMost  Operator = "less_than_or_equals"
	// Contains, StartsWith and EndsWith compare text.
	Contains   Operator = "contains"
	StartsWith Operator = "starts_with"
	EndsWith   Operator = "ends_with"
	// In and NotIn look for the attribute in a list, Has and NotHas for the value in an attribute that is a list.
	In     Operator = "in"
	NotIn  Operator = "not_in"
	Has    Operator = "has"
	NotHas Operator = "not_has"
)

// Operators are all of them.
var Operators = []Operator{Equals, NotEquals, In, NotIn, Contains, StartsWith, EndsWith, Greater, AtLeast, Less, AtMost, Has, NotHas}

// TargetingKey is the attribute that tells people apart in a Rollout unless it says another.
const TargetingKey = "targetingKey"

// Equal reports whether r and o serve the same to the same.
func (r Rule) Equal(o Rule) bool {
	return r.Serve == o.Serve && reflect.DeepEqual(r.Conditions, o.Conditions) && reflect.DeepEqual(r.Rollout, o.Rollout)
}

// Grouped reports whether r has groups of conditions within its conditions.
func (r Rule) Grouped() bool {
	return slices.ContainsFunc(r.Conditions, func(c Condition) bool { return c.Logic != "" })
}

// Attributes are the names of what the conditions and rollouts of the flag's rules look at, each once, and whether it is a list there.
func (f Flag) Attributes() (names []string, lists map[string]bool) {
	lists = map[string]bool{}
	add := func(name string) {
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	var walk func(list []Condition)
	walk = func(list []Condition) {
		for _, c := range list {
			add(c.Attribute)
			if c.Operator == Has || c.Operator == NotHas {
				lists[c.Attribute] = true
			}
			walk(c.Clauses)
		}
	}
	for _, r := range f.Rules {
		walk(r.Conditions)
		if r.Rollout != nil {
			if r.Rollout.Attribute == "" {
				add(TargetingKey)
			}
			add(r.Rollout.Attribute)
		}
	}
	return names, lists
}

type condition struct {
	Attribute string          `json:"attribute,omitempty"`
	Operator  Operator        `json:"operator,omitempty"`
	Value     json.RawMessage `json:"value,omitempty"`
	Logic     string          `json:"logical_operator,omitempty"`
	Clauses   []condition     `json:"clauses,omitempty"`
}

func ruleOf(fields map[string]json.RawMessage) (Rule, error) {
	r := Rule{fields: fields}
	_ = segjson.Unmarshal(fields["serve_variation"], &r.Serve)
	var err error
	if r.Conditions, err = conditionsOf(fields["conditions"]); err != nil {
		return Rule{}, err
	}
	r.Rollout, err = rolloutOf(fields["rollout"])
	return r, err
}

func rolloutOf(raw json.RawMessage) (*Rollout, error) {
	if len(raw) == 0 || gjson.ParseBytes(raw).Type == gjson.Null {
		return nil, nil
	}
	r := &Rollout{}
	return r, segjson.Unmarshal(raw, r)
}

func conditionsOf(raw json.RawMessage) ([]Condition, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var found []condition
	if err := segjson.Unmarshal(raw, &found); err != nil {
		return nil, err
	}
	return public(found)
}

func public(list []condition) ([]Condition, error) {
	var all []Condition
	for _, c := range list {
		clauses, err := public(c.Clauses)
		if err != nil {
			return nil, err
		}
		one := Condition{Attribute: c.Attribute, Operator: c.Operator, Logic: c.Logic, Clauses: clauses}
		if len(c.Value) > 0 {
			// A number keeps all of its digits, which an ID may need.
			if _, err := segjson.Parse(c.Value, &one.Value, segjson.UseNumber); err != nil {
				return nil, err
			}
		}
		all = append(all, one)
	}
	return all, nil
}

func private(list []Condition) []condition {
	all := make([]condition, len(list))
	for i, c := range list {
		all[i] = condition{Attribute: c.Attribute, Operator: c.Operator, Logic: c.Logic}
		if c.Logic != "" {
			all[i].Clauses = private(c.Clauses)
			continue
		}
		all[i].Value, _ = segjson.Marshal(c.Value)
	}
	return all
}

// body is r as Cloudflare takes it, at the place priority in the order. What nobody changed stays in the words it came in.
func (r Rule) body(priority int) map[string]any {
	all := map[string]any{}
	for name, v := range r.fields {
		all[name] = v
	}
	all["priority"], all["serve_variation"] = priority, r.Serve
	if was, err := conditionsOf(r.fields["conditions"]); err != nil || r.fields["conditions"] == nil || !reflect.DeepEqual(was, r.Conditions) {
		all["conditions"] = private(r.Conditions)
	}
	if was, err := rolloutOf(r.fields["rollout"]); err == nil && r.Rollout != nil && reflect.DeepEqual(was, r.Rollout) {
		return all
	}
	delete(all, "rollout")
	if r.Rollout != nil {
		rollout := map[string]any{"percentage": r.Rollout.Percentage}
		if r.Rollout.Attribute != "" {
			rollout["attribute"] = r.Rollout.Attribute
		}
		all["rollout"] = rollout
	}
	return all
}

// isText reports whether the operator compares text alone.
func isText(o Operator) bool { return o == Contains || o == StartsWith || o == EndsWith }

func isList(o Operator) bool { return o == In || o == NotIn }

// ParseValue reads what someone types to compare with: true and false, numbers, and any other text, which quotes make of the first two as well. In and NotIn take several with commas between them. It reports false when there is nothing.
func ParseValue(o Operator, text string) (any, bool) {
	if !isList(o) {
		return scalar(o, text)
	}
	list := []any{}
	for _, word := range words(text) {
		if v, ok := scalar(o, word); ok {
			list = append(list, v)
		}
	}
	return list, len(list) > 0
}

// words are the parts of text between commas, those within quotes aside.
func words(text string) []string {
	var list []string
	quoted, from := false, 0
	for i, r := range text {
		switch {
		case r == '"' && (i == 0 || text[i-1] != '\\'):
			quoted = !quoted
		case !quoted && (r == ',' || r == '，' || r == '、'):
			list = append(list, text[from:i])
			from = i + len(string(r))
		}
	}
	return append(list, text[from:])
}

func scalar(o Operator, text string) (any, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, false
	}
	if isText(o) {
		return text, true
	}
	if gjson.Valid(text) {
		if r := gjson.Parse(text); r.Type == gjson.String {
			return r.Str, true
		}
	}
	if v, ok := literal(text); ok {
		return v, true
	}
	return text, true
}

// literal reads the boolean or number text is.
func literal(text string) (any, bool) {
	text = input.Narrow(text)
	if !gjson.Valid(text) {
		return nil, false
	}
	switch r := gjson.Parse(text); r.Type {
	case gjson.True:
		return true, true
	case gjson.False:
		return false, true
	case gjson.Number:
		return json.Number(text), true
	}
	return nil, false
}

// ValueText is v as ParseValue reads it.
func ValueText(o Operator, v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case []any:
		parts := make([]string, len(v))
		for i, one := range v {
			parts[i] = ValueText(o, one)
		}
		return strings.Join(parts, ", ")
	case string:
		_, is := literal(v)
		if !isText(o) && (is || v == "" || strings.HasPrefix(v, `"`) || strings.TrimSpace(v) != v || isList(o) && len(words(v)) > 1) {
			data, _ := segjson.Marshal(v)
			return string(data)
		}
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	}
	data, _ := segjson.Marshal(v)
	return string(data)
}
