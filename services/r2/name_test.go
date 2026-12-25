package r2

import (
	"strings"
	"testing"
)

// TestFileName offers a name that reads as it is: marks that turn the writing hide what kind of file it is.
func TestFileName(t *testing.T) {
	for key, want := range map[string]string{
		"docs/invoice\u202egnp.exe": "invoice_gnp.exe", "a\nb\u2066c\u2069.txt": "a_b_c_.txt", "docs/..": "object", "...": "object", "site/.env": ".env", " report.pdf. ": "report.pdf", "../../x": "x", "robots.txt": "robots.txt",
		strings.Repeat("長", 300) + ".json": strings.Repeat("長", 65) + ".json", strings.Repeat("a", 300): strings.Repeat("a", 200), "a." + strings.Repeat("b", 300): "a." + strings.Repeat("b", 198),
	} {
		if got := fileName(key); got != want {
			t.Errorf("fileName(%q) = %q, not %q", key, got, want)
		}
	}
}
