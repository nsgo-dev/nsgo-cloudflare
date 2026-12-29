// Package hyperdrive shows and changes an account's Hyperdrive configurations, which pool and cache the queries Workers send to a PostgreSQL or MySQL database: Client for a program's own use, View for an app's screen.
package hyperdrive

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	cfhyperdrive "github.com/cloudflare/cloudflare-go/v7/hyperdrive"
	cfmtls "github.com/cloudflare/cloudflare-go/v7/mtls_certificates"
	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Kind is the protocol a database speaks.
type Kind string

const (
	Postgres Kind = "postgres"
	MySQL    Kind = "mysql"
)

// Name is what the database calls itself.
func (k Kind) Name() string {
	switch k {
	case Postgres:
		return "PostgreSQL"
	case MySQL:
		return "MySQL"
	}
	return string(k)
}

// Port is the one databases of this kind listen on.
func (k Kind) Port() int {
	if k == MySQL {
		return 3306
	}
	return 5432
}

// Origin is where the database is: at Host and Port on the public internet; at Host, the hostname of a Cloudflare Tunnel, behind Access when AccessClientID is set; or behind a Workers VPC service when Service is. Cloudflare takes it whole or not at all.
type Origin struct {
	Host string
	// Port is 0 where a tunnel or a service knows it.
	Port int
	// AccessClientID is the ID of the Access service token Hyperdrive shows.
	AccessClientID string
	// Service is the ID of a Workers VPC service.
	Service string
}

// Address is the origin on one line.
func (o Origin) Address() string {
	switch {
	case o.Service != "":
		return o.Service
	case o.Port == 0:
		return o.Host
	}
	return net.JoinHostPort(o.Host, strconv.Itoa(o.Port))
}

const (
	// MaxAge is the longest Cloudflare keeps an answer.
	MaxAge = time.Hour
	// DefaultMaxAge and DefaultStale are Cloudflare's own times, which its answers leave out.
	DefaultMaxAge = 60 * time.Second
	DefaultStale  = 15 * time.Second
	// MinConnections is the smallest ConnectionLimit. The largest depends on the account's plan and its agreement with Cloudflare.
	MinConnections = 5
	// MaxPort is the last port there is.
	MaxPort = 65535
)

// Caching is how long the answers to read queries are kept, in whole seconds.
type Caching struct {
	Off bool
	// MaxAge is how long an answer is served, and Stale how much longer while a new one is on its way.
	MaxAge, Stale time.Duration
}

// TLSMode is how much of the database's certificate Hyperdrive checks. MySQL's own names for the modes are used in requests only.
type TLSMode string

const (
	// TLSRequire checks the certificate against the public authorities, VerifyCA against TLS.CA, and VerifyFull its hostname as well.
	TLSRequire TLSMode = "require"
	VerifyCA   TLSMode = "verify-ca"
	VerifyFull TLSMode = "verify-full"
)

// NeedsCA reports whether the mode needs a certificate authority, which the others must not have.
func (m TLSMode) NeedsCA() bool { return m == VerifyCA || m == VerifyFull }

// mysqlModes are MySQL's names of the modes.
var mysqlModes = map[TLSMode]string{TLSRequire: "REQUIRED", VerifyCA: "VERIFY_CA", VerifyFull: "VERIFY_IDENTITY"}

// wire is the mode as Cloudflare names it for databases of kind k.
func (m TLSMode) wire(k Kind) string {
	if name := mysqlModes[m]; k == MySQL && name != "" {
		return name
	}
	return string(m)
}

func tlsModeOf(wire string) TLSMode {
	for m, name := range mysqlModes {
		if strings.EqualFold(name, wire) {
			return m
		}
	}
	return cmp.Or(TLSMode(wire), TLSRequire)
}

