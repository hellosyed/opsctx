package promql

import "testing"

func TestSplitCondition(t *testing.T) {
	for expr, want := range map[string][2]string{
		`error_ratio > 0.05`: {"error_ratio", "> 0.05"},
		`0.05 < error_ratio`: {"error_ratio", "0.05 <"},
		`(a / b > 0.1)`:      {"a / b", "> 0.1"},
		`((up)) == 0`:        {"((up))", "== 0"},
		`(a) >= (b)`:         {"(a)", ">= (b)"},
		`sum by (job) (rate(x{code!="200"}[5m])) != 3`:     {`sum by (job) (rate(x{code!="200"}[5m]))`, "!= 3"},
		`x{a="> \" 1"} > on (a) group_left () y offset 5m`: {`x{a="> \" 1"}`, "> on (a) group_left () y offset 5m"},
		"x # is it > 1?\n<= 1e-3":                          {"x # is it > 1?", "<= 1e-3"},
		`x{a='>',b=` + "`<\\`" + `} < -Inf`:                {`x{a='>',b=` + "`<\\`" + `}`, "< -Inf"},
		`60 * 60 < time() - last_run`:                      {"time() - last_run", "60 * 60 <"},
		`(0.1) > x`:                                        {"x", "(0.1) >"},
		`1h < x`:                                           {"x", "1h <"},
		`-1e-3 >= {__name__="x"}`:                          {`{__name__="x"}`, "-1e-3 >="},
		`{__name__="x"} > 1`:                               {`{__name__="x"}`, "> 1"},
		`time() - last_run > 3600`:                         {"time() - last_run", "> 3600"},
		`x > scalar(limit)`:                                {"x", "> scalar(limit)"},
		`scalar(limit) - x < 0`:                            {"scalar(limit) - x", "< 0"},
		`land:or_total > 1`:                                {"land:or_total", "> 1"},
	} {
		value, condition, ok := SplitCondition(expr)
		if !ok || value != want[0] || condition != want[1] {
			t.Errorf("%s: got %q, %q, %v", expr, value, condition, ok)
		}
	}
}

func TestSplitConditionLeavesOthersAlone(t *testing.T) {
	for _, expr := range []string{
		``, `up`, `absent(up)`, `> 1`, `x >`, `a > bool 1`, `a > 1 and b > 2`, `a > 1 AND b`, `a or b > 1`,
		`a > 1 unless b`, `a > 1 > 2`, `(a > 1) * 2`, `vector(1 > bool 0)`, `x{a="b} > 1`, `x) > 1`, `scalar(limit) < x`, `2 * scalar (sum(limit)) < x`, `time() > x`, `vector(1) < x`, `2 > 1`, `1 < time()`, `(x > 1`, `x > "\`,
	} {
		if value, condition, ok := SplitCondition(expr); ok {
			t.Errorf("%s: got %q, %q", expr, value, condition)
		}
	}
}

func FuzzSplitCondition(f *testing.F) {
	f.Add(`sum(rate(x{a!="b"}[5m])) > 0.1 # why`)
	f.Fuzz(func(t *testing.T, expr string) {
		if value, condition, ok := SplitCondition(expr); ok && (value == "" || condition == "") {
			t.Errorf("%q: got %q, %q", expr, value, condition)
		}
	})
}
