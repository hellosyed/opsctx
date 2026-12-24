package api

import (
	"context"
	"net/url"
	"time"

	"github.com/hellosyed/opsctx/internal/matcher"
)

// Alert is an alert as Alertmanager returns it.
type Alert struct {
	Fingerprint string            `json:"fingerprint"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	StartsAt    time.Time         `json:"startsAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
	// GeneratorURL links to the expression in Prometheus.
	GeneratorURL string `json:"generatorURL"`
	Receivers    []struct {
		Name string `json:"name"`
	} `json:"receivers"`
	Status struct {
		State       string   `json:"state"`
		SilencedBy  []string `json:"silencedBy"`
		InhibitedBy []string `json:"inhibitedBy"`
		MutedBy     []string `json:"mutedBy"`
	} `json:"status"`
}

// Suppressed reports whether the alert is silenced, inhibited or muted, so
// that nobody is notified about it.
func (a Alert) Suppressed() bool {
	return a.Status.State == "suppressed" ||
		len(a.Status.SilencedBy)+len(a.Status.InhibitedBy)+len(a.Status.MutedBy) > 0
}

// Silence is a silence as Alertmanager returns it.
type Silence struct {
	ID     string `json:"id"`
	Status struct {
		State string `json:"state"` // active, pending or expired
	} `json:"status"`
	Matchers  []SilenceMatcher `json:"matchers"`
	StartsAt  time.Time        `json:"startsAt"`
	EndsAt    time.Time        `json:"endsAt"`
	CreatedBy string           `json:"createdBy"`
	Comment   string           `json:"comment"`
}

type SilenceMatcher struct {
	Name    string `json:"name"`
	Value   string `json:"value"`
	IsRegex bool   `json:"isRegex"`
	IsEqual *bool  `json:"isEqual"` // true if missing
}

// Matcher converts m. It fails if Alertmanager accepts a regular expression
// that Go does not.
func (m SilenceMatcher) Matcher() (matcher.Matcher, error) {
	return matcher.New(m.Name, m.Value, m.IsRegex, m.IsEqual == nil || *m.IsEqual)
}

// AlertsRequest asks for the alerts that fit the matchers, including the
// suppressed ones.
func AlertsRequest(matchers []matcher.Matcher) Request {
	return Request{Path: "/api/v2/alerts", Params: filter(matchers)}
}

// SilencesRequest asks for the silences whose own matchers fit the matchers.
func SilencesRequest(matchers []matcher.Matcher) Request {
	return Request{Path: "/api/v2/silences", Params: filter(matchers)}
}

func filter(matchers []matcher.Matcher) url.Values {
	params := url.Values{}
	for _, m := range matchers {
		params.Add("filter", m.String())
	}
	return params
}

// Alerts sends an AlertsRequest.
func (c *Client) Alerts(ctx context.Context, r Request) ([]Alert, error) {
	var alerts []Alert
	err := c.get(ctx, r, &alerts)
	return alerts, err
}

// Silences sends a SilencesRequest.
func (c *Client) Silences(ctx context.Context, r Request) ([]Silence, error) {
	var silences []Silence
	err := c.get(ctx, r, &silences)
	return silences, err
}