// TLS is how the connection to the database is secured. The certificates are IDs of ones uploaded to the account and enabled for Hyperdrive.
type TLS struct {
	Mode TLSMode
	// CA signed the database's certificate, and Client is what Hyperdrive shows the database; both may be empty.
	CA, Client string
}

// PlanetScale is the database of a configuration whose credentials Cloudflare made and keeps.
type PlanetScale struct{ Organization, Database, Branch string }

// Config is a Hyperdrive configuration. It never holds the password or another secret, so it can be logged.
type Config struct {
	ID       string
	Name     string
	Kind     Kind
	Origin   Origin
	Database string
	User     string
	Caching  Caching
	TLS      TLS
	// ConnectionLimit is about how many connections Hyperdrive opens to the database, 0 for the plan's own number.
	ConnectionLimit int
	// PlanetScale is set for a configuration made in Cloudflare's dashboard from an integration, whose Kind, Origin, Database and User are not changed here.
	PlanetScale       PlanetScale
	Created, Modified time.Time
	// Restarted is when someone last restarted the pool, zero when nobody has.
	Restarted time.Time
}

// Managed reports whether Cloudflare keeps the credentials itself.
func (c Config) Managed() bool { return c.PlanetScale != PlanetScale{} }

// WranglerJSON and WranglerTOML bind the configuration to a Worker as env.HYPERDRIVE, in the two forms of Wrangler's file.
func (c Config) WranglerJSON() string {
	return `{
  "hyperdrive": [
    {
      "binding": "HYPERDRIVE",
      "id": "` + c.ID + `"
    }
  ]
}`
}

func (c Config) WranglerTOML() string {
	return "[[hyperdrive]]\nbinding = \"HYPERDRIVE\"\nid = \"" + c.ID + `"`
}

// Secrets are what Cloudflare takes and never gives back. Empty ones stay as they are.
type Secrets struct {
	Password string
	// AccessClientSecret belongs to Origin.AccessClientID.
	AccessClientSecret string
}

// ErrURL is a connection string ParseURL cannot read. It says nothing of the string, which has a password.
var ErrURL = errors.New("hyperdrive: not a connection string like postgres://user:password@host:5432/database")

// ParseURL reads a connection string: the kind, origin, database and user of a Config, and the password. Its parameters are left out, since Hyperdrive always uses TLS.
func ParseURL(text string) (Config, Secrets, error) {
	u, err := url.Parse(strings.Trim(strings.TrimSpace(text), `"'`))
	if err != nil {
		return Config{}, Secrets{}, ErrURL
	}
	c := Config{Database: strings.TrimPrefix(u.Path, "/"), User: u.User.Username()}
	switch u.Scheme {
	case "postgres", "postgresql":
		c.Kind = Postgres
	case "mysql":
		c.Kind = MySQL
	default:
		return Config{}, Secrets{}, ErrURL
	}
	c.Origin = Origin{Host: u.Hostname(), Port: c.Kind.Port()}
	if u.Port() != "" {
		c.Origin.Port, _ = strconv.Atoi(u.Port())
	}
	if c.Origin.Host == "" || c.Database == "" || c.User == "" || c.Origin.Port < 1 || c.Origin.Port > MaxPort {
		return Config{}, Secrets{}, ErrURL
	}
	password, _ := u.User.Password()
	return c, Secrets{Password: password}, nil
}

// Certificate is one uploaded to the account, for TLS.
type Certificate struct {
	ID, Name string
	// CA is whether it is an authority's, and otherwise a client's.
	CA      bool
	Expires time.Time
}

// Upload is a certificate to upload: one authority's that signed databases' certificates, or a client's with the authorities between, and its key.
type Upload struct {
	Name string
	CA   bool
	// PEM is the certificate, and Key a client's private key, which Cloudflare never gives back.
	PEM, Key string
}

