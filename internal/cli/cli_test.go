package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hellosyed/opsctx/internal/report"
)

var update = flag.Bool("update", false, "write the golden files")

// backend serves testdata/api as both Prometheus and Alertmanager. A test can
// replace the answer for a file, such as "alerts".
type backend struct {
	*httptest.Server
	replace  map[string]http.HandlerFunc
	requests []string
}

func newBackend(t *testing.T) *backend {
	t.Helper()
	b := &backend{replace: map[string]http.HandlerFunc{}}
	b.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.requests = append(b.requests, r.RequestURI)
		name := path.Base(r.URL.Path)
		if replace := b.replace[name]; replace != nil {
			replace(w, r)
			return
		}
		data, err := os.ReadFile(filepath.Join("testdata/api", name+".json"))
		if err != nil {
			t.Error(err)
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(b.Close)
	return b
}

func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

type outcome struct {
	code           int
	stdout, stderr string
}

func (b *backend) run(env map[string]string, args ...string) outcome {
	var stdout, stderr bytes.Buffer
	app := &App{
		Stdout: &stdout, Stderr: &stderr, Version: "1.2.3", Commit: "abc", Guide: "# Guide\n",
		Now: func() time.Time { return time.Date(2026, 1, 31, 14, 0, 0, 0, time.UTC) },
		Env: func(key string) string {
			if value, ok := env[key]; ok {
				return value
			}
			if strings.HasSuffix(key, "_URL") {
				return b.URL
			}
			return ""
		},
	}
	code := app.Run(context.Background(), args)
	return outcome{code, stdout.String(), stderr.String()}
}

func TestGolden(t *testing.T) {
	down := map[string]http.HandlerFunc{"rules": answer(503, ``)}
	for name, tt := range map[string]struct {
		args    []string
		env     map[string]string
		replace map[string]http.HandlerFunc
	}{
		"alerts":                {args: []string{"alerts"}},
		"alerts-all-cut":        {args: []string{"alerts", "--all", "--max-items", "1", "--max-text", "50"}},
		"alerts-none":           {args: []string{"alerts"}, replace: map[string]http.HandlerFunc{"alerts": answer(200, `[]`)}},
		"alerts-dry-run":        {args: []string{"alerts", "--match", `service=~"check.*"`, "--dry-run"}, env: map[string]string{"OPSCTX_ALERTMANAGER_TOKEN": "s3cret"}},
		"silences":              {args: []string{"silences"}},
		"silences-all":          {args: []string{"silences", "--all"}},
		"rules":                 {args: []string{"rules"}},
		"rules-inactive":        {args: []string{"rules", "--state", "inactive"}},
		"rules-pending":         {args: []string{"rules", "--state=pending"}},
		"query":                 {args: []string{"query", "error_ratio", "--max-series", "2"}},
		"query-range":           {args: []string{"query", "--since", "40m", "error_ratio", "--at", "2026-01-31T14:00:00Z"}},
		"query-range-step":      {args: []string{"query", "error_ratio", "--since=7d", "--step=1m"}},
		"query-rejected":        {args: []string{"query", "sum("}, replace: map[string]http.HandlerFunc{"query": answer(400, `{"status":"error","errorType":"bad_data","error":"parse error: unclosed left parenthesis"}`)}},
		"query-auth":            {args: []string{"query", "up"}, replace: map[string]http.HandlerFunc{"query": answer(401, ``)}},
		"window":                {args: []string{"window", "aaaaaaaaaaaaaaa1"}},
		"window-ambiguous":      {args: []string{"window", "HighErrorRate"}},
		"window-no-alert":       {args: []string{"window", "Nothing"}},
		"window-no-rule":        {args: []string{"window", "FromElsewhere"}},
		"bundle":                {args: []string{"bundle", "HighErrorRate", "--match", "instance=web-2"}},
		"bundle-suppressed":     {args: []string{"bundle", "bbbbbbbbbbbbbbb1", "--max-series", "1", "--max-items", "1"}},
		"bundle-partial":        {args: []string{"bundle", "aaaaaaaaaaaaaaa1"}, replace: down},
		"bundle-no-silences":    {args: []string{"bundle", "aaaaaaaaaaaaaaa1"}, replace: map[string]http.HandlerFunc{"silences": answer(500, ``)}},
		"bundle-dry-run":        {args: []string{"bundle", "aaaaaaaaaaaaaaa1", "--dry-run", "--after", "0s"}, env: map[string]string{"OPSCTX_PROMETHEUS_USERNAME": "me", "OPSCTX_PROMETHEUS_PASSWORD": "s3cret"}},
		"unreachable":           {args: []string{"rules"}, replace: down},
		"usage-no-command":      {},
		"usage-unknown-command": {args: []string{"restart"}},
		"usage-unknown-flag":    {args: []string{"alerts", "--delete"}},
		"usage-limit":           {args: []string{"query", "up", "--max-series", "101"}},
		"usage-no-url":          {args: []string{"alerts"}, env: map[string]string{"OPSCTX_ALERTMANAGER_URL": ""}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBackend(t)
			b.replace = tt.replace
			got := b.run(tt.env, tt.args...)
			if strings.Contains(got.stdout+got.stderr, "s3cret") {
				t.Error("a secret was printed")
			}
			if strings.Contains(name, "dry-run") && len(b.requests) > 0 {
				t.Errorf("a dry run sent %v", b.requests)
			}

			text := fmt.Sprintf("$ %s\nexit code: %d\n\nstdout:\n%s\nstderr:\n%s",
				strings.Join(append([]string{"opsctx"}, tt.args...), " "), got.code, indent(t, got.stdout), indent(t, got.stderr))
			text = strings.ReplaceAll(text, b.URL, "http://backend")
			file := filepath.Join("testdata/golden", name+".txt")
			if *update {
				if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if text != string(want) {
				t.Errorf("%s is different; got:\n%s", file, text)
			}
		})
	}
}

// indent makes lines of JSON readable, and checks that they are JSON.
func indent(t *testing.T, s string) string {
	t.Helper()
	var out bytes.Buffer
	for line := range strings.Lines(s) {
		if err := json.Indent(&out, []byte(line), "", "  "); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
	}
	return out.String()
}

func TestUsageErrors(t *testing.T) {
	file := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(file, []byte("s3cret\nsecond line"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	const prefix = "OPSCTX_PROMETHEUS_"
	b := newBackend(t)
	for _, tt := range []struct {
		args []string
		env  map[string]string
		text string
	}{
		{args: []string{"query"}, text: "1 argument"},
		{args: []string{"query", "a", "b"}, text: "got 2"},
		{args: []string{"query", ""}, text: "0 bytes"},
		{args: []string{"query", strings.Repeat("x", 8193)}, text: "8193 bytes"},
		{args: []string{"query", "up", "--step", "1m"}, text: "--since"},
		{args: []string{"query", "up", "--since", "10ms"}, text: "at least 1s"},
		{args: []string{"query", "up", "--since", "8d"}, text: "from 0s to 7d"},
		{args: []string{"query", "up", "--since=-1h"}, text: "from 0s to 7d"},
		{args: []string{"query", "up", "--since", "soon"}, text: "90s, 15m"},
		{args: []string{"query", "up", "--at", "noon"}, text: "Unix seconds"},
		{args: []string{"query", "up", "--max-bytes", "100"}, text: "from 4096 to 1048576"},
		{args: []string{"rules", "--timeout", "2m"}, text: "from 100ms to 1m"},
		{args: []string{"rules", "--state", "broken"}, text: "broken"},
		{args: []string{"alerts", "--match", "x"}, text: "not a matcher"},
		{args: []string{"alerts", "extra"}, text: "0 argument"},
		{args: []string{"rules"}, env: map[string]string{prefix + "URL": "localhost:9090"}, text: "not an http or https URL"},
		{args: []string{"rules"}, env: map[string]string{prefix + "URL": "http://me:s3cret@host"}, text: "contains a login"},
		{args: []string{"rules"}, env: map[string]string{prefix + "URL": "http://host?token=s3cret"}, text: "query string"},
		{args: []string{"rules"}, env: map[string]string{prefix + "TOKEN": "s3cret", prefix + "USERNAME": "me"}, text: "both a token"},
		{args: []string{"rules"}, env: map[string]string{prefix + "TOKEN": "s3cret", prefix + "TOKEN_FILE": file}, text: "both"},
		{args: []string{"rules"}, env: map[string]string{prefix + "PASSWORD": "s3cret"}, text: "no username"},
		{args: []string{"rules"}, env: map[string]string{prefix + "TOKEN_FILE": file}, text: "more than one line"},
		{args: []string{"rules"}, env: map[string]string{prefix + "TOKEN_FILE": empty}, text: "is empty"},
		{args: []string{"rules"}, env: map[string]string{prefix + "TOKEN_FILE": "/does/not/exist"}, text: "no such file"},
		{args: []string{"rules"}, env: map[string]string{prefix + "CA_FILE": file}, text: "no PEM"},
	} {
		got := b.run(tt.env, tt.args...)
		if got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, tt.text) || !json.Valid([]byte(got.stderr)) {
			t.Errorf("%v: got %+v, want %q", tt.args, got, tt.text)
		}
		if strings.Contains(got.stderr, "s3cret") {
			t.Errorf("%v: a secret was printed: %s", tt.args, got.stderr)
		}
	}
	if len(b.requests) > 0 {
		t.Errorf("sent %v", b.requests)
	}
}

func TestLoginFromFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := newBackend(t)
	var got string
	b.replace["query"] = func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Get("Authorization") }
	b.run(map[string]string{"OPSCTX_PROMETHEUS_TOKEN_FILE": file}, "query", "up")
	if got != "Bearer s3cret" {
		t.Errorf("sent %q", got)
	}
}

