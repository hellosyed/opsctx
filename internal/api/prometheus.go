package api

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"time"

	"github.com/hellosyed/opsctx/internal/report"
)

// Rule is an alerting rule as Prometheus returns it.
type Rule struct {
	Group string `json:"-"`
	File  string `json:"-"`

	Name           string            `json:"name"`
	Type           string            `json:"type"`
	Query          string            `json:"query"`
	Duration       float64           `json:"duration"` // "for", in seconds
	KeepFiringFor  float64           `json:"keepFiringFor"`
	Labels         map[string]string `json:"labels"`
	Annotations    map[string]string `json:"annotations"`
	State          string            `json:"state"` // firing, pending, inactive or unknown
	Health         string            `json:"health"`
	LastError      string            `json:"lastError"`
	LastEvaluation time.Time         `json:"lastEvaluation"`
	Alerts         []struct {
		Labels map[string]string `json:"labels"`
		State  string            `json:"state"`
	} `json:"alerts"`
}

// Sample is a time in Unix seconds and a value, which is a string because it
// may be NaN or +Inf. In JSON it is [1700000000, "0.5"], as in Prometheus.
type Sample struct {
	Time  float64
	Value string
}

func (s Sample) MarshalJSON() ([]byte, error) { return json.Marshal([]any{s.Time, s.Value}) }

func (s *Sample) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, &[]any{&s.Time, &s.Value})
}

// Series is one series of a query result.
type Series struct {
	Labels  map[string]string
	Samples []Sample
	// Histograms is the number of native histogram samples, which are not kept.
	Histograms int
}

// QueryResult is the result of an instant or range query.
type QueryResult struct {
	Type     string // vector, matrix, scalar or string
	Series   []Series
	Warnings []string
}

// RulesRequest asks for the alerting rules, or for those with the given names.
func RulesRequest(names []string) Request {
	params := url.Values{"type": {"alert"}}
	for _, name := range names {
		params.Add("rule_name[]", name)
	}
	return Request{Path: "/api/v1/rules", Params: params}
}

// QueryRequest asks for the value of expr at one moment.
func (c *Client) QueryRequest(expr string, at time.Time) Request {
	return Request{Path: "/api/v1/query", Params: url.Values{
		"query": {expr}, "time": {unix(at)}, "timeout": {seconds(c.timeout)},
	}}
}

// RangeRequest asks for the values of expr over time.
func (c *Client) RangeRequest(expr string, start, end time.Time, step time.Duration) Request {
	return Request{Path: "/api/v1/query_range", Params: url.Values{
		"query": {expr}, "start": {unix(start)}, "end": {unix(end)},
		"step": {seconds(step)}, "timeout": {seconds(c.timeout)},
	}}
}

func unix(t time.Time) string {
	return strconv.FormatFloat(float64(t.UnixMilli())/1000, 'f', -1, 64)
}

func seconds(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) }

type envelope struct {
	Status   string          `json:"status"`
	Data     json.RawMessage `json:"data"`
	Warnings []string        `json:"warnings"`
	Infos    []string        `json:"infos"`
}

func (c *Client) data(ctx context.Context, r Request, out any) ([]string, error) {
	var e envelope
	if err := c.get(ctx, r, &e); err != nil {
		return nil, err
	}
	if e.Status != "success" || json.Unmarshal(e.Data, out) != nil {
		return nil, c.fail(report.CodeBadResponse, "prometheus did not answer with the expected JSON", c.urlHint())
	}
	return append(e.Warnings, e.Infos...), nil
}

// Rules sends a RulesRequest.
func (c *Client) Rules(ctx context.Context, r Request) ([]Rule, []string, error) {
	var data struct {
		Groups []struct {
			Name  string `json:"name"`
			File  string `json:"file"`
			Rules []Rule `json:"rules"`
		} `json:"groups"`
	}
	warnings, err := c.data(ctx, r, &data)
	if err != nil {
		return nil, nil, err
	}
	var rules []Rule
	for _, group := range data.Groups {
		for _, rule := range group.Rules {
			if rule.Type != "alerting" {
				continue
			}
			rule.Group, rule.File = group.Name, group.File
			rules = append(rules, rule)
		}
	}
	return rules, warnings, nil
}

// Query sends a QueryRequest or a RangeRequest.
func (c *Client) Query(ctx context.Context, r Request) (*QueryResult, error) {
	var data struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	}
	warnings, err := c.data(ctx, r, &data)
	if err != nil {
		return nil, err
	}
	result := &QueryResult{Type: data.ResultType, Warnings: warnings}
	switch data.ResultType {
	case "scalar", "string":
		var sample Sample
		if json.Unmarshal(data.Result, &sample) == nil {
			result.Series = []Series{{Labels: map[string]string{}, Samples: []Sample{sample}}}
			return result, nil
		}
	case "vector", "matrix":
		var items []struct {
			Metric     map[string]string `json:"metric"`
			Value      *Sample           `json:"value"`
			Values     []Sample          `json:"values"`
			Histogram  json.RawMessage   `json:"histogram"`
			Histograms []json.RawMessage `json:"histograms"`
		}
		if json.Unmarshal(data.Result, &items) == nil {
			for _, item := range items {
				series := Series{Labels: item.Metric, Samples: item.Values, Histograms: len(item.Histograms)}
				if item.Value != nil {
					series.Samples = []Sample{*item.Value}
				}
				if len(item.Histogram) > 0 {
					series.Histograms++
				}
				result.Series = append(result.Series, series)
			}
			return result, nil
		}
	}
	return nil, c.fail(report.CodeBadResponse, "prometheus did not answer with the expected JSON", c.urlHint())
}
