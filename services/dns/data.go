package dns

import segjson "github.com/segmentio/encoding/json"

// CAA is the Data of a CAA record: which authorities may issue certificates for the name.
type CAA struct {
	// Flags is 128 to have an authority that does not know Tag refuse, and 0 otherwise.
	Flags int `json:"flags"`
	// Tag is what Value is about, such as "issue", "issuewild" or "iodef".
	Tag   string `json:"tag"`
	Value string `json:"value"`
}

// SRV is the Data of an SRV record: where a service is, for a name such as "_sip._tcp.example.com".
type SRV struct {
	Priority int    `json:"priority"`
	Weight   int    `json:"weight"`
	Port     int    `json:"port"`
	Target   string `json:"target"`
}

// SVCB is the Data of an SVCB or HTTPS record: how to connect to the name.
type SVCB struct {
	// Priority 0 makes the name an alias of Target, without a Value.
	Priority int `json:"priority"`
	// Target is a host, or "." for the record's own name.
	Target string `json:"target"`
	// Value is the parameters, such as `alpn="h3,h2"`.
	Value string `json:"value"`
}

// TLSA is the Data of a TLSA or SMIMEA record: the certificate a server or a sender uses. The numbers are RFC 6698's.
type TLSA struct {
	Usage        int    `json:"usage"`
	Selector     int    `json:"selector"`
	MatchingType int    `json:"matching_type"`
	Certificate  string `json:"certificate"`
}

// DS is the Data of a DS record: the key that signs a subdomain delegated to other name servers.
type DS struct {
	KeyTag     int    `json:"key_tag"`
	Algorithm  int    `json:"algorithm"`
	DigestType int    `json:"digest_type"`
	Digest     string `json:"digest"`
}

// DNSKEY is the Data of a DNSKEY record: another provider's key for the zone. Cloudflare takes them for a zone with multi-signer DNSSEC only.
type DNSKEY struct {
	// Flags is 256 for a zone signing key and 257 for a key signing key.
	Flags int `json:"flags"`
	// Protocol is always 3.
	Protocol  int    `json:"protocol"`
	Algorithm int    `json:"algorithm"`
	PublicKey string `json:"public_key"`
}

// SSHFP is the Data of an SSHFP record: the fingerprint of an SSH server's key.
type SSHFP struct {
	Algorithm   int    `json:"algorithm"`
	Type        int    `json:"type"`
	Fingerprint string `json:"fingerprint"`
}

// URI is the Data of a URI record, whose priority is the record's own.
type URI struct {
	Weight int    `json:"weight"`
	Target string `json:"target"`
}

// NAPTR is the Data of a NAPTR record: how to rewrite the name, as for telephone numbers.
type NAPTR struct {
	Order       int    `json:"order"`
	Preference  int    `json:"preference"`
	Flags       string `json:"flags"`
	Service     string `json:"service"`
	Regex       string `json:"regex"`
	Replacement string `json:"replacement"`
}

// CERT is the Data of a CERT record: a certificate, in Base64.
type CERT struct {
	Type        int    `json:"type"`
	KeyTag      int    `json:"key_tag"`
	Algorithm   int    `json:"algorithm"`
	Certificate string `json:"certificate"`
}

// LOC is the Data of a LOC record: a place on Earth, with lengths in meters.
type LOC struct {
	LatDegrees int     `json:"lat_degrees"`
	LatMinutes int     `json:"lat_minutes"`
	LatSeconds float64 `json:"lat_seconds"`
	// LatDirection is "N" or "S".
	LatDirection string  `json:"lat_direction"`
	LongDegrees  int     `json:"long_degrees"`
	LongMinutes  int     `json:"long_minutes"`
	LongSeconds  float64 `json:"long_seconds"`
	// LongDirection is "E" or "W".
	LongDirection string  `json:"long_direction"`
	Altitude      float64 `json:"altitude"`
	Size          float64 `json:"size"`
	PrecisionHorz float64 `json:"precision_horz"`
	PrecisionVert float64 `json:"precision_vert"`
}

// structures read the Data of the types that have some.
var structures = map[string]func(raw []byte) any{
	"CAA": dataOf[CAA], "SRV": dataOf[SRV], "HTTPS": dataOf[SVCB], "SVCB": dataOf[SVCB], "TLSA": dataOf[TLSA], "SMIMEA": dataOf[TLSA], "DS": dataOf[DS], "DNSKEY": dataOf[DNSKEY],
	"SSHFP": dataOf[SSHFP], "URI": dataOf[URI], "NAPTR": dataOf[NAPTR], "CERT": dataOf[CERT], "LOC": dataOf[LOC],
}

// structured reports whether records of type t hold Data rather than a Content of their own.
func structured(t string) bool { return structures[t] != nil }

// dataOf is the T in raw, nil when there is none.
func dataOf[T any](raw []byte) any {
	var v *T
	if segjson.Unmarshal(raw, &v) != nil || v == nil {
		return nil
	}
	return *v
}