var (
	// ErrCertificate says that Upload.PEM is not a certificate.
	ErrCertificate = errors.New("hyperdrive: not a certificate in PEM format")
	// ErrBundle says that Upload.PEM has several authorities, of which Hyperdrive takes one.
	ErrBundle = errors.New("hyperdrive: more than one certificate authority")
	// ErrKey says that Upload.Key is not the key of the certificate, or is locked with a password.
	ErrKey = errors.New("hyperdrive: not the private key of the certificate")
)

// Check says what Cloudflare would not take of the upload.
func (u Upload) Check() error {
	count := 0
	for rest := []byte(u.PEM); ; count++ {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			break
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil || block.Type != "CERTIFICATE" {
			return ErrCertificate
		}
	}
	switch {
	case count == 0:
		return ErrCertificate
	case u.CA && count > 1:
		return ErrBundle
	case !u.CA:
		if _, err := tls.X509KeyPair([]byte(u.PEM), []byte(u.Key)); err != nil {
			return ErrKey
		}
	}
	return nil
}

// Client reads and changes the configurations of accounts.
type Client struct {
	configs      *cfhyperdrive.ConfigService
	certificates *cfmtls.MTLSCertificateService
	enabled      *cfhyperdrive.MTLSService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{configs: cfhyperdrive.NewConfigService(s.Options()...), certificates: cfmtls.NewMTLSCertificateService(s.Options()...), enabled: cfhyperdrive.NewMTLSService(s.Options()...)}
}

// rawConfig decodes a configuration directly without the SDK's union reflection.
type rawConfig struct {
	ID, Name string
	Origin   struct {
		Scheme, Host, Database, User string
		Port                         int
		Service                      string `json:"service_id"`
		AccessClientID               string `json:"access_client_id"`
	}
	Caching struct {
		Disabled bool
		MaxAge   *int64 `json:"max_age"`
		Stale    *int64 `json:"stale_while_revalidate"`
	}
	TLS struct {
		Mode   string `json:"sslmode"`
		CA     string `json:"ca_certificate_id"`
		Client string `json:"mtls_certificate_id"`
	} `json:"mtls"`
	Integration struct {
		Organization string `json:"organization_name"`
		Database     string `json:"database_name"`
		Branch       string `json:"database_branch_name"`
	}
	Limit     int       `json:"origin_connection_limit"`
	Created   time.Time `json:"created_on"`
	Modified  time.Time `json:"modified_on"`
	Restarted time.Time `json:"restarted_on"`
}

func (r *rawConfig) config() Config {
	c := Config{ID: r.ID, Name: r.Name, Kind: Kind(r.Origin.Scheme), Origin: Origin{Host: r.Origin.Host, Port: r.Origin.Port, AccessClientID: r.Origin.AccessClientID, Service: r.Origin.Service}, Database: r.Origin.Database, User: r.Origin.User,
		Caching: Caching{Off: r.Caching.Disabled, MaxAge: DefaultMaxAge, Stale: DefaultStale}, TLS: TLS{Mode: tlsModeOf(r.TLS.Mode), CA: r.TLS.CA, Client: r.TLS.Client}, ConnectionLimit: r.Limit, PlanetScale: PlanetScale(r.Integration),
		Created: r.Created, Modified: r.Modified, Restarted: r.Restarted}
	if c.Kind == "postgresql" {
		c.Kind = Postgres
	}
	if c.Origin.Port == 0 && c.Origin.AccessClientID == "" && c.Origin.Service == "" {
		c.Origin.Port = c.Kind.Port()
	}
	if r.Caching.MaxAge != nil {
		c.Caching.MaxAge = time.Duration(*r.Caching.MaxAge) * time.Second
	}
	if r.Caching.Stale != nil {
		c.Caching.Stale = time.Duration(*r.Caching.Stale) * time.Second
	}
	return c
}

