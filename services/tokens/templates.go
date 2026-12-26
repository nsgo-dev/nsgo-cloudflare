package tokens

import "slices"

// Template is a set of permissions to start a token from, one of those Cloudflare's dashboard and documentation name.
type Template string

const (
	EditDNS           Template = "edit-dns"
	EditWorkers       Template = "edit-workers"
	EditLoadBalancing Template = "edit-load-balancing"
	WordPress         Template = "wordpress"
	ReadAnalytics     Template = "read-analytics"
	ReadBilling       Template = "read-billing"
	// ReadAll gives every permission to read there is.
	ReadAll Template = "read-all"
	// CreateTokens lets a token make others, which only a user's can.
	CreateTokens Template = "create-tokens"
)

// Templates are all of them, the ones for everyday work first.
var Templates = []Template{EditDNS, EditWorkers, EditLoadBalancing, WordPress, ReadAnalytics, ReadBilling, ReadAll, CreateTokens}

// need is a permission of a template. Cloudflare writes the same group as "DNS Write" and as "DNS Edit", so its product and level tell it.
type need struct {
	scope, product string
	level          Level
	// also is what else the product is called.
	also string
}

// needs are the templates' permissions as developers.cloudflare.com/fundamentals/api/reference/template lists them, but for ReadAll's.
var needs = map[Template][]need{
	EditDNS: {{scope: ScopeZone, product: "DNS", level: Edit}},
	EditWorkers: {{scope: ScopeAccount, product: "Workers Scripts", level: Edit}, {scope: ScopeAccount, product: "Workers KV Storage", level: Edit}, {scope: ScopeAccount, product: "Workers R2 Storage", level: Edit}, {scope: ScopeAccount, product: "Workers Tail", level: Read},
		{scope: ScopeAccount, product: "Account Settings", level: Read}, {scope: ScopeZone, product: "Workers Routes", level: Edit}, {scope: ScopeUser, product: "User Details", level: Read}, {scope: ScopeUser, product: "Memberships", level: Read, also: "User Memberships"}},
	EditLoadBalancing: {{scope: ScopeAccount, product: "Load Balancing: Monitors and Pools", level: Edit}, {scope: ScopeZone, product: "Load Balancers", level: Edit}},
	WordPress: {{scope: ScopeAccount, product: "Account Settings", level: Read}, {scope: ScopeZone, product: "Analytics", level: Read}, {scope: ScopeZone, product: "Zone", level: Read}, {scope: ScopeZone, product: "Zone Settings", level: Edit},
		{scope: ScopeZone, product: "DNS", level: Read}, {scope: ScopeZone, product: "Cache Purge"}},
	ReadAnalytics: {{scope: ScopeZone, product: "Analytics", level: Read}, {scope: ScopeZone, product: "Logs", level: Read}},
	ReadBilling:   {{scope: ScopeAccount, product: "Billing", level: Read}},
	CreateTokens:  {{scope: ScopeUser, product: "API Tokens", level: Edit}},
}

// wide are the templates that Cloudflare gives for all accounts and all zones.
var wide = []Template{ReadBilling, WordPress, ReadAll}

// Grants returns what t gives a token of owner, of the groups known, which Client.Groups returns, and the names of the permissions that are not among them. A Grant that Cloudflare does not give for all accounts or zones is Chosen and without IDs, which are the caller's to choose, but for the account's of an account's token.
func (t Template) Grants(owner Owner, known []Group) (grants []Grant, missing []string) {
	for _, scope := range Scopes {
		g := Grant{Scope: scope, Reach: Chosen}
		for _, group := range known {
			product, level := group.Product()
			if t == ReadAll && level == Read && slices.Contains(group.Scopes, scope) {
				g.Groups = append(g.Groups, group)
			}
			if slices.ContainsFunc(needs[t], func(n need) bool {
				return n.scope == scope && n.level == level && (n.product == product || n.also != "" && n.also == product) && slices.Contains(group.Scopes, scope)
			}) {
				g.Groups = append(g.Groups, group)
			}
		}
		for _, n := range needs[t] {
			if n.scope == scope && !slices.ContainsFunc(g.Groups, func(have Group) bool {
				product, _ := have.Product()
				return product == n.product || n.also != "" && n.also == product
			}) {
				missing = append(missing, n.name())
			}
		}
		if len(g.Groups) == 0 {
			continue
		}
		all := slices.Contains(wide, t) && scope != ScopeUser
		switch {
		case all && owner == User:
			g.Reach = Every
		case all && scope == ScopeZone:
			g.Reach, g.IDs = Within, []string{owner.AccountID}
		case owner != User && scope == ScopeAccount:
			g.IDs = []string{owner.AccountID}
		}
		grants = append(grants, g)
	}
	return grants, missing
}

func (n need) name() string {
	return n.product + map[Level]string{Read: " Read", Edit: " Write"}[n.level]
}
