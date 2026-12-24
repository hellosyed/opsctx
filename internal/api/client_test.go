package api

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hellosyed/opsctx/internal/report"
)

func client(t *testing.T, b Backend, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return clientFor(t, b, server.URL, time.Second)
}

func clientFor(t *testing.T, b Backend, rawURL string, timeout time.Duration) *Client {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	b.URL = u
	if b.Name == "" {
		b.Name = Prometheus
	}
	return NewClient(b, timeout, 2000, "opsctx/test")
}

func TestErrors(t *testing.T) {
	for name, tt := range map[string]struct {
		status int
		body   string
		code   report.Code
		text   string
	}{
		"unauthorized":   {401, `Unauthorized`, report.CodeAuth, "HTTP 401"},
		"forbidden":      {403, ``, report.CodeAuth, "HTTP 403"},
		"redirect":       {302, ``, report.CodeBadResponse, "redirect"},
		"wrong path":     {404, `<html>`, report.CodeRejected, "HTTP 404"},
		"bad query":      {400, `{"status":"error","errorType":"bad_data","error":"parse error"}`, report.CodeRejected, "parse error"},
		"alertmanager":   {400, `"bad matcher"`, report.CodeRejected, "bad matcher"},
		"query timeout":  {503, `{"status":"error","errorType":"timeout","error":"query timed out"}`, report.CodeTimeout, "query timed out"},
		"gateway":        {502, `<html>`, report.CodeUnreachable, "HTTP 502"},
		"slow gateway":   {504, ``, report.CodeTimeout, "HTTP 504"},
		"server error":   {500, ``, report.CodeRejected, "HTTP 500"},
		"not JSON":       {200, `<html>login</html>`, report.CodeBadResponse, "JSON"},
		"other JSON":     {200, `{"hello":"world"}`, report.CodeBadResponse, "JSON"},
		"too large":      {200, strings.Repeat(" ", 2001), report.CodeTooLarge, "more than 2000 bytes"},
		"secret in text": {400, `{"error":"bad header Bearer s3cret"}`, report.CodeRejected, "[redacted]"},
		"long text":      {400, `{"error":"` + strings.Repeat("x", 1500) + `"}`, report.CodeRejected, "x…"},
	} {
		t.Run(name, func(t *testing.T) {
			c := client(t, Backend{Token: "s3cret"}, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", "http://127.0.0.1:1/login")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			})
			_, _, err := c.Rules(context.Background(), RulesRequest(nil))
			e := report.AsError(err)
			if e.Code != tt.code || !strings.Contains(e.Message, tt.text) || e.Backend != Prometheus {
				t.Errorf("got %+v", e)
			}
			if strings.Contains(e.Message, "s3cret") {
				t.Errorf("the token is in %q", e.Message)
			}
		})
	}
}

func TestConnectionErrors(t *testing.T) {
	c := clientFor(t, Backend{}, "http://127.0.0.1:1", time.Second)
	_, err := c.Query(t.Context(), c.QueryRequest("up", time.Now()))
	if e := report.AsError(err); e.Code != report.CodeUnreachable || strings.Contains(e.Message, "/api/v1") {
		t.Errorf("got %+v", e)
	}

	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer server.Close()
	defer close(release)
	c = clientFor(t, Backend{}, server.URL, 50*time.Millisecond)
	_, err = c.Query(t.Context(), c.QueryRequest("up", time.Now()))
	if e := report.AsError(err); e.Code != report.CodeTimeout {
		t.Errorf("got %+v", e)
	}
}

// The plan has to be what is really sent, apart from the credentials.
func TestPlanIsWhatIsSent(t *testing.T) {
	for _, b := range []Backend{{Token: "s3cret"}, {Username: "me", Password: "s3cret"}, {}} {
		var got *http.Request
		c := client(t, b, func(_ http.ResponseWriter, r *http.Request) { got = r })
		c.backend.URL = c.backend.URL.JoinPath("prefix/")
		now := time.UnixMilli(1700000000500)
		for _, request := range []Request{
			RulesRequest([]string{"A b"}),
			c.QueryRequest(`up{a="b"} > 1`, now),
			c.RangeRequest("up", now.Add(-time.Hour), now, 90*time.Second),
		} {
			_, _ = c.Query(t.Context(), request)
			plan := c.Plan(request)
			if sent := "http://" + got.Host + got.RequestURI; sent != plan.URL || got.Method != plan.Method {
				t.Errorf("sent %s %s, planned %s %s", got.Method, sent, plan.Method, plan.URL)
			}
			if !strings.HasPrefix(got.URL.Path, "/prefix/api/") {
				t.Errorf("lost the path prefix: %s", got.URL.Path)
			}
			for name, value := range plan.Headers {
				scheme, _, _ := strings.Cut(value, " [redacted]")
				if !strings.HasPrefix(got.Header.Get(name), scheme) || strings.Contains(value, "s3cret") {
					t.Errorf("sent %s %q, planned %q", name, got.Header.Get(name), value)
				}
			}
			if (got.Header.Get("Authorization") == "") != (plan.Headers["Authorization"] == "") {
				t.Error("the plan and the request don't agree on the login")
			}
		}
	}
}

func TestOnlyGet(t *testing.T) {
	sent := false
	c := client(t, Backend{}, func(http.ResponseWriter, *http.Request) { sent = true })
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodHead} {
		req, err := http.NewRequestWithContext(t.Context(), method, c.backend.URL.String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := c.http.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			t.Errorf("%s was allowed", method)
		}
	}
	if sent {
		t.Error("a request was sent")
	}
}

