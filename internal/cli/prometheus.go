package cli

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/hellosyed/opsctx/internal/api"
	"github.com/hellosyed/opsctx/internal/report"
)

type rulesData struct {
	Counts ruleCounts `json:"counts"`
	Rules  []ruleInfo `json:"rules"`
}

type ruleCounts struct {
	Firing   int `json:"firing"`
	Pending  int `json:"pending"`
	Inactive int `json:"inactive"`
	Other    int `json:"other"`
}

type ruleInfo struct {
	Name                 string            `json:"name"`
	Group                string            `json:"group"`
	File                 string            `json:"file"`
	State                string            `json:"state"`
	Expr                 string            `json:"expr"`
	ForSeconds           float64           `json:"for_seconds"`
	KeepFiringForSeconds float64           `json:"keep_firing_for_seconds"`
	Labels               map[string]string `json:"labels"`
	Annotations          map[string]string `json:"annotations"`
	ActiveAlerts         int               `json:"active_alerts"`
	Health               string            `json:"health"`
	LastError            string            `json:"last_error,omitempty"`
	LastEvaluation       string            `json:"last_evaluation"`
}

var ruleStates = []string{"firing", "pending", "inactive"}

func rulesCommand() command {
	return command{
		name: "rules", summary: "List alerting rules from Prometheus, firing ones first",
		flags: func(fs *flag.FlagSet, o *options) {
			fs.Var(&o.names, "name", "only rules with this alert `name`; repeatable")
			fs.StringVar(&o.state, "state", "", "only rules in this `state`: firing, pending or inactive")
			o.itemsFlag(fs, "rules")
		},
		run: runRules,
	}
}

func runRules(ctx context.Context, c *call) error {
	state := c.opts.state
	if state != "" && !slices.Contains(ruleStates, state) {
		return report.Usage(fmt.Sprintf("--state is %q", state), "use firing, pending or inactive")
	}
	prom, err := c.client(api.Prometheus)
	if err != nil {
		return err
	}
	request := api.RulesRequest(c.opts.names)
	if c.dry(prom.Plan(request)) {
		return nil
	}
	rules, warnings, err := prom.Rules(ctx, request)
	if err != nil {
		return err
	}
	c.warn(warnings...)

	data := &rulesData{}
	var shown []api.Rule
	slices.SortStableFunc(rules, func(a, b api.Rule) int {
		return cmp.Or(cmp.Compare(stateRank(a.State), stateRank(b.State)), cmp.Compare(a.Group, b.Group), cmp.Compare(a.Name, b.Name))
	})
	for _, r := range rules {
		switch r.State {
		case "firing":
			data.Counts.Firing++
		case "pending":
			data.Counts.Pending++
		case "inactive":
			data.Counts.Inactive++
		default:
			data.Counts.Other++
		}
		if state == "" || r.State == state {
			shown = append(shown, r)
		}
	}
	if len(shown) == 0 {
		c.doc.Status = report.StatusEmpty
	}
	c.doc.Data = data
	const hint = "narrow with --name or --state, or raise --max-items"
	for _, r := range report.Limit(c.doc, shown, c.opts.maxItems, "rules", "--max-items", hint) {
		data.Rules = append(data.Rules, c.ruleInfo(r))
	}
	report.AllowTrim(c.doc, &data.Rules, "rules", hint)
	return nil
}

func stateRank(state string) int {
	if i := slices.Index(ruleStates, state); i >= 0 {
		return i
	}
	return len(ruleStates)
}

func (c *call) ruleInfo(r api.Rule) ruleInfo {
	return ruleInfo{
		Name: r.Name, Group: r.Group, File: r.File, State: r.State, Expr: c.text.Cut(r.Query),
		ForSeconds: r.Duration, KeepFiringForSeconds: r.KeepFiringFor,
		Labels: c.text.CutMap(r.Labels), Annotations: c.text.CutMap(r.Annotations), ActiveAlerts: len(r.Alerts),
		Health: r.Health, LastError: c.text.Cut(r.LastError), LastEvaluation: rfc3339(r.LastEvaluation),
	}
}

type queryData struct {
	Query      string       `json:"query"`
	ResultType string       `json:"result_type"`
	At         string       `json:"at,omitempty"`
	Range      *rangeInfo   `json:"range,omitempty"`
	Series     []seriesInfo `json:"series"`
}

type rangeInfo struct {
	Start       string  `json:"start"`
	End         string  `json:"end"`
	StepSeconds float64 `json:"step_seconds"`
}

type seriesInfo struct {
	Labels map[string]string `json:"labels"`
	// Summary is there for ranges only. It covers the points below.
	Summary          *summary     `json:"summary,omitempty"`
	Points           []api.Sample `json:"points"`
	HistogramSamples int          `json:"histogram_samples,omitempty"`
}

type summary struct {
	Points int    `json:"points"`
	First  string `json:"first"`
	Last   string `json:"last"`
	Min    string `json:"min"`
	Max    string `json:"max"`
}

func queryCommand() command {
	return command{
		name: "query", args: "<promql>", nargs: 1, summary: "Run a PromQL query, at one moment or over a range",
		detail: "With --since it is a range query. Put the query in single quotes.",
		flags: func(fs *flag.FlagSet, o *options) {
			fs.Var(&o.at, "at", "`time` of the query, or the end of the range, such as 2026-01-31T14:00:00Z (default now)")
			o.duration(fs, &o.since, "since", 0, 0, 7*day, "`duration` of the range; without it the query is for one moment")
			o.duration(fs, &o.step, "step", 0, 0, day, "`duration` between points; without it the range decides")
			o.seriesFlags(fs)
		},
		run: runQuery,
	}
}

