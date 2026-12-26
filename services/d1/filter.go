package d1

import (
	"fmt"
	"slices"
	"strings"
)

// Op is how a Condition compares a column with a value.
type Op string

const (
	OpEqual Op = "="
	// OpNot holds for every other value, NULL among them.
	OpNot     Op = "!="
	OpLess    Op = "<"
	OpAtMost  Op = "<="
	OpMore    Op = ">"
	OpAtLeast Op = ">="
	// OpContains and OpStarts read the column's value as a text and take ASCII's letters for the same in either case, as LIKE does.
	OpContains Op = "contains"
	OpStarts   Op = "starts"
	// OpNull and OpNotNull take no value.
	OpNull    Op = "null"
	OpNotNull Op = "not-null"
)

// Ops are the comparisons there are.
var Ops = []Op{OpEqual, OpNot, OpContains, OpStarts, OpLess, OpAtMost, OpMore, OpAtLeast, OpNull, OpNotNull}

// Condition is what a row has to hold for Rows to read it.
type Condition struct {
	// Column is the name of one of the table's columns.
	Column string
	Op     Op
	// Value is compared by the column's own rules, so that a text of digits finds the number in a column of numbers.
	Value Value
}

// filterSQL is the WHERE of conditions, all of which have to hold, empty without any.
func (t Table) filterSQL(conditions []Condition) (string, []any, error) {
	var terms []string
	var params []any
	for _, c := range conditions {
		if !slices.ContainsFunc(t.Columns, func(col Column) bool { return col.Name == c.Column }) {
			return "", nil, fmt.Errorf("no such column: %s", c.Column)
		}
		if c.Value.Whole > 0 {
			return "", nil, fmt.Errorf("the value to compare %s with was not read whole", c.Column)
		}
		name, value := "t."+QuoteIdent(c.Column), ""
		switch c.Op {
		case OpEqual, OpNot:
			// IS compares as = does, and finds NULL too.
			value, params = c.Value.bind(params)
			is := " IS "
			if c.Op == OpNot {
				is = " IS NOT "
			}
			terms = append(terms, name+is+value)
		case OpLess, OpAtMost, OpMore, OpAtLeast:
			value, params = c.Value.bind(params)
			terms = append(terms, name+" "+string(c.Op)+" "+value)
		case OpContains, OpStarts:
			if c.Value.Kind == Null || c.Value.Kind == Blob {
				return "", nil, fmt.Errorf("%s is searched for a text", c.Column)
			}
			// D1 takes no pattern for LIKE of more than 50 bytes, in which % and _ would need escaping besides.
			at := " > 0"
			if c.Op == OpStarts {
				at = " = 1"
			}
			params = append(params, c.Value.Text)
			terms = append(terms, "instr(lower("+name+"), lower(?))"+at)
		case OpNull:
			terms = append(terms, name+" IS NULL")
		case OpNotNull:
			terms = append(terms, name+" IS NOT NULL")
		default:
			return "", nil, fmt.Errorf("d1: %q compares nothing", c.Op)
		}
	}
	if len(terms) == 0 {
		return "", nil, nil
	}
	return " WHERE " + strings.Join(terms, " AND "), params, nil
}
