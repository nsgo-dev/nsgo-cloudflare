package session

import (
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	segjson "github.com/segmentio/encoding/json"
)

// ErrReadOnly is a request that a session with Config.ReadOnly did not send, since it is not known to change nothing.
var ErrReadOnly = errors.New("the session is read-only")

// ReadOnly reports whether the session sends only what changes nothing, for a view to leave out what does.
func (s *Session) ReadOnly() bool { return s.readOnly }

var (
	// questions are the paths of a POST that asks for something: those whose reference takes a token that may only read. A Worker's live log is among them, which begins with a POST and ends with the DELETE that tailEnd matches.
	questions = regexp.MustCompile(`^accounts/[^/]+/(vectorize/v2/indexes/[^/]+/(query|get_by_ids)|workers/observability/telemetry/(query|keys|values)|storage/kv/namespaces/[^/]+/bulk/get|queues/[^/]+/messages/peek|registrar/domain-check|request-tracer/trace|analytics_engine/sql|workers/scripts/[^/]+/tails)$`)
	tailEnd   = regexp.MustCompile(`^accounts/[^/]+/workers/scripts/[^/]+/tails/[^/]+$`)
	// statements are where D1 and Durable Objects run SQL, which may do anything.
	statements = regexp.MustCompile(`^accounts/[^/]+/(d1/database/[^/]+/(query|raw)|workers/durable_objects/namespaces/[^/]+/query/v2)$`)
)

// onlyReads reports whether req is sure to change nothing.
func (s *Session) onlyReads(req *http.Request) bool {
	if reads(req.Method) {
		return true
	}
	path := s.path(req)
	switch {
	case req.Method == http.MethodDelete:
		return tailEnd.MatchString(path)
	case req.Method != http.MethodPost:
		return false
	case path != "graphql" && !statements.MatchString(path):
		return questions.MatchString(path)
	}
	var body struct {
		Query string `json:"query"`
		statement
		Batch   []statement `json:"batch"`
		Queries []statement `json:"queries"`
	}
	if !decodes(req, &body) {
		return false
	}
	if path == "graphql" {
		return onlyAsks(body.Query)
	}
	all := append(body.Batch, body.Queries...)
	if body.SQL != "" || len(all) == 0 {
		all = append(all, body.statement)
	}
	for _, one := range all {
		if !onlySelects(one.SQL) {
			return false
		}
	}
	return true
}

type statement struct {
	SQL string `json:"sql"`
}

// decodes reads a copy of req's body into v, and reports whether that went well: a body that can be read only once is left alone.
func decodes(req *http.Request, v any) bool {
	if req.GetBody == nil {
		return false
	}
	body, err := req.GetBody()
	if err != nil {
		return false
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	return err == nil && segjson.Unmarshal(data, v) == nil
}

var (
	// changes is a statement that writes after WITH. It takes the function REPLACE for one too, which is the safe side.
	changes = regexp.MustCompile(`^WITH\b.*\b(INSERT|UPDATE|DELETE|REPLACE)\b`)
	// looks begin the statements of SQLite that read: PRAGMA alone may set something, but not one of these with what it is about in parentheses.
	looks = regexp.MustCompile(`^(EXPLAIN (QUERY PLAN )?)?(SELECT|WITH)\b|^PRAGMA (TABLE_LIST|TABLE_INFO|TABLE_XINFO|INDEX_LIST|INDEX_INFO|INDEX_XINFO|FOREIGN_KEY_LIST)\b[^=]*$`)
	// indexed is SQLite's name for a value with parentheses after it, as $a('b), in which a quote opens no text: bare would take what follows for one, and miss a statement in it.
	indexed = regexp.MustCompile(`[$@#:]([\w$:]|[^\x00-\x7F])*\(`)
)

// onlySelects reports whether sql has statements and each is sure to write nothing.
func onlySelects(sql string) bool {
	sql = bare(sql)
	if indexed.MatchString(sql) {
		return false
	}
	found := false
	for one := range strings.SplitSeq(sql, ";") {
		one = strings.TrimSpace(one)
		if one == "" {
			continue
		}
		if !looks.MatchString(one) || changes.MatchString(one) {
			return false
		}
		found = true
	}
	return found
}

// bare is sql in capitals and on one line, without its comments and with a space for what is quoted, so that a semicolon left in it ends a statement and a word is SQLite's own.
func bare(sql string) string {
	var b strings.Builder
	b.Grow(len(sql))
	needSpace := false
	nonASCII := false
	for sql != "" {
		opens, closes := 1, ""
		switch {
		case strings.HasPrefix(sql, "--"):
			opens, closes = 2, "\n"
		case strings.HasPrefix(sql, "/*"):
			opens, closes = 2, "*/"
		case sql[0] == '\'', sql[0] == '"', sql[0] == '`':
			closes = sql[:1]
		case sql[0] == '[':
			closes = "]"
		default:
			c := sql[0]
			sql = sql[1:]
			if c >= 0x80 {
				nonASCII = true
				if needSpace {
					b.WriteByte(' ')
					needSpace = false
				}
				b.WriteByte(c)
				continue
			}
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f' {
				if b.Len() > 0 {
					needSpace = true
				}
				continue
			}
			if needSpace {
				b.WriteByte(' ')
				needSpace = false
			}
			if c >= 'a' && c <= 'z' {
				c -= 'a' - 'A'
			}
			b.WriteByte(c)
			continue
		}
		if b.Len() > 0 {
			needSpace = true
		}
		_, sql, _ = strings.Cut(sql[opens:], closes)
	}
	if nonASCII {
		return strings.Join(strings.Fields(strings.ToUpper(b.String())), " ")
	}
	return b.String()
}
