package cli

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hellosyed/opsctx/internal/api"
	"github.com/hellosyed/opsctx/internal/matcher"
	"github.com/hellosyed/opsctx/internal/promql"
	"github.com/hellosyed/opsctx/internal/report"
)

// windowData is the output of "window".
type windowData struct {
	Alert  alertInfo   `json:"alert"`
	Rule   *ruleInfo   `json:"rule"`
	Window *windowInfo `json:"window"`
}

// bundleData is the output of "bundle": that of "window" and more.
type bundleData struct {
	windowData
	Silences []silenceInfo  `json:"silences"`
	Related  []relatedAlert `json:"related_alerts"`
}

type windowInfo struct {
	// Query is the rule's expression, without the condition if there is one.
	Query     string `json:"query"`
	Condition string `json:"condition,omitempty"`
	rangeInfo
	// AlertSeriesOnly is true if series that don't belong to the alert were
	// left out, and false if none could be matched to it.
	AlertSeriesOnly bool         `json:"alert_series_only"`
	Series          []seriesInfo `json:"series"`
}

type relatedAlert struct {
	Fingerprint  string            `json:"fingerprint"`
	Name         string            `json:"name"`
	State        string            `json:"state"`
	StartsAt     string            `json:"starts_at"`
	SharedLabels []string          `json:"shared_labels"`
	Labels       map[string]string `json:"labels"`
}

const alertArgument = `The alert is a fingerprint from "opsctx alerts", or an alert name. If the name fits
several alerts, narrow it with --match or use the fingerprint.`

func windowCommand() command {
	return command{
		name: "window", args: "<alert>", nargs: 1, summary: "Show the metric behind an alert around the time it started",
		detail: alertArgument + `

The query is the expression of the alert's rule. A condition such as "> 0.05" is
taken off if possible, to show how the value got there.`,
		flags: windowFlags,
		run:   func(ctx context.Context, c *call) error { return runForAlert(ctx, c, false) },
	}
}

func bundleCommand() command {
	return command{
		name: "bundle", args: "<alert>", nargs: 1, summary: "Collect everything about one alert: rule, window, silences and related alerts",
		detail: alertArgument,
		flags: func(fs *flag.FlagSet, o *options) {
			windowFlags(fs, o)
			o.itemsFlag(fs, "silences and of related alerts")
		},
		run: func(ctx context.Context, c *call) error { return runForAlert(ctx, c, true) },
	}
}

func windowFlags(fs *flag.FlagSet, o *options) {
	o.matchFlag(fs, "only alerts with this label `matcher`, such as instance=web-1; repeatable")
	o.duration(fs, &o.before, "before", 30*time.Minute, time.Minute, day, "`duration` to show before the condition became true")
	o.duration(fs, &o.after, "after", 30*time.Minute, 0, day, "`duration` to show after the alert started")
	o.seriesFlags(fs)
}

