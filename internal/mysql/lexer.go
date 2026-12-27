package mysql

import "strings"

type tokenKind int

const (
	word        tokenKind = iota // a keyword, a number or an unquoted name
	identifier                   // `name`
	text                         // 'text' or "text"
	comment                      // also hints and /*! ... */
	placeholder                  // ?
	symbol                       // an operator or punctuation
)

type token struct {
	kind tokenKind
	text string
	pos  int
}

// is reports whether t is one of the given keywords or symbols.
func (t token) is(texts ...string) bool {
	if t.kind != word && t.kind != symbol {
		return false
	}
	for _, s := range texts {
		if strings.EqualFold(t.text, s) {
			return true
		}
	}
	return false
}

func (t token) isComparison() bool {
	return t.kind == symbol && t.is("=", "<=>", "<>", "!=", "<", "<=", ">", ">=")
}

// tokenize splits SQL into tokens. It never fails: a string without an end
// reaches to the end of the input, and MySQL will complain about it.
func tokenize(sql string) []token {
	var tokens []token
	for pos := 0; pos < len(sql); {
		if strings.IndexByte(" \t\r\n\f\v", sql[pos]) >= 0 {
			pos++
			continue
		}
		kind, length := scan(sql[pos:])
		tokens = append(tokens, token{kind: kind, text: sql[pos : pos+length], pos: pos})
		pos += length
	}
	return tokens
}

// scan returns the kind and the length of the first token of s.
func scan(s string) (tokenKind, int) {
	until := func(end string, from int) int {
		if i := strings.Index(s[from:], end); i >= 0 {
			return from + i + len(end)
		}
		return len(s)
	}
	switch c := s[0]; {
	case c == '`':
		return identifier, quoted(s, false)
	case c == '\'' || c == '"':
		return text, quoted(s, true)
	case c == '?':
		return placeholder, 1
	case c == '#':
		return comment, until("\n", 1)
	case strings.HasPrefix(s, "--") && (len(s) == 2 || s[2] <= ' '):
		return comment, until("\n", 2)
	case strings.HasPrefix(s, "/*"):
		return comment, until("*/", 2)
	case strings.HasPrefix(s, "->"): // the JSON operators -> and ->>
		if strings.HasPrefix(s, "->>") {
			return symbol, 3
		}
		return symbol, 2
	case isWordByte(c):
		n := 1
		for n < len(s) && isWordByte(s[n]) {
			n++
		}
		return word, n
	case strings.IndexByte("<>=!", c) >= 0:
		n := 1
		for n < len(s) && strings.IndexByte("<>=", s[n]) >= 0 {
			n++
		}
		return symbol, n
	}
	return symbol, 1
}

// quoted returns the length of the quoted token that s starts with.
func quoted(s string, backslash bool) int {
	for i := 1; i < len(s); i++ {
		switch {
		case backslash && s[i] == '\\':
			i++
		case s[i] == s[0]:
			if i+1 < len(s) && s[i+1] == s[0] {
				i++ // a doubled quote stands for itself
				continue
			}
			return i + 1
		}
	}
	return len(s)
}

func isWordByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '$' || c == '@' || c >= 0x80
}

// withoutComments drops the tokens that do not matter to the grammar.
func withoutComments(tokens []token) []token {
	var kept []token
	for _, t := range tokens {
		if t.kind != comment {
			kept = append(kept, t)
		}
	}
	return kept
}

// dropEmptyStatements removes what MySQL rejects as an empty query when it
// splits a script: comments that stand alone and repeated semicolons.
func dropEmptyStatements(script string) string {
	var out strings.Builder
	empty := true
	end := 0
	for _, t := range tokenize(script) {
		gap := script[end:t.pos]
		end = t.pos + len(t.text)
		if t.kind == comment && !strings.HasPrefix(t.text, "/*!") || empty && t.is(";") {
			out.WriteString(" ")
			continue
		}
		out.WriteString(gap + t.text)
		empty = t.is(";")
	}
	return strings.TrimSpace(out.String())
}
