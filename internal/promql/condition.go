// Package promql takes the condition off an alert expression.
package promql

import (
	"regexp"
	"strings"
)

var (
	number = regexp.MustCompile(`(?i)^[+-]?\s*(\d+(\.\d*)?(e[+-]?\d+)?|\.\d+(e[+-]?\d+)?|0x[0-9a-f]+|inf|nan)$`)
	boolOp = regexp.MustCompile(`(?i)^bool\b`)
)

// SplitCondition splits an alert expression such as "error_ratio > 0.05" into
// the value, "error_ratio", and the condition, "> 0.05". A comparison in PromQL
// drops the samples for which it is false, so the whole expression shows
// nothing from before the alert, while the value alone shows how it got there.
//
// It only splits when that is certain to be right: there has to be exactly one
// comparison outside of brackets, and no "and", "or" or "unless", which bind
// more loosely. Otherwise ok is false and the expression should be used whole.
func SplitCondition(expr string) (value, condition string, ok bool) {
	expr = strings.TrimSpace(expr)
	for {
		inner, wrapped := unwrap(expr)
		if !wrapped {
			break
		}
		expr = inner
	}

	at, length, found := 0, 0, 0
	valid := scan(expr, func(i, depth int) int {
		if depth > 0 {
			return 1
		}
		if n := word(expr, i); n > 0 {
			switch strings.ToLower(expr[i : i+n]) {
			case "and", "or", "unless":
				found = 2 // never split
			}
			return n
		}
		if n := comparison(expr[i:]); n > 0 {
			at, length = i, n
			found++
			return n
		}
		return 1
	})
	if !valid || found != 1 {
		return "", "", false
	}

	left := strings.TrimSpace(expr[:at])
	right := strings.TrimSpace(expr[at+length:])
	if left == "" || right == "" || boolOp.MatchString(right) {
		return "", "", false // with "bool" nothing is dropped
	}
	if number.MatchString(left) {
		return right, left + " " + expr[at:at+length], true // 0.05 < error_ratio
	}
	return left, strings.TrimSpace(expr[at:]), true
}

// unwrap removes brackets around the whole expression.
func unwrap(expr string) (string, bool) {
	if !strings.HasPrefix(expr, "(") || !strings.HasSuffix(expr, ")") {
		return expr, false
	}
	outside := false
	valid := scan(expr, func(i, depth int) int {
		if depth == 0 && i > 0 {
			outside = true
		}
		return 1
	})
	if !valid || outside {
		return expr, false
	}
	return strings.TrimSpace(expr[1 : len(expr)-1]), true
}

// scan calls visit for each position outside of strings and comments, other
// than the brackets. visit returns how far to move on. The result is false if
// a string or bracket is not closed.
func scan(expr string, visit func(i, depth int) int) bool {
	depth := 0
	for i := 0; i < len(expr); {
		switch c := expr[i]; c {
		case '"', '\'', '`':
			end := i + 1
			for end < len(expr) && expr[end] != c {
				if expr[end] == '\\' && c != '`' {
					end++
				}
				end++
			}
			if end >= len(expr) {
				return false
			}
			i = end + 1
		case '#':
			for i < len(expr) && expr[i] != '\n' {
				i++
			}
		case '(', '[', '{':
			depth++
			i++
		case ')', ']', '}':
			depth--
			if depth < 0 {
				return false
			}
			i++
		default:
			i += visit(i, depth)
		}
	}
	return depth == 0
}

// word returns the length of the name or number at i.
func word(expr string, i int) int {
	n := 0
	for i+n < len(expr) {
		c := expr[i+n]
		if c != '_' && c != ':' && c != '.' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			break
		}
		n++
	}
	return n
}

func comparison(s string) int {
	for _, op := range []string{"==", "!=", ">=", "<=", ">", "<"} {
		if strings.HasPrefix(s, op) {
			return len(op)
		}
	}
	return 0
}
