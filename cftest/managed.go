package cftest

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// managedRule is a rule of one of Cloudflare's rulesets.
type managedRule struct {
	id, action, description string
	off                     bool
	tags                    []string
	// threshold is that of the OWASP rule which acts on the sum of the others' scores.
	threshold int
}

// managedSet is one of Cloudflare's rulesets. The Free plan has only those with free.
type managedSet struct {
	id, name, description string
	free                  bool
	rules                 []managedRule
}

const (
	cloudflareSet = "efb7b8c949ac4650a09736fc376e9aee"
	owaspSet      = "4814384a9e5d4991b9815dcfc25d2f1f"
	freeSet       = "77454fe2d30c4220b5701f6fdfb893ba"
	managedPhase  = "http_request_firewall_managed"
)

// managedSets are as Cloudflare's documentation describes them, with a few of their rules.
var managedSets = []managedSet{
	{cloudflareSet, "Cloudflare Managed Ruleset", "Created by the Cloudflare security team, this ruleset is designed to provide fast and effective protection for all your applications. It is frequently updated to cover new vulnerabilities and reduce false positives.", false, []managedRule{
		{id: "3e4c1f0b7d5a49c28f16b0a9d2e7c455", action: "block", description: "SQLi - Comment, benchmark", tags: []string{"sqli"}},
		{id: "d9e350f1b72d4730899c8a420e48a85d", action: "block", description: "October CMS - File Inclusion", tags: []string{"file-inclusion", "october-cms"}},
		{id: "5de7edfa648c4d6891dc3e7f84534ffa", action: "log", description: "Anomaly:Header:User-Agent - Empty", off: true, tags: []string{"anomaly"}},
		{id: "7b3ec2c5fe0d4c0b8d3a1c5f6a9e2d14", action: "block", description: "Apache Struts - Remote Code Execution - CVE:CVE-2017-5638", tags: []string{"apache-struts", "cve-2017-5638", "rce"}},
		{id: "b0c5d1a27e8f4a639c1e7d4b6f2a8c90", action: "block", description: "Log4j - Remote Code Execution - CVE:CVE-2021-44228", tags: []string{"cve-2021-44228", "log4j", "rce"}},
		{id: "c41f7a9e3d2b4c58a6e0f1d8b5c73a26", action: "managed_challenge", description: "WordPress - Broken Access Control", tags: []string{"broken-access-control", "wordpress"}},
		{id: "e8a2d6c4b1f94073957d0c3e2f6b8a1d", action: "block", description: "WordPress - Dangerous File Upload", off: true, tags: []string{"file-upload", "wordpress"}},
		{id: "f2b6c8e0a4d14e2f8c7a9b3d5e1f0672", action: "block", description: "XSS, HTML Injection - Script Tag", tags: []string{"xss"}},
	}},
	{owaspSet, "Cloudflare OWASP Core Ruleset", "Cloudflare's implementation of the Open Web Application Security Project (OWASP) ModSecurity Core Rule Set.", false, []managedRule{
		{id: "1a5c9e3b7d2f4860b4c8a0e6f1d39572", action: "score", description: "920170: GET or HEAD Request with Body Content", tags: []string{"paranoia-level-1"}},
		{id: "2b6d0f4c8e3a4971a5d9b1f7a2e40683", action: "score", description: "942100: SQL Injection Attack Detected via libinjection", tags: []string{"attack-sqli", "paranoia-level-1"}},
		{id: "3c7e1a5d9f4b4a82b6e0c2a8b3f51794", action: "score", description: "941320: Possible XSS Attack Detected - HTML Tag Handler", tags: []string{"attack-xss", "paranoia-level-2"}},
		{id: "4d8f2b6e0a5c4b93a7f1d3b9c4a628a5", action: "score", description: "942421: Restricts special characters in cookies", tags: []string{"attack-sqli", "paranoia-level-3"}},
		{id: "5e9a3c7f1b6d4ca4b8a2e4c0d5b739b6", action: "score", description: "920274: Invalid character in request headers", tags: []string{"paranoia-level-4"}},
		{id: "6179ae15870a4bb7b2d480d4843b323c", action: "block", description: "949110: Inbound Anomaly Score Exceeded", threshold: 40},
	}},
	{freeSet, "Cloudflare Managed Free Ruleset", "Created by the Cloudflare security team, this ruleset provides protection for free zones", true, []managedRule{
		{id: "8f2a6c0d4e1b4f73b9d5a7c3e8f10246", action: "block", description: "Log4j - Remote Code Execution - CVE:CVE-2021-44228", tags: []string{"cve-2021-44228", "log4j"}},
		{id: "9a3b7d1e5f2c4084a0e6b8d4f9a21357", action: "block", description: "Shellshock - CVE:CVE-2014-6271", tags: []string{"cve-2014-6271", "shellshock"}},
	}},
}

