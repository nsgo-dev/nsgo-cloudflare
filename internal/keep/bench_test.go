package keep_test

import (
	"encoding/json"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/keep"
)

func BenchmarkKeepObjectExtractAndSettings(b *testing.B) {
	raw := []byte(`{
		"id": "policy-001",
		"name": "Block malware domains",
		"description": "Blocks known malicious hosts across all offices",
		"action": "block",
		"enabled": true,
		"precedence": 1000,
		"traffic": "any(dns.security_category[*] in {80 83})",
		"identity": "identity.email matches \"@example.com$\"",
		"device_posture": "",
		"read_only": false,
		"warning_status": "",
		"filters": ["dns"],
		"created_at": "2026-12-01T09:30:00Z",
		"updated_at": "2026-12-02T10:15:00Z",
		"schedule": {"time_zone": "UTC", "mon": "09:00-17:00"},
		"rule_settings": {
			"block_page_enabled": true,
			"block_reason": "Security policy",
			"biso_admin_controls": {"dcp": false, "dd": false, "dk": false},
			"add_headers": {"X-Policy": ["strict", "v2"]}
		}
	}`)
	var obj keep.Object
	if err := json.Unmarshal(raw, &obj); err != nil {
		b.Fatal(err)
	}
	but := []string{"id", "name", "description", "action", "enabled", "precedence", "traffic", "identity", "device_posture", "read_only", "warning_status", "filters", "created_at", "updated_at", "rule_settings"}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = obj.Text("id")
		_ = obj.Text("name")
		_ = obj.Text("description")
		_ = obj.Text("action")
		_ = obj.Flag("enabled")
		_ = obj.Flag("read_only")
		_ = obj.Time("created_at")
		_ = obj.Time("updated_at")
		rule := obj.Object("rule_settings")
		_ = rule.Flag("block_page_enabled")
		_ = rule.Text("block_reason")
		s := obj.Settings("", but...)
		if len(s) == 0 {
			b.Fatal("expected settings")
		}
	}
}