func TestCertificateAuthority(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `[]`)
	}))
	defer server.Close()
	c := clientFor(t, Backend{Name: Alertmanager}, server.URL, time.Second)
	if _, err := c.Alerts(t.Context(), AlertsRequest(nil)); report.AsError(err).Code != report.CodeUnreachable {
		t.Errorf("an unknown certificate gave %v", err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	c = clientFor(t, Backend{Name: Alertmanager, CA: pool}, server.URL, time.Second)
	if _, err := c.Alerts(t.Context(), AlertsRequest(nil)); err != nil {
		t.Error(err)
	}
}

func TestQueryResults(t *testing.T) {
	for body, check := range map[string]func(*QueryResult) bool{
		`{"resultType":"scalar","result":[1,"2"]}`: func(r *QueryResult) bool { return r.Series[0].Samples[0] == Sample{1, "2"} },
		`{"resultType":"string","result":[1,"x"]}`: func(r *QueryResult) bool { return r.Series[0].Samples[0].Value == "x" },
		`{"resultType":"vector","result":[{"metric":{"a":"b"},"value":[1.5,"NaN"]}]}`: func(r *QueryResult) bool {
			return r.Series[0].Labels["a"] == "b" && r.Series[0].Samples[0] == Sample{1.5, "NaN"}
		},
		`{"resultType":"vector","result":[{"metric":{},"histogram":[1,{"count":"3"}]}]}`: func(r *QueryResult) bool {
			return r.Series[0].Histograms == 1 && len(r.Series[0].Samples) == 0
		},
		`{"resultType":"matrix","result":[{"metric":{},"values":[[1,"1"],[2,"+Inf"]],"histograms":[[3,{}],[4,{}]]}]}`: func(r *QueryResult) bool {
			return r.Series[0].Histograms == 2 && len(r.Series[0].Samples) == 2
		},
	} {
		c := client(t, Backend{}, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"status":"success","data":`+body+`}`)
		})
		result, err := c.Query(t.Context(), c.QueryRequest("x", time.Now()))
		if err != nil || !check(result) {
			t.Errorf("%s: got %+v, %v", body, result, err)
		}
	}
}