func TestPlainHTTPWarning(t *testing.T) {
	b := newBackend(t)
	env := map[string]string{"OPSCTX_PROMETHEUS_TOKEN": "s3cret"}
	if got := b.run(env, "rules", "--dry-run"); strings.Contains(got.stdout, "plain HTTP") {
		t.Errorf("warned about a local address: %s", got.stdout)
	}
	if got := b.run(env, "rules", "--dry-run", "--prometheus-url", "http://prometheus.example"); !strings.Contains(got.stdout, "plain HTTP") {
		t.Errorf("no warning: %s", got.stdout)
	}
}

func TestHelpAndGuide(t *testing.T) {
	b := newBackend(t)
	for _, tt := range []struct {
		args []string
		text string
	}{
		{[]string{"--help"}, "Exit codes:"},
		{[]string{"help"}, "bundle <alert>"},
		{[]string{"query", "-h"}, "--max-series int"},
		{[]string{"guide"}, "# Guide\n"},
		{[]string{"--version"}, `"version":"1.2.3"`},
	} {
		if got := b.run(nil, tt.args...); got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, tt.text) {
			t.Errorf("%v: got %+v", tt.args, got)
		}
	}
}

// Only what is in the output may be reported as cut.
func TestTruncatedTextIsInTheOutput(t *testing.T) {
	b := newBackend(t)
	alert := func(id, instance, note string) string {
		return fmt.Sprintf(`{"fingerprint":"%016s","labels":{"alertname":"A%s","job":"j"},"annotations":{"note":%q},"startsAt":"2026-01-31T13:0%s:00Z"}`,
			id, instance, note, id)
	}
	b.replace["alerts"] = answer(200, "["+alert("2", "2", "short")+","+alert("1", "1", strings.Repeat("x", 2000))+"]")
	b.replace["rules"] = answer(200, `{"status":"success","data":{"groups":[{"name":"g","rules":[{"type":"alerting","name":"A2","query":"x > 1"}]}]}}`)
	for _, args := range [][]string{{"alerts", "--max-items", "1"}, {"bundle", "A2"}} {
		if got := b.run(nil, args...); got.code != 0 || strings.Contains(got.stdout, "text_characters") {
			t.Errorf("%v: got %+v", args, got)
		}
	}
	if got := b.run(nil, "alerts"); !strings.Contains(got.stdout, `"what":"text_characters","limit":"--max-text","kept":1000,"total":2000`) {
		t.Errorf("got %+v", got)
	}
}

