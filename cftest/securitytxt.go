package cftest

import (
	"net/http"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, securityTxtData) }

// securityTxtData answers the zones' security.txt, which the first zone has. Neither what Cloudflare answers for a zone without one nor its refusals are in its documentation.
func securityTxtData(s *Server) {
	files := map[string]map[string]any{ZoneID: {
		"enabled": true, "contact": []any{"mailto:security@example.com", "https://example.com/report"}, "expires": demoTime.AddDate(0, 5, 0).Format(time.RFC3339), "preferred_languages": "en, ja",
		"policy": []any{"https://example.com/disclosure"}, "encryption": []any{"https://example.com/pgp-key.txt"}, "acknowledgments": []any{"https://example.com/thanks"}}}
	const path = " /zones/{zone}/security-center/securitytxt"
	s.Handle("GET"+path, func(r *Request) Response {
		if file := files[r.PathValue("zone")]; file != nil {
			return Result(file)
		}
		return Result(map[string]any{})
	})
	s.Handle("PUT"+path, func(r *Request) Response {
		no := func(message string) Response { return Refuse(http.StatusBadRequest, 10400, message) }
		var in map[string]any
		r.Decode(&in)
		if len(r.Body) > 2048 {
			return no("security.txt is larger than 2048 bytes")
		}
		contact, _ := in["contact"].([]any)
		if len(contact) == 0 || slices.ContainsFunc(contact, func(c any) bool { a, _ := c.(string); return !strings.Contains(a, ":") }) {
			return no("contact: at least one URI is required")
		}
		expires, _ := in["expires"].(string)
		if _, err := time.Parse(time.RFC3339, expires); err != nil {
			return no("expires: must be a date and time as in RFC 3339")
		}
		files[r.PathValue("zone")] = in
		return Result(in)
	})
	s.Handle("DELETE"+path, func(r *Request) Response {
		delete(files, r.PathValue("zone"))
		return Result(nil)
	})
}