// List returns every configuration of the account, by name.
func (c *Client) List(ctx context.Context, accountID string) ([]Config, error) {
	var list []Config
	var seen map[string]struct{}
	for pageNum := int64(1); ; pageNum++ {
		var page struct {
			Result []rawConfig `json:"result"`
			Info   struct {
				TotalCount int   `json:"total_count"`
				TotalPages int64 `json:"total_pages"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.configs.List(ctx, cfhyperdrive.ConfigListParams{AccountID: sdk.String(accountID), Page: sdk.Int(pageNum), PerPage: sdk.Int(100)}, option.WithResponseBodyInto(&resp)); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]Config, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		added := 0
		for i := range page.Result {
			cfg := page.Result[i].config()
			if seen != nil {
				if _, dup := seen[cfg.ID]; dup {
					continue
				}
				seen[cfg.ID] = struct{}{}
			}
			list = append(list, cfg)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []Config{}
	}
	slices.SortStableFunc(list, func(a, b Config) int { return input.CompareFold(a.Name, b.Name) })
	return list, nil
}

// Get returns the configuration id.
func (c *Client) Get(ctx context.Context, accountID, id string) (Config, error) {
	var got struct {
		Result rawConfig `json:"result"`
	}
	var resp *http.Response
	if _, err := c.configs.Get(ctx, id, cfhyperdrive.ConfigGetParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp)); err != nil {
		return Config{}, err
	}
	if err := session.Read(resp, &got); err != nil {
		return Config{}, err
	}
	return got.Result.config(), nil
}

// Create adds the configuration, whose ID and times are ignored, with the secrets its origin needs. A MaxAge of 0 leaves the caching, and a ConnectionLimit of 0 the connections, to Cloudflare. Cloudflare connects to the database first, and refuses the configuration when it cannot.
func (c *Client) Create(ctx context.Context, accountID string, config Config, secrets Secrets) (Config, error) {
	type (
		body   = cfhyperdrive.ConfigNewParamsBodyHyperdriveHyperdriveConfigCreateWithOrigin
		origin = cfhyperdrive.ConfigNewParamsBodyHyperdriveHyperdriveConfigCreateWithOriginOrigin
		scheme = cfhyperdrive.ConfigNewParamsBodyHyperdriveHyperdriveConfigCreateWithOriginOriginScheme
		cached = cfhyperdrive.ConfigNewParamsBodyHyperdriveHyperdriveConfigCreateWithOriginCaching
		off    = cfhyperdrive.ConfigNewParamsBodyHyperdriveHyperdriveConfigCreateWithOriginCachingDisabled
		mtls   = cfhyperdrive.ConfigNewParamsBodyHyperdriveHyperdriveConfigCreateWithOriginMTLS
	)
	o := origin{Database: sdk.String(config.Database), User: sdk.String(config.User), Password: sdk.String(secrets.Password)}
	o.Scheme.Value, o.Scheme.Present = scheme(config.Kind), true
	switch at := config.Origin; {
	case at.Service != "":
		o.ServiceID = sdk.String(at.Service)
	case at.AccessClientID != "":
		o.Host, o.AccessClientID, o.AccessClientSecret = sdk.String(at.Host), sdk.String(at.AccessClientID), sdk.String(secrets.AccessClientSecret)
	default:
		o.Host, o.Port = sdk.String(at.Host), sdk.Int(int64(cmp.Or(at.Port, config.Kind.Port())))
	}
	b := body{Name: sdk.String(config.Name)}
	b.Origin.Value, b.Origin.Present = o, true
	if config.Caching.Off || config.Caching.MaxAge > 0 {
		k := cached{}
		k.Disabled.Value, k.Disabled.Present = off(config.Caching.Off), true
		if !config.Caching.Off {
			k.MaxAge, k.StaleWhileRevalidate = sdk.Int(seconds(config.Caching.MaxAge)), sdk.Int(seconds(config.Caching.Stale))
		}
		b.Caching.Value, b.Caching.Present = k, true
	}
	if t := config.TLS; t != (TLS{}) && t != (TLS{Mode: TLSRequire}) {
		m := mtls{Sslmode: sdk.String(cmp.Or(t.Mode, TLSRequire).wire(config.Kind))}
		if t.CA != "" {
			m.CACertificateID = sdk.String(t.CA)
		}
		if t.Client != "" {
			m.MTLSCertificateID = sdk.String(t.Client)
		}
		b.MTLS.Value, b.MTLS.Present = m, true
	}
	if config.ConnectionLimit > 0 {
		b.OriginConnectionLimit = sdk.Int(int64(config.ConnectionLimit))
	}
	var made struct {
		Result rawConfig `json:"result"`
	}
	if _, err := c.configs.New(ctx, cfhyperdrive.ConfigNewParams{AccountID: sdk.String(accountID), Body: b}, option.WithResponseBodyInto(&made), session.Once()); err != nil {
		return Config{}, err
	}
	return made.Result.config(), nil
}

func seconds(d time.Duration) int64 { return int64(d / time.Second) }

// ErrAccessSecret refuses a changed Origin behind Access without its secret: Cloudflare takes the two together, and does not say what the secret was.
var ErrAccessSecret = errors.New("hyperdrive: an origin behind Access is changed together with its client secret")

// Update reads the configuration again, has change edit it and sends what changed, so what was changed elsewhere in the meantime stays. Empty secrets stay as they are. An error of change saves nothing. Cloudflare connects to the database first when its origin or credentials change.
func (c *Client) Update(ctx context.Context, accountID, id string, secrets Secrets, change func(*Config) error) (Config, error) {
	old, err := c.Get(ctx, accountID, id)
	if err != nil {
		return Config{}, err
	}
	now := old
	if err := change(&now); err != nil {
		return Config{}, err
	}
	body := cfhyperdrive.ConfigEditParams{AccountID: sdk.String(accountID)}
	some := false
	if now.Name != old.Name {
		body.Name, some = sdk.String(now.Name), true
	}
	var o cfhyperdrive.ConfigEditParamsOrigin
	connects := false
	if now.Kind != old.Kind {
		o.Scheme.Value, o.Scheme.Present = cfhyperdrive.ConfigEditParamsOriginScheme(now.Kind), true
		connects = true
	}
	if now.Database != old.Database {
		o.Database, connects = sdk.String(now.Database), true
	}
	if now.User != old.User {
		o.User, connects = sdk.String(now.User), true
	}
	if secrets.Password != "" {
		o.Password, connects = sdk.String(secrets.Password), true
	}
	at := now.Origin
	if at != old.Origin || at.AccessClientID != "" && secrets.AccessClientSecret != "" {
		connects = true
		switch {
		case at.Service != "":
			o.ServiceID = sdk.String(at.Service)
		case at.AccessClientID != "":
			if secrets.AccessClientSecret == "" {
				return Config{}, ErrAccessSecret
			}
			o.Host, o.AccessClientID, o.AccessClientSecret = sdk.String(at.Host), sdk.String(at.AccessClientID), sdk.String(secrets.AccessClientSecret)
		default:
			o.Host, o.Port = sdk.String(at.Host), sdk.Int(int64(cmp.Or(at.Port, now.Kind.Port())))
		}
	}
	if connects {
		body.Origin.Value, body.Origin.Present = o, true
		some = true
	}
	if k := now.Caching; k != old.Caching && !(k.Off && old.Caching.Off) {
		caching := cfhyperdrive.ConfigEditParamsCaching{Disabled: sdk.Bool(k.Off)}
		if !k.Off {
			caching.MaxAge, caching.StaleWhileRevalidate = sdk.Int(seconds(k.MaxAge)), sdk.Int(seconds(k.Stale))
		}
		body.Caching.Value, body.Caching.Present = caching, true
		some = true
	}
	// The two kinds of database have names of their own for one mode, and Cloudflare may keep the other's even of the mode it uses by itself. A service has TLS of its own.
	if t := now.TLS; t != old.TLS || now.Kind != old.Kind && now.Origin.Service == "" {
		m := cfhyperdrive.ConfigEditParamsMTLS{Sslmode: sdk.String(t.Mode.wire(now.Kind))}
		if t.CA != "" {
			m.CACertificateID = sdk.String(t.CA)
		}
		if t.Client != "" {
			m.MTLSCertificateID = sdk.String(t.Client)
		}
		body.MTLS.Value, body.MTLS.Present = m, true
		some = true
	}
	if now.ConnectionLimit != old.ConnectionLimit {
		body.OriginConnectionLimit, some = sdk.Int(int64(now.ConnectionLimit)), true
	}
	if !some {
		return old, nil
	}
	var got struct {
		Result rawConfig `json:"result"`
	}
	if _, err := c.configs.Edit(ctx, id, body, option.WithResponseBodyInto(&got)); err != nil {
		return Config{}, err
	}
	return got.Result.config(), nil
}

// Restart closes the pool's connections to the database and opens new ones. Queries under way may fail.
func (c *Client) Restart(ctx context.Context, accountID, id string) (Config, error) {
	var got struct {
		Result rawConfig `json:"result"`
	}
	if _, err := c.configs.Restart(ctx, id, cfhyperdrive.ConfigRestartParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&got), session.Once()); err != nil {
		return Config{}, err
	}
	return got.Result.config(), nil
}

// Delete removes the configuration. The database stays, and Workers bound to the configuration no longer reach it.
func (c *Client) Delete(ctx context.Context, accountID, id string) error {
	_, err := c.configs.Delete(ctx, id, cfhyperdrive.ConfigDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Certificates returns the certificates uploaded to the account, by name. It needs the permission to read them, which is not Hyperdrive's.
func (c *Client) Certificates(ctx context.Context, accountID string) ([]Certificate, error) {
	params := cfmtls.MTLSCertificateListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(100)}
	params.Type.Value, params.Type.Present = []cfmtls.MTLSCertificateListParamsType{cfmtls.MTLSCertificateListParamsTypeCustom}, true
	found, err := session.All(ctx, c.certificates.ListAutoPaging(ctx, params))
	if err != nil {
		return nil, err
	}
	list := make([]Certificate, len(found))
	for i, one := range found {
		list[i] = Certificate{ID: one.ID, Name: one.Name, CA: one.CA, Expires: one.ExpiresOn}
	}
	slices.SortStableFunc(list, func(a, b Certificate) int { return input.CompareFold(a.Name, b.Name) })
	return list, nil
}

// UploadCertificate uploads a certificate to the account and enables it for Hyperdrive, which takes no other. When only the second fails, it returns the certificate as well as the error, for EnableCertificate. It needs the permission to change certificates.
func (c *Client) UploadCertificate(ctx context.Context, accountID string, u Upload) (Certificate, error) {
	p := cfmtls.MTLSCertificateNewParams{AccountID: sdk.String(accountID), CA: sdk.Bool(u.CA), Certificates: sdk.String(u.PEM)}
	if u.Name != "" {
		p.Name = sdk.String(u.Name)
	}
	if !u.CA {
		p.PrivateKey = sdk.String(u.Key)
	}
	made, err := c.certificates.New(ctx, p, session.Once())
	if err != nil {
		return Certificate{}, err
	}
	return Certificate{ID: made.ID, Name: made.Name, CA: made.CA, Expires: made.ExpiresOn}, c.EnableCertificate(ctx, accountID, made.ID)
}

// EnableCertificate lets configurations use an uploaded certificate, which Cloudflare then takes to its network.
func (c *Client) EnableCertificate(ctx context.Context, accountID, id string) error {
	_, err := c.enabled.Bind(ctx, cfhyperdrive.MTLSBindParams{AccountID: sdk.String(accountID), MTLSCertificateID: sdk.String(id), Enabled: sdk.Bool(true)})
	return err
}