func managedByID(id string) (managedSet, bool) {
	i := slices.IndexFunc(managedSets, func(m managedSet) bool { return m.id == id })
	if i < 0 {
		return managedSet{}, false
	}
	return managedSets[i], true
}

// managedDemo are the first zone's rules of the managed phase. Their IDs are fixed, so that those of all other data stay as they were.
func managedDemo() []map[string]any {
	rule := func(id, description, action, expression string, params map[string]any) map[string]any {
		return map[string]any{"id": id, "ref": id, "version": "2", "last_updated": demoTime, "enabled": true, "description": description, "action": action, "expression": expression, "action_parameters": params}
	}
	return []map[string]any{
		rule("0b1c2d3e4f5a46b7889910a1b2c3d4e5", "Payment provider's callbacks", "skip", `http.request.uri.path eq "/webhooks/payments" and ip.src in {198.51.100.64/28}`, map[string]any{"rules": map[string]any{cloudflareSet: []string{"3e4c1f0b7d5a49c28f16b0a9d2e7c455"}}}),
		rule("1c2d3e4f5a6b47c8990a21b2c3d4e5f6", "Execute the Cloudflare Managed Ruleset", "execute", "true", map[string]any{"id": cloudflareSet, "version": "latest", "overrides": map[string]any{
			"categories": []any{map[string]any{"category": "wordpress", "enabled": true}},
			"rules":      []any{map[string]any{"id": "f2b6c8e0a4d14e2f8c7a9b3d5e1f0672", "action": "log"}}}}),
		rule("2d3e4f5a6b7c48d9aa1b32c3d4e5f6a7", "Execute the OWASP ruleset", "execute", "true", map[string]any{"id": owaspSet, "version": "latest", "overrides": map[string]any{
			"categories": []any{map[string]any{"category": "paranoia-level-3", "enabled": false}, map[string]any{"category": "paranoia-level-4", "enabled": false}},
			"rules":      []any{map[string]any{"id": "6179ae15870a4bb7b2d480d4843b323c", "action": "managed_challenge", "score_threshold": 60}}}}),
	}
}

// checkManaged refuses a rule of the managed phase as Cloudflare would. Neither the wording nor the codes are in its documentation.
func checkManaged(plan string, fields map[string]any, others []map[string]any) *Response {
	no := func(code int, format string, args ...any) *Response {
		r := Refuse(http.StatusBadRequest, code, fmt.Sprintf(format, args...))
		return &r
	}
	params, _ := fields["action_parameters"].(map[string]any)
	switch fields["action"] {
	case "skip":
		if params["ruleset"] == nil && params["rulesets"] == nil && params["rules"] == nil {
			return no(20120, "rules[0].action_parameters: skip needs a ruleset, rulesets or rules")
		}
		return nil
	case "execute":
	default:
		return no(20119, "rules[0].action: %v is not allowed in the phase %s", fields["action"], managedPhase)
	}
	id, _ := params["id"].(string)
	set, ok := managedByID(id)
	switch {
	case !ok:
		return no(20122, "rules[0].action_parameters.id: could not find managed ruleset %q", id)
	case plan == "free" && !set.free:
		return no(20123, "the zone is not entitled to execute the managed ruleset %q", set.name)
	case slices.ContainsFunc(others, func(o map[string]any) bool {
		p, _ := o["action_parameters"].(map[string]any)
		return o["action"] == "execute" && p["id"] == id
	}):
		return no(20124, "the managed ruleset %q is executed by another rule of the zone", set.name)
	}
	overrides, _ := params["overrides"].(map[string]any)
	rules, _ := overrides["rules"].([]any)
	for _, r := range rules {
		change, _ := r.(map[string]any)
		if !slices.ContainsFunc(set.rules, func(m managedRule) bool { return m.id == change["id"] }) {
			return no(20125, "rules[0].action_parameters.overrides.rules: could not find rule %v in the managed ruleset", change["id"])
		}
		if action, ok := change["action"].(string); ok && !slices.Contains([]string{"block", "challenge", "js_challenge", "managed_challenge", "log"}, action) {
			return no(20126, "rules[0].action_parameters.overrides.rules: %q is not a valid action", action)
		}
	}
	return nil
}

