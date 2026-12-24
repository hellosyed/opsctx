package cli

import (
	"cmp"
	"context"
	"flag"
	"slices"
	"time"

	"github.com/hellosyed/opsctx/internal/api"
	"github.com/hellosyed/opsctx/internal/matcher"
	"github.com/hellosyed/opsctx/internal/report"
)

type alertsData struct {
	Counts alertCounts `json:"counts"`
	Alerts []alertInfo `json:"alerts"`
}

type alertCounts struct {
	Active     int `json:"active"`
	Suppressed int `json:"suppressed"`
}

type alertInfo struct {
	Fingerprint string            `json:"fingerprint"`
	Name        string            `json:"name"`
	State       string            `json:"state"` // active or suppressed
	StartsAt    string            `json:"starts_at"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	Receivers   []string          `json:"receivers"`
	SilencedBy  []string          `json:"silenced_by,omitempty"`
	InhibitedBy []string          `json:"inhibited_by,omitempty"`
	MutedBy     []string          `json:"muted_by,omitempty"`
}

func alertsCommand() command {
	return command{
		name: "alerts", summary: "List firing alerts from Alertmanager, the newest first",
		detail: "Silenced, inhibited and muted alerts are counted, but only listed with --all.",
		flags: func(fs *flag.FlagSet, o *options) {
			o.matchFlag(fs, "only alerts with this label `matcher`, such as severity=page; repeatable")
			fs.BoolVar(&o.all, "all", false, "also list suppressed alerts")
			o.itemsFlag(fs, "alerts")
		},
		run: runAlerts,
	}
}

func runAlerts(ctx context.Context, c *call) error {
	am, err := c.client(api.Alertmanager)
	if err != nil {
		return err
	}
	request := api.AlertsRequest(c.opts.matchers)
	if c.dry(am.Plan(request)) {
		return nil
	}
	alerts, err := am.Alerts(ctx, request)
	if err != nil {
		return err
	}

	data := &alertsData{}
	var shown []api.Alert
	sortAlerts(alerts)
	for _, a := range alerts {
		if a.Suppressed() {
			data.Counts.Suppressed++
			if !c.opts.all {
				continue
			}
		} else {
			data.Counts.Active++
		}
		shown = append(shown, a)
	}
	if len(shown) == 0 {
		c.doc.Status = report.StatusEmpty
	}
	c.doc.Data = data
	const hint = "narrow with --match, or raise --max-items"
	for _, a := range report.Limit(c.doc, shown, c.opts.maxItems, "alerts", "--max-items", hint) {
		data.Alerts = append(data.Alerts, c.alertInfo(a))
	}
	report.AllowTrim(c.doc, &data.Alerts, "alerts", hint)
	return nil
}

func sortAlerts(alerts []api.Alert) {
	slices.SortFunc(alerts, func(a, b api.Alert) int {
		return cmp.Or(b.StartsAt.Compare(a.StartsAt), cmp.Compare(a.Fingerprint, b.Fingerprint))
	})
}

func alertState(a api.Alert) string {
	if a.Suppressed() {
		return "suppressed"
	}
	return "active"
}

func (c *call) alertInfo(a api.Alert) alertInfo {
	info := alertInfo{
		Fingerprint: a.Fingerprint, Name: c.text.Cut(a.Labels["alertname"]), State: alertState(a), StartsAt: rfc3339(a.StartsAt),
		Labels: c.text.CutMap(a.Labels), Annotations: c.text.CutMap(a.Annotations), Receivers: []string{},
		SilencedBy: a.Status.SilencedBy, InhibitedBy: a.Status.InhibitedBy, MutedBy: a.Status.MutedBy,
	}
	for _, r := range a.Receivers {
		info.Receivers = append(info.Receivers, r.Name)
	}
	return info
}

type silencesData struct {
	Counts   silenceCounts `json:"counts"`
	Silences []silenceInfo `json:"silences"`
}

type silenceCounts struct {
	Active  int `json:"active"`
	Pending int `json:"pending"`
	Expired int `json:"expired"`
}

type silenceInfo struct {
	ID        string   `json:"id"`
	State     string   `json:"state"`
	Matchers  []string `json:"matchers"`
	StartsAt  string   `json:"starts_at"`
	EndsAt    string   `json:"ends_at"`
	CreatedBy string   `json:"created_by"`
	Comment   string   `json:"comment"`
}

func silencesCommand() command {
	return command{
		name: "silences", summary: "List active and pending silences from Alertmanager",
		detail: "Expired silences are counted, but only listed with --all.",
		flags: func(fs *flag.FlagSet, o *options) {
			o.matchFlag(fs, "only silences that have a matcher on this label and value, such as service=checkout; repeatable")
			fs.BoolVar(&o.all, "all", false, "also list expired silences")
			o.itemsFlag(fs, "silences")
		},
		run: runSilences,
	}
}

func runSilences(ctx context.Context, c *call) error {
	am, err := c.client(api.Alertmanager)
	if err != nil {
		return err
	}
	request := api.SilencesRequest(c.opts.matchers)
	if c.dry(am.Plan(request)) {
		return nil
	}
	silences, err := am.Silences(ctx, request)
	if err != nil {
		return err
	}

	data := &silencesData{}
	var shown []api.Silence
	sortSilences(silences)
	for _, s := range silences {
		switch s.Status.State {
		case "active":
			data.Counts.Active++
		case "pending":
			data.Counts.Pending++
		default:
			data.Counts.Expired++
			if !c.opts.all {
				continue
			}
		}
		shown = append(shown, s)
	}
	if len(shown) == 0 {
		c.doc.Status = report.StatusEmpty
	}
	c.doc.Data = data
	c.listSilences(&data.Silences, shown, "narrow with --match, or raise --max-items")
	return nil
}

// listSilences fills list, within the limits.
func (c *call) listSilences(list *[]silenceInfo, silences []api.Silence, hint string) {
	for _, s := range report.Limit(c.doc, silences, c.opts.maxItems, "silences", "--max-items", hint) {
		*list = append(*list, c.silenceInfo(s))
	}
	report.AllowTrim(c.doc, list, "silences", hint)
}

// sortSilences puts active silences first, then pending and expired ones, and
// those that end first at the top.
func sortSilences(silences []api.Silence) {
	rank := map[string]int{"active": 0, "pending": 1, "expired": 2}
	slices.SortFunc(silences, func(a, b api.Silence) int {
		return cmp.Or(
			cmp.Compare(rank[a.Status.State], rank[b.Status.State]),
			a.EndsAt.Compare(b.EndsAt),
			cmp.Compare(a.ID, b.ID),
		)
	})
}

func (c *call) silenceInfo(s api.Silence) silenceInfo {
	info := silenceInfo{
		ID: s.ID, State: s.Status.State, Matchers: []string{}, StartsAt: rfc3339(s.StartsAt), EndsAt: rfc3339(s.EndsAt),
		CreatedBy: c.text.Cut(s.CreatedBy), Comment: c.text.Cut(s.Comment),
	}
	for _, m := range s.Matchers {
		text := matcher.Matcher{Name: m.Name, Value: m.Value, Regex: m.IsRegex, Equal: m.IsEqual == nil || *m.IsEqual}.String()
		info.Matchers = append(info.Matchers, c.text.Cut(text))
	}
	return info
}

func rfc3339(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// dry records the requests if this is a dry run, and reports whether it is.
func (c *call) dry(requests ...api.PlannedRequest) bool {
	if c.opts.dryRun {
		c.plan = append(c.plan, requests...)
	}
	return c.opts.dryRun
}
