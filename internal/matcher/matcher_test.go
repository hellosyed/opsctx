package matcher

import "testing"

func TestParse(t *testing.T) {
	labels := map[string]string{"service": "checkout", "path": `a "b" \c`, "dotted.name": "x"}
	for in, want := range map[string]struct {
		text    string
		matches bool
	}{
		`service=checkout`:       {`service="checkout"`, true},
		` service = "checkout" `: {`service="checkout"`, true},
		`service!=checkout`:      {`service!="checkout"`, false},
		`service=~check.*`:       {`service=~"check.*"`, true},
		`service=~check`:         {`service=~"check"`, false}, // anchored
		`service!~"a|b"`:         {`service!~"a|b"`, true},
		`path="a \"b\" \\c"`:     {`path="a \"b\" \\c"`, true},
		`missing=`:               {`missing=""`, true},
		`missing!=x`:             {`missing!="x"`, true},
		`"dotted.name"=x`:        {`"dotted.name"="x"`, true},
		`service=a=b`:            {`service="a=b"`, false},
	} {
		m, err := Parse(in)
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if m.String() != want.text || m.Matches(labels) != want.matches {
			t.Errorf("%s: got %s, %v", in, m, m.Matches(labels))
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, in := range []string{``, `service`, `=x`, `1a=b`, `a=~(`, `a="b`, `a="`, `a b=c`} {
		if m, err := Parse(in); err == nil {
			t.Errorf("%q: got %s", in, m)
		}
	}
}
