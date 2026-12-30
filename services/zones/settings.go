package zones

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/tidwall/gjson"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Settings the pages of this package show, for Client.Setting, Settings and Set. Any other ID of the zone settings API works too. A switch holds "on" or "off".
const (
	// DevelopmentMode bypasses the cache for three hours.
	DevelopmentMode = "development_mode"
	// SecurityLevel holds "off", "essentially_off", "low", "medium", "high" or UnderAttack.
	SecurityLevel = "security_level"

	// CacheLevel holds "basic" (no query string), "simplified" (query string ignored) or "aggressive" (a file for each query string).
	CacheLevel = "cache_level"
	// BrowserCacheTTL is in seconds; 0 keeps the origin's headers.
	BrowserCacheTTL = "browser_cache_ttl"
	AlwaysOnline    = "always_online"
	// TieredCache and SmartTieredCache have endpoints of their own, which Setting and Set know.
	TieredCache      = "tiered_caching"
	SmartTieredCache = "tiered_cache_smart_topology_enable"

	// SSLMode holds "off", "flexible", "full", "strict", or an Enterprise zone's "origin_pull".
	SSLMode                = "ssl"
	AlwaysUseHTTPS         = "always_use_https"
	AutomaticHTTPSRewrites = "automatic_https_rewrites"
	// MinTLSVersion holds "1.0", "1.1", "1.2" or "1.3".
	MinTLSVersion = "min_tls_version"
	// TLS13 holds "on", "off", or "zrt" for on with 0-RTT.
	TLS13                   = "tls_1_3"
	OpportunisticEncryption = "opportunistic_encryption"
	// SecurityHeader holds an object: Setting.HSTS reads it, and Client.SetHSTS changes it.
	SecurityHeader = "security_header"

	// BrowserCheck refuses requests with the headers of spammers' tools, and challenges those without a user agent.
	BrowserCheck = "browser_check"
	// ChallengeTTL is for how many seconds a visitor who passed a challenge gets no other: one of 300, 900, 1800, 2700, 3600, 7200, 10800, 14400, 28800, 57600, 86400, 604800, 2592000 and 31536000.
	ChallengeTTL = "challenge_ttl"
	// EmailObfuscation hides e-mail addresses in pages from bots.
	EmailObfuscation = "email_obfuscation"
	// HotlinkProtection refuses images to pages of other sites, search engines and social networks included.
	HotlinkProtection = "hotlink_protection"

	// Brotli compresses answers. Since August 2024 every zone does and Cloudflare may refuse to change it; an Enterprise zone picks its algorithms with compression rules.
	Brotli     = "brotli"
	HTTP3      = "http3"
	EarlyHints = "early_hints"
	ZeroRTT    = "0rtt"
	WebSockets = "websockets"
	IPv6       = "ipv6"
	// IPGeolocation tells the origin the visitor's country, in the header CF-IPCountry.
	IPGeolocation = "ip_geolocation"
	// OnionRouting serves visitors with the Tor Browser within the Tor network.
	OnionRouting = "opportunistic_onion"
	// PseudoIPv4 gives an origin that knows no IPv6 an IPv4 address made of the visitor's. It holds "off", "add_header" for one in the header Cf-Pseudo-IPv4, or "overwrite_header" for one in place of the visitor's own in CF-Connecting-IP and X-Forwarded-For.
	PseudoIPv4 = "pseudo_ipv4"
	// HTTP2 is on for every zone of the free plan.
	HTTP2 = "http2"
	// HTTP2Priorities has Cloudflare order what it sends over HTTP/2 rather than the browser. It holds "on", "off", or "custom" for an order that Workers give.
	HTTP2Priorities = "h2_prioritization"
	// OriginHTTPVersion is the highest version Cloudflare speaks to the origin: "1" or "2".
	OriginHTTPVersion = "origin_max_http_version"

	// RocketLoader runs a page's scripts after it shows, which some scripts do not stand.
	RocketLoader = "rocket_loader"
	// SpeedBrain has browsers fetch the page a visitor is likely to open next.
	SpeedBrain = "speed_brain"
	// CloudflareFonts serves Google's fonts from the zone itself.
	CloudflareFonts = "fonts"
	// Polish holds "off", "lossless" or "lossy". While it is on, WebP and AVIF let it answer in those formats.
	Polish = "polish"
	WebP   = "webp"
	AVIF   = "avif"
	// PlatformOptimization is Automatic Platform Optimization for WordPress. It holds an object: Setting.APO reads it, and Client.UpdateAPO changes it.
	PlatformOptimization = "automatic_platform_optimization"
)

