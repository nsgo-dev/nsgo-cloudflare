package access

import (
	"cmp"
	"slices"
)

// The protocols a SaaS application's service signs people in with.
const (
	OIDC = "oidc"
	SAML = "saml"
)

// scopes are what a service can learn of who signs in with OIDC. The first is not optional.
var scopes = []string{"openid", "email", "profile", "groups"}

const (
	withCode    = "authorization_code"
	withPKCE    = "authorization_code_with_pkce"
	withRefresh = "refresh_tokens"
)

// SignOn is how a service has Access sign people in: what it told Cloudflare, and what Cloudflare tells it.
type SignOn struct {
	// Protocol is OIDC or SAML. It stays once the application is made.
	Protocol string

	// Redirects are, for OIDC, the addresses Access may send people back to.
	Redirects []string
	// Scopes are what the service learns of them: "openid", "email", "profile" and "groups".
	Scopes []string
	// PKCE has the service prove that it is the one that asked.
	PKCE bool
	// Refresh lets the service renew a sign-in without the browser.
	Refresh bool
	// Launch is what the application's tile in the App Launcher opens.
	Launch string
	// ClientID is the service's name at Access, and Secret its password, which only CreateApp's answer has.
	ClientID, Secret string

	// EntityID and Consumer are, for SAML, the service's name and the address it takes assertions at.
	EntityID, Consumer string
	// NameID is what an assertion calls who signs in: "email", or "id" for Cloudflare's ID of the user.
	NameID string
	// Endpoint is where the service sends people, Issuer what Access calls itself, and PublicKey proves its assertions.
	Endpoint, Issuer, PublicKey string
	fields                      fields
}

// shownSignOn are the fields SignOn holds, or that nobody has to read.
var shownSignOn = []string{"auth_type", "redirect_uris", "scopes", "grant_types", "app_launcher_url", "client_id", "client_secret", "sp_entity_id", "consumer_service_url", "name_id_format", "sso_endpoint", "idp_entity_id", "public_key", "created_at", "updated_at"}

func signOnOf(f fields) SignOn {
	s := SignOn{fields: f}
	if f == nil {
		return s
	}
	f.get("auth_type", &s.Protocol)
	// Applications from before OIDC do not say.
	s.Protocol = cmp.Or(s.Protocol, SAML)
	f.get("redirect_uris", &s.Redirects)
	f.get("scopes", &s.Scopes)
	f.get("app_launcher_url", &s.Launch)
	f.get("client_id", &s.ClientID)
	f.get("sp_entity_id", &s.EntityID)
	f.get("consumer_service_url", &s.Consumer)
	f.get("name_id_format", &s.NameID)
	f.get("sso_endpoint", &s.Endpoint)
	f.get("idp_entity_id", &s.Issuer)
	f.get("public_key", &s.PublicKey)
	grants := s.grantsNow()
	s.PKCE, s.Refresh = slices.Contains(grants, withPKCE), slices.Contains(grants, withRefresh)
	return s
}

// takeSecret moves the client secret out of the answer, which is kept.
func (s *SignOn) takeSecret() {
	s.fields.get("client_secret", &s.Secret)
	delete(s.fields, "client_secret")
}

func (s SignOn) grantsNow() []string {
	var list []string
	s.fields.get("grant_types", &list)
	return list
}

// grants are the flows for s, among them those that no field here is about.
func (s SignOn) grants() []string {
	list := s.grantsNow()
	turn := func(on bool, name, instead string) {
		if on == slices.Contains(list, name) && (instead == "" || len(list) > 0) {
			return
		}
		list = slices.DeleteFunc(list, func(g string) bool { return g == name || g == instead })
		if !on {
			name = instead
		}
		if name != "" {
			list = append(list, name)
		}
	}
	turn(s.PKCE, withPKCE, withCode)
	turn(s.Refresh, withRefresh, "")
	return list
}

// body is s as Cloudflare takes it.
func (s SignOn) body() fields {
	f := s.fields.writable("client_secret", "created_at", "updated_at")
	if _, said := f["auth_type"]; said || s.fields == nil {
		f.set("auth_type", s.Protocol)
	}
	if s.Protocol == OIDC {
		f.set("redirect_uris", append([]string{}, s.Redirects...))
		f.set("scopes", append([]string{}, s.Scopes...))
		f.set("grant_types", s.grants())
		f.setOrDrop("app_launcher_url", s.Launch)
		return f
	}
	f.set("sp_entity_id", s.EntityID)
	f.set("consumer_service_url", s.Consumer)
	f.setOrDrop("name_id_format", s.NameID)
	return f
}

// provider is the address at which Access serves OIDC to the service clientID, empty without a Domain or an ID. The others follow it.
func (o Organization) provider(clientID string) string {
	if o.Domain == "" || clientID == "" {
		return ""
	}
	return "https://" + o.Domain + "/cdn-cgi/access/sso/oidc/" + clientID
}
