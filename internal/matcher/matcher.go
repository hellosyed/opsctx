// Package matcher parses and applies label matchers such as severity="page".
package matcher

import (
	"fmt"
	"regexp"
	"strings"
)

type Matcher struct {
	Name  string
	Value string
	Regex bool
	Equal bool

	re *regexp.Regexp
}

var (
	pattern = regexp.MustCompile(`(?s)^\s*([a-zA-Z_][a-zA-Z0-9_]*|"(?:[^"\\]|\\.)+")\s*(=~|!~|!=|=)\s*(.*?)\s*$`)
	classic = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	unquote = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\n`, "\n")
	quote   = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
)

// Parse reads name=value, name!=value, name=~regex or name!~regex. The value
// may be in double quotes.
func Parse(s string) (Matcher, error) {
	parts := pattern.FindStringSubmatch(s)
	if parts == nil {
		return Matcher{}, fmt.Errorf(`%q is not a matcher: write name=value, name!=value, name=~regex or name!~regex`, s)
	}
	name, op, value := parts[1], parts[2], parts[3]
	if strings.HasPrefix(name, `"`) {
		name = unquote.Replace(name[1 : len(name)-1])
	}
	if strings.HasPrefix(value, `"`) {
		if len(value) < 2 || !strings.HasSuffix(value, `"`) {
			return Matcher{}, fmt.Errorf("%q has an unclosed quote", s)
		}
		value = unquote.Replace(value[1 : len(value)-1])
	}
	return New(name, value, strings.HasSuffix(op, "~"), strings.HasPrefix(op, "="))
}

// New returns a matcher from its parts, as Alertmanager stores them.
func New(name, value string, regex, equal bool) (Matcher, error) {
	m := Matcher{Name: name, Value: value, Regex: regex, Equal: equal}
	if regex {
		re, err := regexp.Compile("^(?s:" + value + ")$")
		if err != nil {
			return Matcher{}, fmt.Errorf("%q is not a valid regular expression", value)
		}
		m.re = re
	}
	return m, nil
}

// Matches reports whether labels fit. A missing label counts as empty, as it
// does in Prometheus and Alertmanager.
func (m Matcher) Matches(labels map[string]string) bool {
	value := labels[m.Name]
	if m.re != nil {
		return m.re.MatchString(value) == m.Equal
	}
	return (value == m.Value) == m.Equal
}

// MatchesAll reports whether labels fit every matcher.
func MatchesAll(matchers []Matcher, labels map[string]string) bool {
	for _, m := range matchers {
		if !m.Matches(labels) {
			return false
		}
	}
	return true
}

func (m Matcher) String() string {
	op := map[[2]bool]string{
		{false, true}: "=", {false, false}: "!=", {true, true}: "=~", {true, false}: "!~",
	}[[2]bool{m.Regex, m.Equal}]
	name := m.Name
	if !classic.MatchString(name) {
		name = `"` + quote.Replace(name) + `"`
	}
	return name + op + `"` + quote.Replace(m.Value) + `"`
}