// Values of settings.
const (
	On  = "on"
	Off = "off"
	// UnderAttack is the SecurityLevel that challenges every visitor, and DefaultSecurityLevel the one a new zone has.
	UnderAttack          = "under_attack"
	DefaultSecurityLevel = "medium"
)

// Setting is a setting of a zone.
type Setting struct {
	ID string
	// Value is the setting's text, a number's digits, or a structured value's JSON.
	Value string
	// Editable is false where the zone's plan fixes the value, and where Err is set.
	Editable bool
	Modified time.Time
	// Until is when DevelopmentMode ends by itself, zero while it is off.
	Until time.Time
	// Err is why Settings could not read this one while it read others, as for a token without the permission.
	Err error
}

func settingPath(zoneID, id string) string {
	zone := "zones/" + url.PathEscape(zoneID)
	switch id {
	case TieredCache:
		return zone + "/argo/tiered_caching"
	case SmartTieredCache:
		return zone + "/cache/tiered_cache_smart_topology_enable"
	}
	return zone + "/settings/" + url.PathEscape(id)
}

// answer is a setting as Cloudflare writes it. The SDK's type for it is a union of some sixty others whose value is an any, so requests go past the SDK.
type answer struct {
	Value    json.RawMessage `json:"value"`
	Editable *bool           `json:"editable"`
	Modified *time.Time      `json:"modified_on"`
	// Remaining is in seconds, negative since the mode last ended, and false for a zone that never had it on.
	Remaining json.RawMessage `json:"time_remaining"`
}

func (a answer) setting(id string) Setting {
	s := Setting{ID: id, Editable: a.Editable == nil || *a.Editable}
	if len(a.Remaining) > 0 {
		if r := gjson.ParseBytes(a.Remaining); r.Type == gjson.Number && r.Num > 0 {
			s.Until = time.Now().Add(time.Duration(r.Num) * time.Second)
		}
	}
	if len(a.Value) > 0 {
		switch r := gjson.ParseBytes(a.Value); r.Type {
		case gjson.String:
			s.Value = r.Str
		case gjson.Null:
		default:
			s.Value = string(a.Value)
		}
	}
	if a.Modified != nil {
		s.Modified = *a.Modified
	}
	return s
}

// Setting reads the setting id.
func (c *Client) Setting(ctx context.Context, zoneID, id string) (Setting, error) {
	var a answer
	err := c.session.JSON(ctx, http.MethodGet, settingPath(zoneID, id), nil, nil, &a)
	if id == SmartTieredCache && session.KindOf(err) == session.KindNotFound {
		// A zone that never chose a topology has no such setting yet.
		return Setting{ID: id, Value: Off, Editable: true}, nil
	}
	if err != nil {
		return Setting{}, err
	}
	return a.setting(id), nil
}

// Settings reads the settings ids at once, by ID. One that Cloudflare refuses comes with its Err; what stops them all, such as no network, is returned.
func (c *Client) Settings(ctx context.Context, zoneID string, ids ...string) (map[string]Setting, error) {
	list := make([]Setting, len(ids))
	var wait sync.WaitGroup
	for i, id := range ids {
		wait.Go(func() {
			s, err := c.Setting(ctx, zoneID, id)
			if err != nil {
				s = Setting{ID: id, Err: err}
			}
			list[i] = s
		})
	}
	wait.Wait()
	all := make(map[string]Setting, len(ids))
	for _, s := range list {
		switch session.KindOf(s.Err) {
		case session.KindCanceled, session.KindOffline, session.KindSignedOut, session.KindRateLimited:
			return nil, s.Err
		}
		all[s.ID] = s
	}
	return all, nil
}

// numbers are the settings Cloudflare takes a number for. Digits alone do not tell: the HTTP version of origin_max_http_version is a text.
var numbers = []string{BrowserCacheTTL, ChallengeTTL, "edge_cache_ttl", "max_upload", "origin_h2_max_streams", "proxy_read_timeout"}

// Set changes the setting id to value, in the form Setting.Value has: an object or a list, as of ciphers, is its JSON.
func (c *Client) Set(ctx context.Context, zoneID, id, value string) (Setting, error) {
	body := map[string]any{"value": value}
	if slices.Contains(numbers, id) {
		n, err := strconv.Atoi(value)
		if err != nil {
			return Setting{}, err
		}
		body["value"] = n
	} else if gjson.Valid(value) {
		if r := gjson.Parse(value); r.IsObject() || r.IsArray() {
			body["value"] = json.RawMessage(value)
		}
	}
	var a answer
	if err := c.session.JSON(ctx, http.MethodPatch, settingPath(zoneID, id), nil, body, &a); err != nil {
		return Setting{}, err
	}
	return a.setting(id), nil
}
