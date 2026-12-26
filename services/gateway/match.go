package gateway

import (
	"slices"
	"strconv"
	"strings"
)

// ConditionKind is what a Condition compares.
type ConditionKind string

const (
	// DomainIs matches domains and all under them, HostIs only the names themselves.
	DomainIs ConditionKind = "domain"
	HostIs   ConditionKind = "host"
	// ContentCategory and SecurityCategory match what Cloudflare sorts a domain into, by the ID of a Category.
	ContentCategory  ConditionKind = "content"
	SecurityCategory ConditionKind = "security"
	// Application and ApplicationType match the services Cloudflare knows, by the ID of an App or an AppType.
	Application     ConditionKind = "app"
	ApplicationType ConditionKind = "apptype"
	// DomainInList and HostInList are DomainIs and HostIs for the domains of a List, by its ID. They take one.
	DomainInList ConditionKind = "domainlist"
	HostInList   ConditionKind = "hostlist"
	// AskedFrom matches the Location a query comes through, by its ID.
	AskedFrom ConditionKind = "location"
)

// ConditionKinds are all of them.
var ConditionKinds = []ConditionKind{DomainIs, HostIs, DomainInList, HostInList, ContentCategory, SecurityCategory, Application, ApplicationType, AskedFrom}

// Condition is met by a query for which one of Values holds, or none of them with Not.
type Condition struct {
	Kind   ConditionKind
	Not    bool
	Values []string
}

// Match is what most DNS policies look for: conditions that must all be met, or any of which is enough.
type Match struct {
	Any        bool
	Conditions []Condition
}

// selector is how an expression names what a kind compares.
type selector struct {
	// name is the one to write, and old the one from before all kinds of policies shared theirs, which Cloudflare still takes.
	name, old string
	// many is a selector of several values at once, which any(…[*] …) goes through.
	many bool
	// number is a selector of numbers.
	number bool
	kind   ConditionKind
	// list is the kind for a value that is a list, empty where the builder has none.
	list ConditionKind
}

var selectors = []selector{
	{name: "domains", old: "dns.domains", many: true, kind: DomainIs, list: DomainInList},
	{name: "host", old: "dns.fqdn", kind: HostIs, list: HostInList},
	{name: "content_categories", old: "dns.content_category", many: true, number: true, kind: ContentCategory},
	{name: "security_categories", old: "dns.security_category", many: true, number: true, kind: SecurityCategory},
	{name: "app.ids", many: true, number: true, kind: Application},
	{name: "app.type.ids", many: true, number: true, kind: ApplicationType},
	{name: "dns.location", kind: AskedFrom},
}

// Expression is m in the language of policies, empty when m has no conditions.
func (m Match) Expression() string {
	parts := make([]string, 0, len(m.Conditions))
	for _, c := range m.Conditions {
		if len(c.Values) > 0 {
			parts = append(parts, c.expression())
		}
	}
	if m.Any {
		return strings.Join(parts, " or ")
	}
	return strings.Join(parts, " and ")
}

func (c Condition) expression() string {
	i := slices.IndexFunc(selectors, func(s selector) bool { return s.kind == c.Kind || s.list == c.Kind })
	if i < 0 {
		return ""
	}
	s := selectors[i]
	var value string
	if c.Kind == s.list {
		value = "in $" + c.Values[0]
	} else {
		words := make([]string, len(c.Values))
		for i, v := range c.Values {
			if words[i] = v; !s.number {
				words[i] = quote(v)
			}
		}
		value = "in {" + strings.Join(words, " ") + "}"
		if len(words) == 1 && !s.number {
			value = "== " + words[0]
		}
	}
	text := s.name + " " + value
	if s.many {
		text = "any(" + s.name + "[*] " + value + ")"
	}
	if c.Not {
		text = "not(" + text + ")"
	}
	return text
}

func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// Same reports whether m and o match the same: the order of conditions and values means nothing.
func (m Match) Same(o Match) bool {
	words := func(m Match) []string {
		list := make([]string, len(m.Conditions))
		for i, c := range m.Conditions {
			values := slices.Clone(c.Values)
			if c.Kind == DomainInList || c.Kind == HostInList || c.Kind == AskedFrom {
				for i, v := range values {
					values[i] = plain(v)
				}
			}
			slices.Sort(values)
			list[i] = string(c.Kind) + " " + strconv.FormatBool(c.Not) + " " + strings.Join(slices.Compact(values), " ")
		}
		slices.Sort(list)
		return slices.Compact(list)
	}
	a, b := words(m), words(o)
	return slices.Equal(a, b) && (m.Any == o.Any || len(a) < 2)
}

// ParseMatch reads an expression, and reports false for one that says more than a Match can. An empty one is a Match without conditions.
func ParseMatch(expression string) (Match, bool) {
	tokens, ok := scan(expression)
	if !ok {
		return Match{}, false
	}
	if len(tokens) == 0 {
		return Match{}, true
	}
	p := &parser{tokens: tokens}
	m, ok := p.match()
	if !ok || len(p.tokens) > 0 {
		return Match{}, false
	}
	return m, true
}