// runForAlert runs "window", or "bundle" if full is set.
func runForAlert(ctx context.Context, c *call, full bool) error {
	am, err := c.client(api.Alertmanager)
	if err != nil {
		return err
	}
	prom, err := c.client(api.Prometheus)
	if err != nil {
		return err
	}
	alertsRequest, silencesRequest := api.AlertsRequest(nil), api.SilencesRequest(nil)
	if c.opts.dryRun {
		c.dry(am.Plan(alertsRequest))
		if full {
			c.dry(am.Plan(silencesRequest))
		}
		c.dry(c.planRule(prom)...)
		return nil
	}

	alerts, err := am.Alerts(ctx, alertsRequest)
	if err != nil {
		return err
	}
	alert, err := c.selectAlert(alerts)
	if err != nil {
		return err
	}
	data := &bundleData{windowData: windowData{Alert: c.alertInfo(alert)}}
	if full {
		c.doc.Data = data
		data.Related = c.related(alert, alerts)
		report.Limit(c.doc, &data.Related, c.opts.maxItems, "related_alerts", "--max-items",
			"use opsctx alerts with --match, or raise --max-items")

		silences, err := am.Silences(ctx, silencesRequest)
		if err != nil {
			c.sectionError("silences", err)
		}
		data.Silences = c.silencesFor(alert, silences)
		report.Limit(c.doc, &data.Silences, c.opts.maxItems, "silences", "--max-items",
			"use opsctx silences with --match, or raise --max-items")
	} else {
		c.doc.Data = &data.windowData
	}

	rules, warnings, err := prom.Rules(ctx, api.RulesRequest([]string{alert.Labels["alertname"]}))
	if err != nil {
		return c.sectionOr(full, "rule", err)
	}
	c.warn(warnings...)
	rule, err := c.pickRule(rules, alert)
	if err != nil {
		return c.sectionOr(full, "rule", err)
	}
	info := c.ruleInfo(rule)
	data.Rule = &info

	window, err := c.window(ctx, prom, alert, rule)
	if err != nil {
		return c.sectionOr(full, "window", err)
	}
	data.Window = window
	if len(window.Series) == 0 {
		c.warn("the window has no data: the metric may be gone, or older than what Prometheus keeps")
		if !full {
			c.doc.Status = report.StatusEmpty
		}
	}
	report.Limit(c.doc, &window.Series, c.opts.maxSeries, "series", "--max-series",
		"use opsctx query with label matchers, or raise --max-series")
	return nil
}

// planRule describes the requests that depend on the alert.
func (c *call) planRule(prom *api.Client) []api.PlannedRequest {
	name := c.arg
	if isFingerprint(c.arg) {
		name = "<alertname>"
	}
	rules := prom.Plan(api.RulesRequest([]string{name}))
	if isFingerprint(c.arg) {
		rules.Exact, rules.Note = false, "<alertname> is taken from the alert"
	}

	const placeholder = "<expr>"
	values := prom.Plan(prom.RangeRequest(placeholder, c.now, c.now, time.Second))
	u, err := url.Parse(values.URL)
	if err == nil {
		params := u.Query()
		params.Set("start", "<start>")
		params.Set("end", "<end>")
		params.Set("step", "<step>")
		u.RawQuery = params.Encode()
		values.URL = u.String()
	}
	planned := []api.PlannedRequest{rules, values}
	planned[1].Exact = false
	planned[1].Note = fmt.Sprintf("<expr> is the rule's expression; the range goes from %s before the condition became true to %s after the alert started, or to now",
		orZero(c.opts.before), orZero(c.opts.after))
	for i := range planned {
		planned[i].URL = placeholders.Replace(planned[i].URL)
	}
	return planned
}

// placeholders keeps <placeholders> readable in URLs.
var placeholders = strings.NewReplacer("%3C", "<", "%3E", ">")

func orZero(d duration) string { return cmp.Or(d.String(), "0s") }

// sectionError records that a part of a bundle is missing.
func (c *call) sectionError(section string, err error) {
	e := *report.AsError(err)
	e.Section = section
	c.doc.Errors = append(c.doc.Errors, &e)
}

// sectionOr records err if the command can go on without the section, and
// returns it otherwise.
func (c *call) sectionOr(goOn bool, section string, err error) error {
	if !goOn {
		return err
	}
	c.sectionError(section, err)
	return nil
}

var fingerprint = regexp.MustCompile(`^[0-9a-f]{16}$`)

func isFingerprint(s string) bool { return fingerprint.MatchString(s) }