func TestFitRange(t *testing.T) {
	end := time.Date(2026, 1, 31, 14, 0, 0, 0, time.UTC)
	for _, length := range []time.Duration{time.Second, 14 * time.Second, time.Minute, time.Hour, day, 3 * day, 7 * day} {
		for points := 2; points <= 500; points++ {
			for _, wanted := range []time.Duration{0, time.Second, time.Minute, day} {
				c := &call{opts: &options{maxPoints: points}, doc: &report.Document{}}
				start, step := c.fitRange(end.Add(-length), end, wanted)
				n := int(end.Sub(start)/step) + 1
				if n > points || step < wanted || end.Sub(start) > length || end.Sub(start)%step != 0 {
					t.Fatalf("%s in %d points, step %s: got step %s, %d points", length, points, wanted, step, n)
				}
			}
		}
	}
}

// Whatever a backend returns, stdout has to stay within --max-bytes.
func TestOutputIsBounded(t *testing.T) {
	b := newBackend(t)
	long := strings.Repeat("x", 5000)
	const n = 210
	alerts, series := make([]string, 0, n), make([]string, 0, n)
	for i := range n {
		alerts = append(alerts, fmt.Sprintf(`{"fingerprint":"%016x","labels":{"alertname":"A","i":"%d","job":%q},"startsAt":"2026-01-31T13:00:00Z"}`, i, i, long))
		series = append(series, fmt.Sprintf(`{"metric":{"job":%q},"values":[%s[1,"1"]]}`, long, strings.Repeat(`[1,"1"],`, 600)))
	}
	b.replace["alerts"] = answer(200, "["+strings.Join(alerts, ",")+"]")
	b.replace["rules"] = answer(200, `{"status":"success","data":{"groups":[{"name":"g","rules":[{"type":"alerting","name":"A","query":"x > 1"}]}]}}`)
	b.replace["query_range"] = answer(200, `{"status":"success","data":{"resultType":"matrix","result":[`+strings.Join(series, ",")+`]}}`)
	for _, args := range [][]string{
		{"alerts", "--max-items", "200", "--max-text", "10000"},
		{"query", "x", "--since", "1h", "--max-series", "100", "--max-points", "500"},
		{"bundle", "0000000000000001"},
		{"bundle", "0000000000000001", "--max-bytes", "6000"},
	} {
		got := b.run(nil, args...)
		limit := 64 << 10
		if args[len(args)-1] == "6000" {
			limit = 6000
		}
		if got.code != 0 || len(got.stdout) > limit || !json.Valid([]byte(got.stdout)) || !strings.Contains(got.stdout, `"truncated":[{`) {
			t.Errorf("%v: exit code %d, %d bytes, %s", args, got.code, len(got.stdout), got.stderr)
		}
	}
}