// The ruleset against floods of HTTP requests, which runs in every zone, and the phase of what zones change about it.
const (
	ddosSet   = "4d21379b4f9f4bb088e0729962c8b3cf"
	ddosPhase = "ddos_l7"
)

// checkDDoS refuses a rule that changes the protection against floods as Cloudflare would. Neither the wording nor the codes are in its documentation.
func checkDDoS(plan string, fields map[string]any, others []map[string]any) *Response {
	no := func(code int, format string, args ...any) *Response {
		r := Refuse(http.StatusBadRequest, code, fmt.Sprintf(format, args...))
		return &r
	}
	params, _ := fields["action_parameters"].(map[string]any)
	overrides, _ := params["overrides"].(map[string]any)
	level, action := overrides["sensitivity_level"], overrides["action"]
	switch {
	case fields["action"] != "execute" || params["id"] != ddosSet:
		return no(20119, "rules[0].action: only the managed ruleset of the phase %s can be executed", ddosPhase)
	case plan != "enterprise" && (fields["expression"] != "true" || action == "log"):
		return no(20123, "the zone is not entitled to a custom expression or the log action in the phase %s", ddosPhase)
	case plan != "enterprise" && len(others) > 0:
		return no(50001, "exceeded the maximum number of rules in the phase %s: %d out of 1", ddosPhase, len(others)+1)
	case level != nil && !slices.Contains([]any{"default", "medium", "low", "eoff"}, level):
		return no(20126, "rules[0].action_parameters.overrides.sensitivity_level: %v is not a valid level", level)
	case action != nil && !slices.Contains([]any{"block", "managed_challenge", "challenge", "log"}, action):
		return no(20126, "rules[0].action_parameters.overrides.action: %v is not a valid action", action)
	}
	return nil
}

func (m managedSet) shown(rules bool) map[string]any {
	out := map[string]any{"id": m.id, "name": m.name, "description": m.description, "source": "firewall_managed", "kind": "managed", "version": "180", "last_updated": demoTime, "phase": managedPhase}
	if !rules {
		return out
	}
	list := make([]map[string]any, len(m.rules))
	for i, r := range m.rules {
		list[i] = map[string]any{"id": r.id, "version": "180", "action": r.action, "description": r.description, "last_updated": demoTime, "ref": strings.Repeat(r.id[:8], 4), "enabled": !r.off}
		if r.tags != nil {
			list[i]["categories"] = r.tags
		}
		if r.threshold > 0 {
			list[i]["score_threshold"] = r.threshold
		}
	}
	out["rules"] = list
	return out
}

// leakedData answers whether each zone looks for leaked passwords.
func leakedData(s *Server) {
	on := map[string]bool{}
	s.Handle("GET /zones/{zone}/leaked-credential-checks", func(r *Request) Response {
		return Result(map[string]any{"enabled": on[r.PathValue("zone")]})
	})
	s.Handle("POST /zones/{zone}/leaked-credential-checks", func(r *Request) Response {
		var in struct{ Enabled bool }
		r.Decode(&in)
		on[r.PathValue("zone")] = in.Enabled
		return Result(map[string]any{"enabled": in.Enabled})
	})
}