func runQuery(ctx context.Context, c *call) error {
	if c.arg == "" || len(c.arg) > maxQuery {
		return report.Usage(fmt.Sprintf("the query has %d bytes, but has to have from 1 to %d", len(c.arg), maxQuery), "")
	}
	since, step := time.Duration(c.opts.since), time.Duration(c.opts.step)
	if step > 0 && since == 0 {
		return report.Usage("--step needs --since", "add --since, or leave out --step")
	}
	if (since > 0 && since < time.Second) || (step > 0 && step < time.Second) {
		return report.Usage("--since and --step have to be at least 1s", "")
	}
	prom, err := c.client(api.Prometheus)
	if err != nil {
		return err
	}
	at := c.opts.at.Time
	if at.IsZero() {
		at = c.now.Truncate(time.Second)
	}

	data := &queryData{Query: c.text.Cut(c.arg)}
	request := prom.QueryRequest(c.arg, at)
	if since > 0 {
		var start time.Time
		start, step = c.fitRange(at.Add(-since), at, step)
		request = prom.RangeRequest(c.arg, start, at, step)
		data.Range = &rangeInfo{Start: rfc3339(start), End: rfc3339(at), StepSeconds: step.Seconds()}
	} else {
		data.At = rfc3339(at)
	}
	if c.dry(prom.Plan(request)) {
		return nil
	}
	result, err := prom.Query(ctx, request)
	if err != nil {
		return err
	}
	c.warn(result.Warnings...)
	data.ResultType = result.Type
	if len(result.Series) == 0 {
		c.doc.Status = report.StatusEmpty
	}
	c.doc.Data = data
	c.listSeries(&data.Series, result.Series, since > 0,
		"narrow with label matchers, aggregate with sum by (...) or topk, or raise --max-series")
	return nil
}

// steps are the distances between points that opsctx chooses from.
var steps = []time.Duration{
	15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute,
	30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, day,
}

// fitRange returns a start and step that give at most --max-points points and
// put the last one at the end. A step of 0 means that opsctx chooses.
func (c *call) fitRange(start, end time.Time, step time.Duration) (time.Time, time.Duration) {
	length := end.Sub(start)
	smallest := length / time.Duration(c.opts.maxPoints-1)
	switch {
	case step == 0 && length <= steps[0]:
		step = max(length, time.Second)
	case step == 0 || step < smallest:
		wanted := step
		step = (smallest + day - 1) / day * day // whole days, if no step below is long enough
		for _, s := range steps {
			if s >= smallest {
				step = s
				break
			}
		}
		if wanted > 0 {
			c.doc.AddTruncation(report.Truncation{
				What: "points_per_series", Limit: "--max-points", Kept: int(length/step) + 1, Total: int(length/wanted) + 1,
				Hint: "the step is longer than asked for; shorten the range, or raise --max-points",
			})
		}
	}
	return end.Add(-(length / step) * step), step
}

// listSeries fills list, within the limits.
func (c *call) listSeries(list *[]seriesInfo, series []api.Series, summarize bool, hint string) {
	histograms := false
	kept, total := 0, 0
	for _, s := range report.Limit(c.doc, series, c.opts.maxSeries, "series", "--max-series", hint) {
		// opsctx asks for fewer points than this, except in a query for raw samples.
		if n := len(s.Samples); n > c.opts.maxPoints {
			s.Samples = s.Samples[n-c.opts.maxPoints:]
			kept, total = kept+c.opts.maxPoints, total+n
		}
		info := seriesInfo{Labels: c.text.CutMap(s.Labels), Points: s.Samples, HistogramSamples: s.Histograms}
		if info.Points == nil {
			info.Points = []api.Sample{}
		}
		if summarize && len(s.Samples) > 0 {
			info.Summary = summarizeSamples(s.Samples)
		}
		histograms = histograms || s.Histograms > 0
		*list = append(*list, info)
	}
	if total > 0 {
		c.doc.AddTruncation(report.Truncation{
			What: "points", Limit: "--max-points", Kept: kept, Total: total,
			Hint: "a query that ends in [duration] returns raw samples; use --since instead, or raise --max-points",
		})
	}
	if histograms {
		c.warn("native histogram samples are only counted; use histogram_quantile() or histogram_avg() to get numbers")
	}
	report.AllowTrim(c.doc, list, "series", hint)
}

func summarizeSamples(samples []api.Sample) *summary {
	s := &summary{Points: len(samples), First: samples[0].Value, Last: samples[len(samples)-1].Value, Min: "NaN", Max: "NaN"}
	least, most := math.NaN(), math.NaN()
	for _, sample := range samples {
		v, err := strconv.ParseFloat(sample.Value, 64)
		if err != nil || math.IsNaN(v) {
			continue
		}
		if math.IsNaN(least) || v < least {
			least, s.Min = v, sample.Value
		}
		if math.IsNaN(most) || v > most {
			most, s.Max = v, sample.Value
		}
	}
	return s
}

// warn adds warnings to the document, but not without end.
func (c *call) warn(warnings ...string) {
	const most = 10
	for _, w := range warnings {
		if len(c.doc.Warnings) < most {
			c.doc.Warnings = append(c.doc.Warnings, c.text.Cut(w))
		}
	}
}
