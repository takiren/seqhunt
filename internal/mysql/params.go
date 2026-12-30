package mysql

import (
	"fmt"
	"strings"
)

// opaque stands for a parameter that MySQL must not know while planning. It is
// a random number that might be NULL, as far as MySQL can tell.
const opaque = "nullif(rand(),2)"

// values are what fill puts in the place of parameters.
type values struct {
	text      string
	low, high int // for numbers
}

// candidates are tried in turn until MySQL makes a plan. No value fits every
// query: "n > 1000 AND n < ?" needs a large one, and UUID_TO_BIN(?) a UUID.
var candidates = []values{
	{text: "1", low: 1, high: 100}, // small enough for a TINYINT, and valid JSON
	{text: "1", low: -1_000_000_000, high: 1_000_000_000},
	{text: "00000000-0000-0000-0000-000000000001", low: 1, high: 100},
	{text: "2020-01-01", low: 1, high: 100},
	{text: "::1", low: 1, high: 100},
	{text: "POINT(1 1)", low: 1, high: 100},
}

// bound tells which side of a range a parameter limits. The sides have to be
// apart, or MySQL sees that no row can match and does not plan at all.
type bound int

const (
	lower bound = iota
	neither
	upper
)

func (v values) literal(t fieldType, b bound) string {
	switch t {
	case typeDecimal, typeTiny, typeShort, typeLong, typeFloat, typeDouble, typeLongLong, typeInt24, typeNewDecimal:
		return fmt.Sprint([]int{v.low, 1, v.high}[b])
	case typeBit, typeJSON:
		return "1"
	case typeYear:
		return []string{"2001", "2020", "2037"}[b]
	case typeDate:
		return []string{"'2001-01-01'", "'2020-01-01'", "'2037-01-01'"}[b]
	case typeDateTime, typeTimestamp: // a TIMESTAMP ends in 2038
		return []string{"'2001-01-01 00:00:00'", "'2020-01-01 00:00:00'", "'2037-01-01 00:00:00'"}[b]
	case typeTime:
		return []string{"'01:00:00'", "'12:00:00'", "'23:00:00'"}[b]
	case typeGeometry:
		return "ST_GeomFromText('POINT(1 1)')"
	}
	if b == upper {
		return "'z'"
	}
	return "'" + v.text + "'"
}

// fill replaces the placeholders in query with literals of the given types.
// MySQL has no generic plans: it plans with the values at hand, so the type and
// the value of a literal both matter.
func fill(query string, types []fieldType, v values) (string, error) {
	tokens := withoutComments(tokenize(query))
	var out strings.Builder
	end, n := 0, 0
	for i, t := range tokens {
		if t.kind != placeholder {
			continue
		}
		if n < len(types) {
			literal := opaque
			if !isCondition(tokens, i) {
				literal = v.literal(types[n], boundOf(tokens, i))
			}
			// The spaces keep numbers apart from keywords.
			out.WriteString(query[end:t.pos] + " " + literal + " ")
		}
		end = t.pos + 1
		n++
	}
	if n != len(types) {
		return "", fmt.Errorf("found %d parameters in the query, but MySQL found %d", n, len(types))
	}
	out.WriteString(query[end:])
	return out.String(), nil
}

// at returns the token at i, or an empty symbol outside of the query.
func at(tokens []token, i int) token {
	if i < 0 || i >= len(tokens) {
		return token{kind: symbol}
	}
	return tokens[i]
}

