package cftest

// services are what each service's file adds to Demo.
var services []func(s *Server)

// Demo returns a server with an account of a small company: a few zones, Workers, storage and tunnels.
func Demo() *Server {
	s := New()
	for _, add := range services {
		add(s)
	}
	return s
}
