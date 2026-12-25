package d1

import (
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
)

// highlight colours SQL as Split reads it. The editor has no SQL of its own.
type highlight struct{}

// highlighter is an Editor's Highlighter.
func highlighter(string) editor.Highlighter { return highlight{} }

// Highlight implements editor.Highlighter.
func (highlight) Highlight(lines []string, from, to int) [][]editor.Token {
	out := make([][]editor.Token, to-from)
	sql := strings.Join(lines, "\n")
	// line is the one that holds at, and starts at begin.
	line, begin := 0, 0
	for at := 0; at < len(sql) && line < to; {
		t, ok := next(sql, at)
		kind := ""
		switch {
		case !ok && t.end > at+1:
			kind = "comment"
		case t.kind == tokenText:
			kind = "string"
		case t.kind == tokenWord && t.word != "":
			switch {
			case t.word[0] >= '0' && t.word[0] <= '9':
				kind = "number"
			case keywords[t.word]:
				kind = "keyword"
			case typeNames[t.word]:
				kind = "built"
			}
		}
		// A comment or a text may go over several lines.
		for at < t.end && line < to {
			end := min(t.end, begin+len(lines[line]))
			if kind != "" && end > at && line >= from {
				out[line-from] = append(out[line-from], editor.Token{Start: at - begin, End: end - begin, Kind: kind})
			}
			if at = end; at == begin+len(lines[line]) && at < t.end {
				at++
				begin += len(lines[line]) + 1
				line++
			}
		}
	}
	return out
}

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// keywords are SQLite's, but for the few that are more often a column's name.
var keywords = set(`ABORT ADD AFTER ALL ALTER ALWAYS ANALYZE AND AS ASC ATTACH AUTOINCREMENT BEFORE BEGIN BETWEEN BY CASCADE CASE CAST CHECK COLLATE COLUMN COMMIT CONFLICT CONSTRAINT CREATE CROSS CURRENT CURRENT_DATE CURRENT_TIME CURRENT_TIMESTAMP
DEFAULT DEFERRABLE DEFERRED DELETE DESC DETACH DISTINCT DO DROP EACH ELSE END ESCAPE EXCEPT EXCLUDE EXCLUSIVE EXISTS EXPLAIN FAIL FILTER FIRST FOLLOWING FOR FOREIGN FROM FULL GENERATED GLOB GROUP GROUPS HAVING
IF IGNORE IMMEDIATE IN INDEX INDEXED INITIALLY INNER INSERT INSTEAD INTERSECT INTO IS ISNULL JOIN KEY LAST LEFT LIKE LIMIT MATCH MATERIALIZED NATURAL NO NOT NOTHING NOTNULL NULL NULLS OF OFFSET ON OR ORDER OTHERS OUTER OVER
PARTITION PRAGMA PRECEDING PRIMARY RAISE RANGE RECURSIVE REFERENCES REGEXP REINDEX RELEASE RENAME REPLACE RESTRICT RETURNING RIGHT ROLLBACK ROW ROWS SAVEPOINT SELECT SET STRICT TABLE TEMP TEMPORARY THEN TIES TO TRANSACTION TRIGGER
UNBOUNDED UNION UNIQUE UPDATE USING VACUUM VALUES VIEW VIRTUAL WHEN WHERE WINDOW WITH WITHOUT TRUE FALSE ROWID`)

// typeNames are the types columns are usually declared with.
var typeNames = set(`INTEGER INT BIGINT SMALLINT TINYINT REAL DOUBLE FLOAT NUMERIC DECIMAL TEXT VARCHAR CHAR CLOB BLOB ANY BOOLEAN DATE DATETIME TIMESTAMP`)