// token is a word or a sign of an expression, or what one of its strings holds.
type token struct {
	text   string
	quoted bool
}

func scan(s string) (tokens []token, ok bool) {
	word := func(b byte) bool {
		return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '.' || b == '-' || b == '$'
	}
	for i := 0; i < len(s); {
		switch b := s[i]; {
		case b == ' ' || b == '\t' || b == '\n' || b == '\r':
			i++
		case b == '"':
			var text strings.Builder
			for i++; ; i++ {
				if i >= len(s) {
					return nil, false
				}
				if s[i] == '"' {
					break
				}
				if s[i] == '\\' {
					// A byte by its number, such as \x41, is not what the builder writes.
					if i++; i >= len(s) || s[i] != '"' && s[i] != '\\' {
						return nil, false
					}
				}
				text.WriteByte(s[i])
			}
			i++
			tokens = append(tokens, token{text.String(), true})
		case word(b):
			start := i
			for i < len(s) && word(s[i]) {
				i++
			}
			tokens = append(tokens, token{text: s[start:i]})
		case strings.HasPrefix(s[i:], "[*]"):
			i += 3
			tokens = append(tokens, token{text: "[*]"})
		case strings.HasPrefix(s[i:], "=="):
			i += 2
			tokens = append(tokens, token{text: "=="})
		case strings.HasPrefix(s[i:], "&&"):
			i += 2
			tokens = append(tokens, token{text: "and"})
		case strings.HasPrefix(s[i:], "||"):
			i += 2
			tokens = append(tokens, token{text: "or"})
		case b == '!' && !strings.HasPrefix(s[i:], "!="):
			i++
			tokens = append(tokens, token{text: "not"})
		case strings.IndexByte("(){}", b) >= 0:
			i++
			tokens = append(tokens, token{text: string(b)})
		default:
			return nil, false
		}
	}
	return tokens, true
}

type parser struct {
	tokens []token
	depth  int
}

// take removes the next token when it is text and no string.
func (p *parser) take(text string) bool {
	if len(p.tokens) == 0 || p.tokens[0].quoted || p.tokens[0].text != text {
		return false
	}
	p.tokens = p.tokens[1:]
	return true
}

func (p *parser) next() token {
	if len(p.tokens) == 0 {
		return token{}
	}
	t := p.tokens[0]
	p.tokens = p.tokens[1:]
	return t
}

// match reads conditions joined by one word. Another one inside parentheses would be a match of matches.
func (p *parser) match() (Match, bool) {
	m, ok := p.unit()
	for ok {
		anyOf := false
		switch {
		case p.take("and"):
		case p.take("or"):
			anyOf = true
		default:
			return m, true
		}
		var next Match
		if next, ok = p.unit(); !ok {
			break
		}
		if len(m.Conditions) > 1 && m.Any != anyOf || len(next.Conditions) > 1 && next.Any != anyOf {
			return m, false
		}
		m = Match{Any: anyOf, Conditions: append(m.Conditions, next.Conditions...)}
	}
	return m, false
}

// unit reads a condition, or a match in parentheses.
func (p *parser) unit() (Match, bool) {
	if p.depth++; p.depth > 50 {
		return Match{}, false
	}
	defer func() { p.depth-- }()
	if p.take("not") {
		m, ok := p.unit()
		if !ok || len(m.Conditions) != 1 {
			return m, false
		}
		m.Conditions[0].Not = !m.Conditions[0].Not
		return m, true
	}
	if p.take("(") {
		m, ok := p.match()
		return m, ok && p.take(")")
	}
	c, ok := p.condition()
	return Match{Conditions: []Condition{c}}, ok
}

func (p *parser) condition() (Condition, bool) {
	many := p.take("any") && p.take("(")
	name := p.next()
	i := slices.IndexFunc(selectors, func(s selector) bool {
		return name.text != "" && (s.name == name.text || s.old == name.text)
	})
	if i < 0 || name.quoted || selectors[i].many != many || many && !p.take("[*]") {
		return Condition{}, false
	}
	s := selectors[i]
	c := Condition{Kind: s.kind}
	value := func() bool {
		t := p.next()
		if t.quoted == s.number {
			return false
		}
		if _, err := strconv.ParseUint(t.text, 10, 63); s.number && err != nil {
			return false
		}
		c.Values = append(c.Values, t.text)
		return true
	}
	switch {
	case p.take("=="):
		if !value() {
			return c, false
		}
	case p.take("in"):
		if !p.take("{") {
			t := p.next()
			id, ok := strings.CutPrefix(t.text, "$")
			if !ok || t.quoted || id == "" || s.list == "" {
				return c, false
			}
			c.Kind, c.Values = s.list, []string{id}
			break
		}
		for !p.take("}") {
			if !value() {
				return c, false
			}
		}
		if len(c.Values) == 0 {
			return c, false
		}
	default:
		return c, false
	}
	return c, !many || p.take(")")
}
