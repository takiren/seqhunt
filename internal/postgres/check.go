package postgres

import (
	"regexp"
	"strconv"
	"strings"
)

// These match conditions in the way PostgreSQL prints them, such as
// "((status)::text = ANY ((ARRAY['a'::character varying])::text[]))".
const (
	columnPattern = `^\(*("(?:[^"]|"")+"|\w+)\)*(?:::[\w ]+(?:\([\d,]+\))?)?\)*`
	numberPattern = `\(*'?(-?\d+(?:\.\d+)?)'?\)*(?:::[\w ]+(?:\([\d,]+\))?)?\)*$`
)

var (
	comparison = regexp.MustCompile(columnPattern + ` (>=|<=|>|<) ` + numberPattern)
	equality   = regexp.MustCompile(columnPattern + ` = ` + numberPattern)
	membership = regexp.MustCompile(columnPattern + ` = (?:ANY \(\(*ARRAY\[(.*)\]\)*(?:::[\w ]+\[\])?\)*$|('(?:[^']|'')*')(?:::[\w ]+)?\)*$)`)
	element    = regexp.MustCompile(`(?:^|, )\(*(?:'((?:[^']|'')*)'|(-?\d+(?:\.\d+)?))\)*(?:::[^,']+)?`)
)

// readCheck adds what it understands of a CHECK condition to hints, by column
// name. Whatever it misses is found when the constraint is added back.
func readCheck(condition string, hints map[string]hint) {
	for _, c := range conjuncts(condition) {
		if m := comparison.FindStringSubmatch(c); m != nil {
			value, err := strconv.ParseFloat(m[3], 64)
			if err != nil {
				continue
			}
			h := hints[unquote(m[1])]
			b := &bound{value: value, strict: len(m[2]) == 1}
			if m[2][0] == '>' {
				if h.low == nil || b.value > h.low.value || b.value == h.low.value && b.strict {
					h.low = b
				}
			} else if h.high == nil || b.value < h.high.value || b.value == h.high.value && b.strict {
				h.high = b
			}
			hints[unquote(m[1])] = h
		} else if m := equality.FindStringSubmatch(c); m != nil {
			h := hints[unquote(m[1])]
			h.values = []string{m[2]}
			hints[unquote(m[1])] = h
		} else if m := membership.FindStringSubmatch(c); m != nil {
			list := m[2]
			if m[3] != "" {
				list = m[3]
			}
			var values []string
			for _, e := range element.FindAllStringSubmatch(list, -1) {
				values = append(values, strings.ReplaceAll(e[1], "''", "'")+e[2])
			}
			h := hints[unquote(m[1])]
			h.values = values
			hints[unquote(m[1])] = h
		}
	}
}

func unquote(name string) string {
	if strings.HasPrefix(name, `"`) {
		return strings.ReplaceAll(name[1:len(name)-1], `""`, `"`)
	}
	return name
}

// conjuncts splits a condition at each AND that is not inside an OR or NOT.
func conjuncts(condition string) []string {
	condition = strings.TrimSpace(condition)
	depth, start := 0, 0
	var quote rune
	var parts []string
	enclosed := strings.HasPrefix(condition, "(")
	for i, r := range condition {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == '(':
			depth++
		case r == ')':
			depth--
			if depth == 0 && i < len(condition)-1 {
				enclosed = false
			}
		case depth == 0 && strings.HasPrefix(condition[i:], " OR "):
			return nil
		case depth == 0 && strings.HasPrefix(condition[i:], " AND "):
			parts = append(parts, conjuncts(condition[start:i])...)
			start = i + len(" AND ")
		}
	}
	if start > 0 {
		return append(parts, conjuncts(condition[start:])...)
	}
	if enclosed {
		return conjuncts(condition[1 : len(condition)-1])
	}
	return []string{condition}
}
