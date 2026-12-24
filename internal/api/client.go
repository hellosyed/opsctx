// Package api reads from Prometheus and Alertmanager. It can only send GET
// requests.
package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hellosyed/opsctx/internal/report"
)

const (
	Prometheus   = "prometheus"
	Alertmanager = "alertmanager"
)

// DefaultMaxBody is the largest response that is read.
const DefaultMaxBody = 16 << 20

// Backend is where one of the two services is and how to log in to it.
type Backend struct {
	Name     string // Prometheus or Alertmanager
	URL      *url.URL
	Token    string
	Username string
	Password string
	CA       *x509.CertPool // nil for the system's own
}

// Request is a GET request to a backend.
type Request struct {
	Path   string // below the backend's URL, such as /api/v1/rules
	Params url.Values
}

// Client sends requests to one backend.
type Client struct {
	backend   Backend
	timeout   time.Duration
	maxBody   int64
	userAgent string
	http      *http.Client
}

func NewClient(b Backend, timeout time.Duration, maxBody int64, userAgent string) *Client {
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSClientConfig:     &tls.Config{RootCAs: b.CA, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: timeout,
		ForceAttemptHTTP2:   true,
	}
	return &Client{
		backend: b, timeout: timeout, maxBody: maxBody, userAgent: userAgent,
		http: &http.Client{
			Transport: getOnly{transport},
			// A redirect could take the credentials somewhere else.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// getOnly makes sure that opsctx stays read-only, whatever the code above does.
type getOnly struct{ next http.RoundTripper }

func (t getOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet || r.Body != nil {
		return nil, fmt.Errorf("refused to send a %s request: opsctx is read-only", r.Method)
	}
	return t.next.RoundTrip(r)
}

// PlannedRequest is a request as --dry-run shows it.
type PlannedRequest struct {
	Backend string            `json:"backend"`
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	Timeout string            `json:"timeout"`
	// Exact is false if parts of the URL depend on an earlier response. Those
	// parts are written as <placeholders>.
	Exact bool   `json:"exact"`
	Note  string `json:"note,omitempty"`
}

// Plan describes the request that Get would send, without the credentials.
func (c *Client) Plan(r Request) PlannedRequest {
	headers := map[string]string{"Accept": "application/json", "User-Agent": c.userAgent}
	switch {
	case c.backend.Token != "":
		headers["Authorization"] = "Bearer [redacted]"
	case c.backend.Username != "":
		headers["Authorization"] = "Basic [redacted]"
	}
	return PlannedRequest{
		Backend: c.backend.Name, Method: http.MethodGet, URL: c.url(r),
		Headers: headers, Timeout: c.timeout.String(), Exact: true,
	}
}

func (c *Client) url(r Request) string {
	u := *c.backend.URL
	u.Path = strings.TrimRight(u.Path, "/") + r.Path
	u.RawPath = ""
	u.RawQuery = r.Params.Encode()
	return u.String()
}

// get sends r and decodes the JSON response into out.
func (c *Client) get(ctx context.Context, r Request, out any) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url(r), http.NoBody)
	if err != nil {
		return c.fail(report.CodeInternal, "could not build the request", "")
	}
	req.Body = nil
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	switch {
	case c.backend.Token != "":
		req.Header.Set("Authorization", "Bearer "+c.backend.Token)
	case c.backend.Username != "":
		req.SetBasicAuth(c.backend.Username, c.backend.Password)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return c.connectionError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody+1))
	if err != nil {
		return c.connectionError(err)
	}
	if err := c.statusError(resp, body); err != nil {
		return err
	}
	if int64(len(body)) > c.maxBody {
		return c.fail(report.CodeTooLarge,
			fmt.Sprintf("%s sent more than %d bytes, so the response was dropped", c.backend.Name, c.maxBody),
			"ask for less: add matchers, aggregate the query, or shorten the time range")
	}
	if err := json.Unmarshal(body, out); err != nil {
		return c.fail(report.CodeBadResponse, c.backend.Name+" did not answer with the expected JSON", c.urlHint())
	}
	return nil
}

func (c *Client) statusError(resp *http.Response, body []byte) error {
	name, status := c.backend.Name, resp.StatusCode
	if status == http.StatusOK {
		return nil
	}

	// Prometheus explains errors in its usual envelope, Alertmanager in a string.
	var detail struct {
		ErrorType string `json:"errorType"`
		Error     string `json:"error"`
	}
	var text string
	if json.Unmarshal(body, &detail) != nil && json.Unmarshal(body, &text) == nil {
		detail.Error = text
	}
	message := fmt.Sprintf("%s answered with HTTP %d", name, status)
	if detail.Error != "" {
		message += ": " + detail.Error
	}

	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return c.fail(report.CodeAuth, message,
			fmt.Sprintf("check %[1]s_TOKEN, or %[1]s_USERNAME and %[1]s_PASSWORD", EnvPrefix(name)))
	case detail.ErrorType == "timeout" || detail.ErrorType == "canceled" || status == http.StatusGatewayTimeout:
		return c.fail(report.CodeTimeout, message, "raise --timeout, simplify the query or shorten the time range")
	case status == http.StatusBadGateway || status == http.StatusServiceUnavailable:
		return c.fail(report.CodeUnreachable, message, "the service may be starting or down")
	case status >= 300 && status < 400:
		return c.fail(report.CodeBadResponse, message+", a redirect, which opsctx does not follow",
			"the URL may be incomplete, or behind a login page")
	case status == http.StatusNotFound:
		return c.fail(report.CodeRejected, message, c.urlHint())
	}
	return c.fail(report.CodeRejected, message, "")
}

func (c *Client) connectionError(err error) error {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return c.fail(report.CodeTimeout, fmt.Sprintf("%s did not answer within %s", c.backend.Name, c.timeout),
			"raise --timeout, or ask for less")
	}
	// The outer error repeats the whole URL.
	if urlErr, ok := errors.AsType[*url.Error](err); ok {
		err = urlErr.Err
	}
	return c.fail(report.CodeUnreachable, fmt.Sprintf("could not reach %s: %v", c.backend.Name, err),
		"check "+EnvPrefix(c.backend.Name)+"_URL and the network")
}

func (c *Client) urlHint() string {
	return fmt.Sprintf("check that %s_URL is the base URL of %s, including any path prefix", EnvPrefix(c.backend.Name), c.backend.Name)
}

// fail builds an error and makes sure that no credentials are in it, in case
// a backend or proxy repeats what it was sent.
func (c *Client) fail(code report.Code, message, hint string) error {
	basic := ""
	if c.backend.Username != "" {
		basic = base64.StdEncoding.EncodeToString([]byte(c.backend.Username + ":" + c.backend.Password))
	}
	for _, secret := range []string{c.backend.Token, basic, c.backend.Password} {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "[redacted]")
		}
	}
	const maxMessage = 1000
	if runes := []rune(message); len(runes) > maxMessage {
		message = string(runes[:maxMessage]) + "…"
	}
	return &report.Error{Code: code, Message: message, Hint: hint, Backend: c.backend.Name}
}

// EnvPrefix returns what the names of a backend's environment variables start
// with, such as OPSCTX_PROMETHEUS.
func EnvPrefix(backend string) string { return "OPSCTX_" + strings.ToUpper(backend) }
