package cftest

import (
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
)

func init() { services = append(services, tunnelsData) }

// TunnelID is the demo's tunnel into the office, which its Workers VPC services go through.
const TunnelID = "5f0b6a1e-2c74-4d8f-a3b1-9e6d7c8b5a42"

// tunnelServices are what a service starts with: the protocols the API's reference names, and cloudflared's own services.
var tunnelServices = []string{"http://", "https://", "unix:", "tcp://", "ssh://", "rdp://", "unix+tls:", "smb://", "http_status:", "hello_world", "hello-world", "bastion", "socks-proxy"}

// tunnelsData answers the account's tunnels, their connectors and configurations, and the zones their hostnames are in.
func tunnelsData(s *Server) {
	type tunnel struct {
		fields     map[string]any
		connectors []map[string]any
		config     json.RawMessage
		version    int
		secret     string
	}
	uuid := func() string {
		sum := sha256.Sum256([]byte(s.ID()))
		id := hex.EncodeToString(sum[:16])
		return id[:8] + "-" + id[8:12] + "-4" + id[13:16] + "-a" + id[17:20] + "-" + id[20:]
	}
	var tunnels []*tunnel
	add := func(name, status, source string, age time.Duration, config string) *tunnel {
		t := &tunnel{config: json.RawMessage("null"), secret: "ZGVtby1zZWNyZXQ=", fields: map[string]any{"id": uuid(), "account_tag": AccountID, "name": name, "status": status, "config_src": source,
			"remote_config": source == "cloudflare", "tun_type": "cfd_tunnel", "connections": []any{}, "created_at": demoTime.Add(-age), "deleted_at": nil, "metadata": map[string]any{}}}
		if config != "" {
			t.config, t.version = json.RawMessage(config), 7
		}
		tunnels = append(tunnels, t)
		return t
	}
	run := func(t *tunnel, version, arch, ip string, started time.Duration, colos ...string) {
		id := uuid()
		var conns []map[string]any
		for i, colo := range colos {
			n := uuid()
			conns = append(conns, map[string]any{"id": n, "uuid": n, "client_id": id, "client_version": version, "colo_name": colo, "origin_ip": ip, "is_pending_reconnect": false, "opened_at": demoTime.Add(-started + time.Duration(i)*time.Second)})
		}
		t.connectors = append(t.connectors, map[string]any{"id": id, "version": version, "arch": arch, "run_at": demoTime.Add(-started), "config_version": t.version, "features": []string{"ha-origin"}, "conns": conns})
	}
	day := 24 * time.Hour
	office := add("office-gateway", "healthy", "cloudflare", 420*day, `{"ingress":[
		{"hostname":"app.example.com","service":"http://localhost:8080","originRequest":{"connectTimeout":10,"httpHostHeader":"app.internal"}},
		{"hostname":"app.example.com","path":"^/api/","service":"https://localhost:8443","originRequest":{"noTLSVerify":true}},
		{"hostname":"git.example.com","service":"ssh://localhost:22","originRequest":{}},
		{"hostname":"*.preview.example.com","service":"http://preview-router.internal.example.net:9000","originRequest":{}},
		{"service":"http_status:404"}],"warp-routing":{"enabled":false},"originRequest":{"keepAliveTimeout":90}}`)
	office.fields["id"] = TunnelID
	run(office, "2026.11.1", "linux_amd64", "203.0.113.20", 12*day, "fra08", "fra13", "ams01", "ams04")
	run(office, "2026.11.1", "linux_amd64", "203.0.113.21", 3*day, "fra08", "fra10", "ams01", "ams07")
	lab := add("home-lab", "degraded", "cloudflare", 96*day, `{"ingress":[{"hostname":"photos.example.com","service":"http://localhost:2283","originRequest":{}},{"service":"http_status:404"}]}`)
	run(lab, "2026.8.0", "linux_arm64", "198.51.100.7", 9*time.Hour, "nrt05", "kix01")
	add("staging", "down", "cloudflare", 210*day, `{"ingress":[{"hostname":"staging.example.com","service":"http://localhost:3000","originRequest":{}},{"service":"http_status:404"}]}`)
	add("ci-runner", "inactive", "cloudflare", 2*day, "")
	vpn := add("legacy-vpn", "healthy", "local", 900*day, "")
	run(vpn, "2025.4.2", "darwin_arm64", "192.0.2.201", 41*day, "sjc05", "sjc08", "lax01", "lax09")

	// on answers with what do returns for the tunnel the path names.
	on := func(pattern string, do func(r *Request, t *tunnel) Response) {
		s.Handle(pattern, func(r *Request) Response {
			i := slices.IndexFunc(tunnels, func(t *tunnel) bool { return t.fields["id"] == r.PathValue("tunnel") })
			if i < 0 || r.PathValue("account") != AccountID {
				return Refuse(http.StatusNotFound, 1003, "Tunnel not found")
			}
			return do(r, tunnels[i])
		})
	}
	taken := func(name any) bool {
		return slices.ContainsFunc(tunnels, func(t *tunnel) bool { return t.fields["name"] == name })
	}
	duplicate := Refuse(http.StatusConflict, 1013, "You already have a tunnel with this name")
	// weak reports whether a tunnel's password is not 32 bytes or more in base64.
	weak := func(secret string) bool {
		data, err := base64.StdEncoding.DecodeString(secret)
		return err != nil || len(data) < 32
	}
	badSecret := Refuse(http.StatusBadRequest, 1004, "The tunnel secret must be at least 32 bytes, encoded in base64")

	s.Handle("GET /accounts/{account}/cfd_tunnel", func(r *Request) Response {
		list := []map[string]any{}
		if r.PathValue("account") == AccountID {
			for _, t := range tunnels {
				list = append(list, t.fields)
			}
		}
		return Page(r, list)
	})
	s.Handle("POST /accounts/{account}/cfd_tunnel", func(r *Request) Response {
		var in struct {
			Name      string `json:"name"`
			ConfigSrc string `json:"config_src"`
			Secret    string `json:"tunnel_secret"`
		}
		r.Decode(&in)
		switch {
		case in.Name == "":
			return Refuse(http.StatusBadRequest, 1004, "A tunnel needs a name")
		case in.Secret != "" && weak(in.Secret):
			return badSecret
		case taken(in.Name):
			return duplicate
		}
		t := add(in.Name, "inactive", cmp.Or(in.ConfigSrc, "local"), 0, "")
		t.fields["created_at"] = time.Now().UTC()
		return Result(t.fields)
	})
	const one = "/accounts/{account}/cfd_tunnel/{tunnel}"
	on("GET "+one, func(_ *Request, t *tunnel) Response { return Result(t.fields) })
	on("PATCH "+one, func(r *Request, t *tunnel) Response {
		var in struct {
			Name   string `json:"name"`
			Secret string `json:"tunnel_secret"`
		}
		r.Decode(&in)
		if in.Secret != "" && weak(in.Secret) {
			return badSecret
		}
		if in.Name != "" && in.Name != t.fields["name"] {
			if taken(in.Name) {
				return duplicate
			}
			t.fields["name"] = in.Name
		}
		if in.Secret != "" {
			t.secret = in.Secret
		}
		return Result(t.fields)
	})
	on("DELETE "+one, func(_ *Request, t *tunnel) Response {
		if len(t.connectors) > 0 {
			return Refuse(http.StatusBadRequest, 1022, "Cannot delete tunnel because it has active connections")
		}
		tunnels = slices.DeleteFunc(tunnels, func(o *tunnel) bool { return o == t })
		return Result(t.fields)
	})
	on("GET "+one+"/token", func(_ *Request, t *tunnel) Response {
		token, _ := json.Marshal(map[string]any{"a": AccountID, "t": t.fields["id"], "s": t.secret})
		return Result(base64.StdEncoding.EncodeToString(token))
	})
	on("GET "+one+"/connections", func(r *Request, t *tunnel) Response { return Page(r, t.connectors) })
	on("DELETE "+one+"/connections", func(_ *Request, t *tunnel) Response {
		if len(t.connectors) > 0 {
			t.connectors, t.fields["status"] = nil, "down"
		}
		return Result(nil)
	})
	config := func(t *tunnel) Response {
		return Result(map[string]any{"tunnel_id": t.fields["id"], "account_id": AccountID, "source": t.fields["config_src"], "version": t.version, "config": t.config, "created_at": demoTime})
	}
	on("GET "+one+"/configurations", func(_ *Request, t *tunnel) Response { return config(t) })
	on("PUT "+one+"/configurations", func(r *Request, t *tunnel) Response {
		var in struct {
			Config json.RawMessage `json:"config"`
		}
		r.Decode(&in)
		var rules struct {
			Ingress []struct{ Hostname, Path, Service string } `json:"ingress"`
		}
		_ = json.Unmarshal(in.Config, &rules)
		for _, rule := range rules.Ingress {
			if known := slices.ContainsFunc(tunnelServices, func(p string) bool { return strings.HasPrefix(rule.Service, p) }); !known {
				return Refuse(http.StatusBadRequest, 1056, "Bad Configuration: "+strconv.Quote(rule.Service)+" is no service")
			}
		}
		if n := len(rules.Ingress); n == 0 || rules.Ingress[n-1].Hostname != "" || rules.Ingress[n-1].Path != "" {
			return Refuse(http.StatusBadRequest, 1056, "Bad Configuration: The last ingress rule must match all URLs (i.e. it should not have a hostname or path filter)")
		}
		t.config, t.version = in.Config, t.version+1
		return config(t)
	})

	on("POST "+one+"/management", func(r *Request, t *tunnel) Response {
		var in struct {
			Resources []string `json:"resources"`
		}
		if r.Decode(&in); !slices.Equal(in.Resources, []string{"logs"}) {
			return Refuse(http.StatusBadRequest, 1004, "A management token needs the resources it is for")
		}
		token := "demo-management-" + s.ID()
		s.grants[token] = "/logs/" + t.fields["id"].(string)
		return Result(token)
	})
	s.connectorLogs = func(tunnelID, connectorID string) (stream, error) {
		for _, t := range tunnels {
			for _, c := range t.connectors {
				if t.fields["id"] == tunnelID && (connectorID == "" || c["id"] == connectorID) {
					return &tunnelLog{closed: make(chan struct{})}, nil
				}
			}
		}
		return nil, &socket.StatusError{Status: 530, Err: errors.New("expected handshake response status code 101 but got 530")}
	}

	tunnelNetworks(s, uuid, func(id any) (string, bool) {
		i := slices.IndexFunc(tunnels, func(t *tunnel) bool { return t.fields["id"] == id })
		if i < 0 {
			return "", false
		}
		return tunnels[i].fields["name"].(string), true
	}, office.fields["id"], vpn.fields["id"])
}
