package cftest

// services are what each service's file adds to Demo.
var services []func(s *Server)

// Demo returns a server with an account of a small company: a few zones, Workers, storage and tunnels.
func Demo() *Server {
	s := New()
	s.Handle("GET /accounts", func(r *Request) Response {
		return Page(r, []map[string]any{{"id": AccountID, "name": "Acme Labs", "type": "standard"}, {"id": "f037e56e89293a057740de681ac9abbe", "name": "Side Projects", "type": "standard"}})
	})
	for _, add := range services {
		add(s)
	}
	return s
}