// isCondition reports whether the parameter at i decides by itself if a
// condition holds, as in "? IS NULL OR name = ?". With a known value MySQL
// would drop one side of the OR, and the plan would only be right for callers
// that pass such a value.
func isCondition(tokens []token, i int) bool {
	prev, next := at(tokens, i-1), at(tokens, i+1)
	constant := func(t token) bool {
		return t.kind == placeholder || t.kind == text || t.is("NULL", "TRUE", "FALSE") ||
			t.kind == word && t.text[0] >= '0' && t.text[0] <= '9'
	}
	switch {
	case next.is("IS"):
		return true
	case next.isComparison():
		return constant(at(tokens, i+2))
	case prev.isComparison():
		return constant(at(tokens, i-2)) && startsOperand(at(tokens, i-3))
	case prev.is("BY"): // a literal 1 would mean the first column
		return true
	case prev.is("("):
		return next.is("AND", "OR", "XOR")
	case prev.is("AND") && isBetween(tokens, i-1):
		return false
	case prev.is("WHERE", "ON", "HAVING", "WHEN", "NOT", "AND", "OR", "XOR"):
		return next.text == "" || next.is(")", "AND", "OR", "XOR", "THEN", "ORDER", "GROUP", "LIMIT", ";")
	}
	return false
}

func startsOperand(t token) bool {
	return t.is("(", "WHERE", "ON", "HAVING", "WHEN", "NOT", "AND", "OR", "XOR")
}

// boundOf tells which side of a range the parameter at i limits.
func boundOf(tokens []token, i int) bound {
	prev, next := at(tokens, i-1), at(tokens, i+1)
	switch {
	case prev.is(">", ">="), next.is("<", "<="), prev.is("BETWEEN"):
		return lower
	case prev.is("<", "<="), next.is(">", ">="), prev.is("AND") && isBetween(tokens, i-1):
		return upper
	}
	return neither
}

// isBetween reports whether the AND at i belongs to a BETWEEN.
func isBetween(tokens []token, i int) bool {
	depth := 0
	for i--; i >= 0; i-- {
		switch t := tokens[i]; {
		case t.is(")"):
			depth++
		case t.is("("):
			if depth--; depth < 0 {
				return false
			}
		case depth > 0:
		case t.is("BETWEEN"):
			return true
		case t.is("AND", "OR", "WHERE", "ON", "HAVING", "WHEN"):
			return false
		}
	}
	return false
}

// span is a part of a query.
type span struct{ start, end int }

// subqueries finds the outermost "(SELECT ...)" for which want is true. It gets
// the tokens and the positions of both parentheses.
func subqueries(query string, want func(tokens []token, open, closing int) bool) []span {
	tokens := withoutComments(tokenize(query))
	var found []span
	for i := 0; i < len(tokens); i++ {
		if !tokens[i].is("(") || !at(tokens, i+1).is("SELECT", "WITH") {
			continue
		}
		closing, depth := i, 0
		for ; closing < len(tokens); closing++ {
			if tokens[closing].is("(") {
				depth++
			} else if tokens[closing].is(")") {
				if depth--; depth == 0 {
					break
				}
			}
		}
		if closing < len(tokens) && want(tokens, i, closing) {
			found = append(found, span{tokens[i].pos + 1, tokens[closing].pos})
			i = closing
		}
	}
	return found
}

// comparedSubqueries finds subqueries that stand for one value, such as
// "id = (SELECT ...)".
func comparedSubqueries(query string) []span {
	return subqueries(query, func(tokens []token, open, closing int) bool {
		return at(tokens, open-1).isComparison() || at(tokens, closing+1).isComparison()
	})
}

// repeatDerivedTables turns every "FROM (SELECT ...)" and "WITH x AS (SELECT
// ...)" into a UNION ALL with itself. MySQL evaluates a derived table while
// planning if it has at most one row, like "SELECT MAX(id) ...". On empty
// tables that gives NULL, and MySQL gives up on the rest of the query.
func repeatDerivedTables(query string) string {
	spans := subqueries(query, func(tokens []token, open, _ int) bool {
		return at(tokens, open-1).is("FROM", "JOIN", ",", "AS")
	})
	var out strings.Builder
	end := 0
	for _, s := range spans {
		body := query[s.start:s.end]
		out.WriteString(query[end:s.start] + "(" + body + "\n) UNION ALL (" + body + "\n)")
		end = s.end
	}
	out.WriteString(query[end:])
	return out.String()
}
