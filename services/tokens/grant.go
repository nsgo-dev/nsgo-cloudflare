package tokens

import (
	"net/netip"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
)

// The kinds of resource a permission group can be for. Cloudflare has more, such as single Workers and R2 buckets, whose policies Grant does not hold.
const (
	ScopeUser    = "com.cloudflare.api.user"
	ScopeAccount = "com.cloudflare.api.account"
	ScopeZone    = "com.cloudflare.api.account.zone"
)

// Scopes are the kinds of resource Grant holds.
var Scopes = []string{ScopeAccount, ScopeZone, ScopeUser}

// Reach is how many of a scope's resources a Grant is about.
type Reach string

const (
	// Every is all accounts, or all zones of all accounts.
	Every Reach = "every"
	// Within is all zones of the accounts in IDs.
	Within Reach = "within"
	// Chosen is the accounts, the zones or the user in IDs.
	Chosen Reach = "chosen"
)

// Grant is a policy in the form most have: it allows groups of one scope on all or some resources of that scope.
type Grant struct {
	Scope  string
	Groups []Group
	Reach  Reach
	IDs    []string
}

// Policy is g as Cloudflare has it.
func (g Grant) Policy() Policy {
	p := Policy{Groups: g.Groups}
	if g.Reach == Every {
		p.Resources = []Resource{{Name: g.Scope + ".*", Access: "*"}}
		return p
	}
	for _, id := range g.IDs {
		r := Resource{Name: g.Scope + "." + id, Access: "*"}
		if g.Reach == Within {
			r = Resource{Name: g.Scope + ".*", In: ScopeAccount + "." + id, Access: "*"}
		}
		p.Resources = append(p.Resources, r)
	}
	return p
}

// kindOf splits a resource's name into its scope and its ID, which is "*" for all. Names of other kinds have no scope.
func kindOf(name string) (scope, id string) {
	// A zone's name starts as an account's does.
	for _, s := range []string{ScopeZone, ScopeAccount, ScopeUser} {
		if id, ok := strings.CutPrefix(name, s+"."); ok && id != "" && !strings.Contains(id, ".") {
			return s, id
		}
	}
	return "", ""
}

// GrantOf returns p as a Grant, and false for one that says what Grant cannot: a denial, resources of several kinds, or groups not among known, whose scopes decide what they are for.
func GrantOf(p Policy, known []Group) (Grant, bool) {
	g := Grant{}
	if p.Deny || len(p.extraFields()) > 0 || len(p.Resources) == 0 || len(p.Groups) == 0 {
		return g, false
	}
	for i, r := range p.Resources {
		scope, id := kindOf(r.Name)
		reach := Chosen
		if id == "*" {
			reach = Every
		}
		if r.In != "" {
			account, in := kindOf(r.In)
			if account != ScopeAccount || in == "*" || scope != ScopeZone || id != "*" {
				return g, false
			}
			reach, id = Within, in
		}
		if scope == "" || r.Access != "*" || i > 0 && (scope != g.Scope || reach != g.Reach || reach == Every) {
			return g, false
		}
		g.Scope, g.Reach = scope, reach
		if reach != Every {
			g.IDs = append(g.IDs, id)
		}
	}
	for _, have := range p.Groups {
		i := slices.IndexFunc(known, func(k Group) bool { return k.ID == have.ID && slices.Contains(k.Scopes, g.Scope) })
		if i < 0 {
			return g, false
		}
		g.Groups = append(g.Groups, known[i])
	}
	return g, true
}

// Level is what a permission group lets a token do with its product.
type Level string

const (
	Read Level = "Read"
	Edit Level = "Edit"
	// Allowed is for a group whose name says it all, such as "Cache Purge".
	Allowed Level = ""
)

// Product splits a group's name into what it is about and how much of it: "DNS Write" is Edit of "DNS".
func (g Group) Product() (string, Level) {
	for end, level := range map[string]Level{" Read": Read, " Write": Edit, " Edit": Edit} {
		if name, ok := strings.CutSuffix(g.Name, end); ok && name != "" {
			return name, level
		}
	}
	return g.Name, Allowed
}

// CleanRange returns an IP address or a range of them as Cloudflare takes it, a single address with its whole length, and false for what is neither.
func CleanRange(s string) (string, bool) {
	s = strings.TrimSpace(input.Narrow(s))
	if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
		return netip.PrefixFrom(a, a.BitLen()).String(), true
	}
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.String(), true
	}
	return s, false
}