// selectAlert returns the one alert that the user asked for. It never guesses.
func (c *call) selectAlert(alerts []api.Alert) (api.Alert, error) {
	var found []api.Alert
	for _, a := range alerts {
		if (a.Fingerprint == c.arg || a.Labels["alertname"] == c.arg) && matcher.MatchesAll(c.opts.matchers, a.Labels) {
			found = append(found, a)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return api.Alert{}, &report.Error{
			Code: report.CodeNotFound, Backend: api.Alertmanager,
			Message: fmt.Sprintf("no alert fits %q", c.text.Cut(c.arg)),
			Hint:    "it may be resolved; opsctx alerts --all lists what is there",
		}
	}

	const most = 10
	short := report.Text{Max: 100}
	sortAlerts(found)
	e := &report.Error{
		Code: report.CodeAmbiguous, Backend: api.Alertmanager, CandidatesTotal: len(found),
		Message: fmt.Sprintf("%d alerts fit %q", len(found), c.text.Cut(c.arg)),
		Hint:    "use a fingerprint, or narrow with --match",
	}
	for _, a := range found[:min(len(found), most)] {
		e.Candidates = append(e.Candidates, report.Candidate{
			Fingerprint: a.Fingerprint, StartsAt: rfc3339(a.StartsAt), Labels: short.CutMap(a.Labels),
		})
	}
	return api.Alert{}, e
}

// silencesFor returns the active and pending silences that fit the alert.
func (c *call) silencesFor(alert api.Alert, silences []api.Silence) []silenceInfo {
	var infos []silenceInfo
	sortSilences(silences)
	for _, s := range silences {
		if s.Status.State != "active" && s.Status.State != "pending" {
			continue
		}
		fits := len(s.Matchers) > 0
		for _, m := range s.Matchers {
			parsed, err := m.Matcher()
			fits = fits && err == nil && parsed.Matches(alert.Labels)
		}
		if fits || slices.Contains(alert.Status.SilencedBy, s.ID) {
			infos = append(infos, c.silenceInfo(s))
		}
	}
	return infos
}

// related returns the other alerts that share labels with alert. Those that
// share the most come first, and then those that started closest to it.
func (c *call) related(alert api.Alert, alerts []api.Alert) []relatedAlert {
	type candidate struct {
		api.Alert
		shared   []string
		distance time.Duration
	}
	var found []candidate
	for _, a := range alerts {
		if a.Fingerprint == alert.Fingerprint {
			continue
		}
		var shared []string
		for name, value := range a.Labels {
			if name != "alertname" && name != "severity" && alert.Labels[name] == value {
				shared = append(shared, name)
			}
		}
		if len(shared) > 0 {
			slices.Sort(shared)
			found = append(found, candidate{a, shared, a.StartsAt.Sub(alert.StartsAt).Abs()})
		}
	}
	slices.SortFunc(found, func(a, b candidate) int {
		return cmp.Or(
			cmp.Compare(len(b.shared), len(a.shared)),
			cmp.Compare(a.distance, b.distance),
			cmp.Compare(a.Fingerprint, b.Fingerprint),
		)
	})
	infos := make([]relatedAlert, 0, len(found))
	for _, a := range found {
		info := c.alertInfo(a.Alert)
		infos = append(infos, relatedAlert{
			Fingerprint: info.Fingerprint, Name: info.Name, State: info.State, StartsAt: info.StartsAt,
			SharedLabels: a.shared, Labels: info.Labels,
		})
	}
	return infos
}

// pickRule returns the rule that the alert came from. Rules can share a name,
// so each check below narrows the choice as long as something is left.
func (c *call) pickRule(rules []api.Rule, alert api.Alert) (api.Rule, error) {
	name := alert.Labels["alertname"]
	rules = slices.DeleteFunc(rules, func(r api.Rule) bool { return r.Name != name })
	if len(rules) == 0 {
		return api.Rule{}, &report.Error{
			Code: report.CodeNotFound, Backend: api.Prometheus,
			Message: fmt.Sprintf("this Prometheus has no rule %q", c.text.Cut(name)),
			Hint:    "the alert may come from another Prometheus, or from something else",
		}
	}
	expr := ""
	if u, err := url.Parse(alert.GeneratorURL); err == nil {
		expr = u.Query().Get("g0.expr")
	}
	for _, fits := range []func(api.Rule) bool{
		func(r api.Rule) bool { return ruleLabelsFit(r.Labels, alert.Labels) },
		func(r api.Rule) bool { return r.Query == expr },
		func(r api.Rule) bool {
			for _, active := range r.Alerts {
				if subset(active.Labels, alert.Labels) {
					return true
				}
			}
			return false
		},
	} {
		var left []api.Rule
		for _, r := range rules {
			if fits(r) {
				left = append(left, r)
			}
		}
		if len(left) > 0 {
			rules = left
		}
	}
	if len(rules) > 1 {
		c.warn(fmt.Sprintf("%d rules fit this alert; showing the one in group %q", len(rules), rules[0].Group))
	}
	return rules[0], nil
}

// ruleLabelsFit reports whether an alert can have come from a rule with these
// labels. Templates can't be compared.
func ruleLabelsFit(rule, alert map[string]string) bool {
	for name, value := range rule {
		if !strings.Contains(value, "{{") && alert[name] != value {
			return false
		}
	}
	return true
}

func subset(part, whole map[string]string) bool {
	for name, value := range part {
		if whole[name] != value {
			return false
		}
	}
	return true
}

// window queries the rule's expression around the start of the alert.
func (c *call) window(ctx context.Context, prom *api.Client, alert api.Alert, rule api.Rule) (*windowInfo, error) {
	query, condition, split := promql.SplitCondition(rule.Query)
	if !split {
		query = rule.Query
	}
	if len(query) > maxQuery {
		return nil, &report.Error{
			Code: report.CodeTooLarge, Backend: api.Prometheus,
			Message: fmt.Sprintf("the rule's expression has %d bytes, but opsctx sends at most %d", len(query), maxQuery),
		}
	}

	// The alert started after the condition had been true for a while.
	pending := min(time.Duration(rule.Duration*float64(time.Second)), day)
	start := alert.StartsAt.Add(-pending - time.Duration(c.opts.before)).Truncate(time.Second)
	end := alert.StartsAt.Add(time.Duration(c.opts.after)).Truncate(time.Second)
	if now := c.now.Truncate(time.Second); end.After(now) {
		end = now
	}
	if !start.Before(end) {
		return nil, &report.Error{
			Code: report.CodeBadResponse, Backend: api.Alertmanager,
			Message: "the alert starts in the future", Hint: "check the clocks of this machine and of Prometheus",
		}
	}
	start, step := c.fitRange(start, end, 0)

	result, err := prom.Query(ctx, prom.RangeRequest(query, start, end, step))
	if err != nil {
		return nil, err
	}
	c.warn(result.Warnings...)

	info := &windowInfo{
		Query: c.text.Cut(query), Condition: c.text.Cut(condition),
		rangeInfo: rangeInfo{Start: rfc3339(start), End: rfc3339(end), StepSeconds: step.Seconds()},
	}
	if !split {
		c.warn("the condition could not be taken off the rule's expression, so points may be missing where it was false")
	}
	series := slices.DeleteFunc(slices.Clone(result.Series), func(s api.Series) bool { return !belongs(s.Labels, alert, rule) })
	info.AlertSeriesOnly = len(series) > 0
	if len(series) == 0 {
		series = result.Series
		if len(series) > 0 {
			c.warn("no series has the labels of the alert, so all of them are listed")
		}
	}
	info.Series = c.seriesInfos(series, true)
	c.limitPoints(info.Series)
	return info, nil
}

// belongs reports whether a series fits the alert. The rule may have replaced
// or added labels, and the condition may have dropped some.
func belongs(series map[string]string, alert api.Alert, rule api.Rule) bool {
	for name, value := range series {
		if _, set := rule.Labels[name]; set || name == "__name__" || name == "alertname" {
			continue
		}
		if other, ok := alert.Labels[name]; ok && other != value {
			return false
		}
	}
	return true
}
