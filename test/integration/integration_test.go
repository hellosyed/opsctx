//go:build integration

// Package integration runs the opsctx binary against a real Prometheus and a
// real Alertmanager with made-up data. It needs Docker.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	prometheusImage   = "prom/prometheus:v3.17.0"
	alertmanagerImage = "prom/alertmanager:v0.35.1"
	username          = "reader"
	password          = "made-up-password"
)

var (
	binary, prometheusURL, alertmanagerURL string
	prefix                                 = fmt.Sprintf("opsctx-test-%d", os.Getpid())
	prometheusName                         = prefix + "-prometheus"
	alertmanagerName                       = prefix + "-alertmanager"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "opsctx")
	if err == nil {
		err = setUp(dir)
	}
	code := 1
	if err != nil {
		fmt.Fprintln(os.Stderr, "set up:", err)
		for _, name := range []string{prometheusName, alertmanagerName} {
			logs, _ := exec.CommandContext(context.Background(), "docker", "logs", "--tail", "20", name).CombinedOutput()
			fmt.Fprintf(os.Stderr, "%s\n", logs)
		}
	} else {
		code = m.Run()
	}
	_, _ = docker("rm", "-f", "-v", prometheusName, alertmanagerName)
	_, _ = docker("network", "rm", prefix)
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func setUp(dir string) error {
	binary = filepath.Join(dir, "opsctx")
	if out, err := exec.CommandContext(context.Background(), "go", "build", "-o", binary, "../../cmd/opsctx").CombinedOutput(); err != nil {
		return fmt.Errorf("build: %s", out)
	}
	if _, err := docker("network", "create", prefix); err != nil {
		return err
	}
	if err := start(alertmanagerName, "alertmanager", "9093", alertmanagerImage,
		map[string]string{"alertmanager.yml": "/etc/alertmanager/alertmanager.yml"},
		"--config.file=/etc/alertmanager/alertmanager.yml", "--cluster.listen-address="); err != nil {
		return err
	}
	if err := start(prometheusName, "prometheus", "9090", prometheusImage,
		map[string]string{
			"prometheus.yml": "/etc/prometheus/prometheus.yml",
			"rules.yml":      "/etc/prometheus/rules.yml",
			"web.yml":        "/etc/prometheus/web.yml",
		},
		"--config.file=/etc/prometheus/prometheus.yml", "--web.config.file=/etc/prometheus/web.yml",
		"--web.enable-otlp-receiver"); err != nil {
		return err
	}
	var err error
	if alertmanagerURL, err = address(alertmanagerName, "9093"); err != nil {
		return err
	}
	if prometheusURL, err = address(prometheusName, "9090"); err != nil {
		return err
	}
	for _, url := range []string{alertmanagerURL, prometheusURL} {
		if err := eventually(func() error { return send(http.MethodGet, url+"/-/ready", nil) }); err != nil {
			return err
		}
	}
	if err := send(http.MethodPost, prometheusURL+"/api/v1/otlp/v1/metrics", history(time.Now())); err != nil {
		return err
	}
	if err := silenceDiskAlert(); err != nil {
		return err
	}
	// Five alerts: two of HighErrorRate, one of SlowAndFailing, two of DiskAlmostFull.
	return eventually(func() error {
		var alerts []struct {
			Status struct{ State string }
		}
		if err := get(alertmanagerURL+"/api/v2/alerts", &alerts); err != nil {
			return err
		}
		suppressed := 0
		for _, a := range alerts {
			if a.Status.State == "suppressed" {
				suppressed++
			}
		}
		if len(alerts) != 5 || suppressed != 1 {
			return fmt.Errorf("%d alerts, %d suppressed", len(alerts), suppressed)
		}
		return nil
	})
}

// start copies the configuration in, as Docker may not be able to mount it.
func start(name, alias, port, image string, files map[string]string, args ...string) error {
	create := append([]string{
		"create", "--name", name, "--network", prefix, "--network-alias", alias, "-p", "127.0.0.1::" + port, image,
	}, args...)
	if _, err := docker(create...); err != nil {
		return err
	}
	for from, to := range files {
		if _, err := docker("cp", filepath.Join("testdata", from), name+":"+to); err != nil {
			return err
		}
	}
	_, err := docker("start", name)
	return err
}

func address(name, port string) (string, error) {
	out, err := docker("port", name, port)
	return "http://" + strings.TrimSpace(strings.Split(out, "\n")[0]), err
}

func docker(args ...string) (string, error) {
	out, err := exec.CommandContext(context.Background(), "docker", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker %s: %s", args[0], out)
	}
	return string(out), nil
}

func eventually(check func() error) error {
	deadline := time.Now().Add(90 * time.Second)
	for {
		err := check()
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func send(method, url string, body any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	_, err = request(method, url, data)
	return err
}

func get(url string, out any) error {
	data, err := request(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func request(method, url string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(context.Background(), method, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(username, password)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err == nil && resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("%s: %s: %s", url, resp.Status, data)
	}
	return data, err
}

// history returns an hour of made-up metrics as an OTLP message. Things go
// wrong ten minutes before now.
func history(now time.Time) any {
	type object = map[string]any
	series := func(service, instance string, healthy, broken float64) object {
		var points []object
		for t := now.Add(-time.Hour); !t.After(now); t = t.Add(30 * time.Second) {
			value := healthy
			if now.Sub(t) <= 10*time.Minute {
				value = broken
			}
			points = append(points, object{
				"timeUnixNano": strconv.FormatInt(t.UnixNano(), 10), "asDouble": value,
				"attributes": []object{
					{"key": "service", "value": object{"stringValue": service}},
					{"key": "instance", "value": object{"stringValue": instance}},
				},
			})
		}
		return object{"dataPoints": points}
	}
	gauges := map[string][]object{
		"shop_error_ratio": {
			series("checkout", "web-1", 0.01, 0.2), series("checkout", "web-2", 0.01, 0.3), series("search", "web-3", 0.01, 0.01),
		},
		"shop_latency_seconds": {series("checkout", "web-1", 0.1, 2)},
		"shop_disk_free_ratio": {series("checkout", "web-1", 0.05, 0.04), series("search", "web-3", 0.09, 0.08)},
	}
	metrics := make([]object, 0, len(gauges))
	for name, all := range gauges {
		var points []object
		for _, s := range all {
			points = append(points, s["dataPoints"].([]object)...)
		}
		metrics = append(metrics, object{"name": name, "gauge": object{"dataPoints": points}})
	}
	return object{"resourceMetrics": []object{{"scopeMetrics": []object{{"metrics": metrics}}}}}
}

func silenceDiskAlert() error {
	matcher := func(name, value string) map[string]any {
		return map[string]any{"name": name, "value": value, "isRegex": false, "isEqual": true}
	}
	now := time.Now()
	return send(http.MethodPost, alertmanagerURL+"/api/v2/silences", map[string]any{
		"matchers": []any{matcher("alertname", "DiskAlmostFull"), matcher("instance", "web-1")},
		"startsAt": now.Format(time.RFC3339Nano), "endsAt": now.Add(time.Hour).Format(time.RFC3339Nano),
		"createdBy": "tester", "comment": "Disk is being replaced",
	})
}

type result struct {
	code           int
	stdout, stderr string
}

// opsctx runs the binary with a correct login, unless env overrides it.
func opsctx(t *testing.T, env []string, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(t.Context(), binary, args...)
	cmd.Env = append([]string{
		"OPSCTX_PROMETHEUS_URL=" + prometheusURL, "OPSCTX_ALERTMANAGER_URL=" + alertmanagerURL,
		"OPSCTX_PROMETHEUS_USERNAME=" + username, "OPSCTX_PROMETHEUS_PASSWORD=" + password,
	}, env...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	r := result{cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()}
	if strings.Contains(r.stdout+r.stderr, password) {
		t.Errorf("the password was printed:\n%s%s", r.stdout, r.stderr)
	}
	return r
}

// document runs opsctx, checks the exit code and decodes stdout.
func document[T any](t *testing.T, code int, args ...string) (doc struct {
	Schema    string
	Status    string
	ExitCode  int `json:"exit_code"`
	Data      T
	Truncated []struct {
		What        string
		Kept, Total int
	}
	Warnings []string
	Errors   []struct{ Code, Section string }
},
) {
	t.Helper()
	r := opsctx(t, nil, args...)
	if r.code != code {
		t.Fatalf("exit code %d, want %d\n%s%s", r.code, code, r.stdout, r.stderr)
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("%v: %s", err, r.stdout)
	}
	if doc.Schema != "opsctx/v1" || doc.ExitCode != code {
		t.Errorf("schema %q, exit code %d", doc.Schema, doc.ExitCode)
	}
	return doc
}

type alert struct {
	Fingerprint, Name, State string
	Labels                   map[string]string
	Annotations              map[string]string
	SilencedBy               []string `json:"silenced_by"`
}

type series struct {
	Labels  map[string]string
	Summary struct{ First, Last, Min, Max string }
	Points  [][]any
}

func TestAlerts(t *testing.T) {
	type data struct {
		Counts struct{ Active, Suppressed int }
		Alerts []alert
	}
	doc := document[data](t, 0, "alerts")
	if doc.Data.Counts.Active != 4 || doc.Data.Counts.Suppressed != 1 || len(doc.Data.Alerts) != 4 {
		t.Errorf("got %+v", doc.Data)
	}
	if n := len(document[data](t, 0, "alerts", "--all").Data.Alerts); n != 5 {
		t.Errorf("--all listed %d alerts", n)
	}
	doc = document[data](t, 0, "alerts", "--match", "severity=page", "--match", `instance=~"web-[23]"`)
	if len(doc.Data.Alerts) != 1 || !strings.Contains(doc.Data.Alerts[0].Annotations["summary"], "30%") {
		t.Errorf("got %+v", doc.Data)
	}
	doc = document[data](t, 0, "alerts", "--max-items", "1")
	if len(doc.Truncated) != 1 || doc.Truncated[0].Kept != 1 || doc.Truncated[0].Total != 4 {
		t.Errorf("got %+v", doc.Truncated)
	}
	document[data](t, 3, "alerts", "--match", "severity=none")
}

func TestSilences(t *testing.T) {
	type data struct {
		Counts   struct{ Active, Pending, Expired int }
		Silences []struct {
			Matchers []string
			Comment  string
		}
	}
	doc := document[data](t, 0, "silences", "--match", "instance=web-1")
	if doc.Data.Counts.Active != 1 || len(doc.Data.Silences) != 1 || doc.Data.Silences[0].Comment != "Disk is being replaced" {
		t.Errorf("got %+v", doc.Data)
	}
	document[data](t, 3, "silences", "--match", "instance=web-9")
}

func TestRules(t *testing.T) {
	type data struct {
		Counts struct{ Firing, Pending, Inactive int }
		Rules  []struct{ Name, Group, State, Expr string }
	}
	doc := document[data](t, 0, "rules")
	if doc.Data.Counts.Firing != 3 || doc.Data.Counts.Inactive != 2 || len(doc.Data.Rules) != 5 {
		t.Errorf("got %+v", doc.Data)
	}
	if n := len(document[data](t, 0, "rules", "--name", "HighErrorRate").Data.Rules); n != 2 {
		t.Errorf("--name listed %d rules", n)
	}
	document[data](t, 3, "rules", "--state", "pending")
}

func TestQuery(t *testing.T) {
	type data struct {
		ResultType string `json:"result_type"`
		Range      struct {
			StepSeconds float64 `json:"step_seconds"`
		}
		Series []series
	}
	doc := document[data](t, 0, "query", "shop_error_ratio")
	if doc.Data.ResultType != "vector" || len(doc.Data.Series) != 3 {
		t.Errorf("got %+v", doc.Data)
	}
	doc = document[data](t, 0, "query", "max(shop_error_ratio)", "--since", "50m", "--max-points", "20")
	if doc.Data.ResultType != "matrix" || len(doc.Data.Series) != 1 || doc.Data.Range.StepSeconds != 300 {
		t.Fatalf("got %+v", doc.Data)
	}
	if s := doc.Data.Series[0]; s.Summary.First != "0.01" || s.Summary.Last != "0.3" || len(s.Points) != 11 {
		t.Errorf("got %+v", s)
	}
	doc = document[data](t, 0, "query", "shop_error_ratio", "--max-series", "2")
	if len(doc.Truncated) != 1 || doc.Truncated[0].Total != 3 {
		t.Errorf("got %+v", doc.Truncated)
	}
	if got := document[data](t, 0, "query", "1 + 1").Data; got.ResultType != "scalar" || got.Series[0].Points[0][1] != "2" {
		t.Errorf("got %+v", got)
	}
	document[data](t, 3, "query", "no_such_metric")
	if r := opsctx(t, nil, "query", "sum("); r.code != 7 || r.stdout != "" || !strings.Contains(r.stderr, "parse error") {
		t.Errorf("got %+v", r)
	}
}

type bundle struct {
	Alert alert
	Rule  *struct{ Group, Expr string }

	Window *struct {
		Query, Condition string
		AlertSeriesOnly  bool `json:"alert_series_only"`
		Series           []series
	}
	Silences []struct{ Comment string }
	Related  []struct {
		Name         string
		SharedLabels []string `json:"shared_labels"`
	} `json:"related_alerts"`
}

func TestWindow(t *testing.T) {
	got := document[bundle](t, 0, "window", "HighErrorRate", "--match", "instance=web-2", "--before", "45m").Data
	if got.Rule == nil || got.Rule.Group != "shop" {
		t.Fatalf("picked the wrong rule: %+v", got.Rule)
	}
	w := got.Window
	if w.Query != "shop_error_ratio" || w.Condition != "> 0.05" || !w.AlertSeriesOnly || len(w.Series) != 1 {
		t.Fatalf("got %+v", w)
	}
	// The value from before the alert is there, though the rule drops it.
	if s := w.Series[0]; s.Labels["instance"] != "web-2" || s.Summary.Min != "0.01" || s.Summary.Max != "0.3" {
		t.Errorf("got %+v", s)
	}

	doc := document[bundle](t, 0, "window", "SlowAndFailing")
	if doc.Data.Window.Condition != "" || len(doc.Warnings) != 1 {
		t.Errorf("got %+v, %q", doc.Data.Window, doc.Warnings)
	}
	document[bundle](t, 3, "window", "NoSuchAlert")
	if r := opsctx(t, nil, "window", "HighErrorRate"); r.code != 2 || !strings.Contains(r.stderr, `"candidates_total":2`) {
		t.Errorf("got %+v", r)
	}
}

func TestBundle(t *testing.T) {
	doc := document[bundle](t, 0, "bundle", "DiskAlmostFull", "--match", "instance=web-1")
	got := doc.Data
	if got.Alert.State != "suppressed" || len(got.Alert.SilencedBy) != 1 || len(got.Silences) != 1 {
		t.Errorf("got %+v, silences %+v", got.Alert, got.Silences)
	}
	if got.Window == nil || got.Window.Query != "shop_disk_free_ratio" || got.Window.Condition != "0.1 >" || len(got.Window.Series) != 1 {
		t.Errorf("got %+v", got.Window)
	}
	// SlowAndFailing and HighErrorRate share the instance, service and region.
	if len(got.Related) != 4 || len(got.Related[0].SharedLabels) != 3 || len(got.Related[3].SharedLabels) != 1 {
		t.Errorf("got %+v", got.Related)
	}

	byFingerprint := document[bundle](t, 0, "bundle", got.Alert.Fingerprint).Data
	if byFingerprint.Alert.Fingerprint != got.Alert.Fingerprint {
		t.Errorf("got %+v", byFingerprint.Alert)
	}

	r := opsctx(t, nil, "bundle", got.Alert.Fingerprint, "--max-points", "500", "--max-bytes", "4096")
	if r.code != 0 || len(r.stdout) > 4096 || !strings.Contains(r.stdout, `"limit":"--max-bytes"`) || !json.Valid([]byte(r.stdout)) {
		t.Errorf("%d bytes: %+v", len(r.stdout), r)
	}
}

func TestDryRunSendsNothing(t *testing.T) {
	for _, args := range [][]string{
		{"alerts"}, {"silences"}, {"rules"}, {"query", "up"}, {"window", "X"}, {"bundle", "X"},
	} {
		// Nothing listens on port 1.
		r := opsctx(t, []string{
			"OPSCTX_PROMETHEUS_URL=http://127.0.0.1:1", "OPSCTX_ALERTMANAGER_URL=http://127.0.0.1:1",
		}, append(args, "--dry-run")...)
		if r.code != 0 || r.stderr != "" || !strings.Contains(r.stdout, `"status":"dry_run"`) {
			t.Errorf("%v: %+v", args, r)
		}
	}
}

func TestWrongLogin(t *testing.T) {
	wrong := []string{"OPSCTX_PROMETHEUS_PASSWORD=not-the-password"}
	r := opsctx(t, wrong, "query", "up")
	if r.code != 4 || r.stdout != "" || strings.Contains(r.stderr, "not-the-password") {
		t.Errorf("got %+v", r)
	}
	r = opsctx(t, wrong, "bundle", "SlowAndFailing")
	if r.code != 6 || !strings.Contains(r.stdout, `"code":"auth"`) {
		t.Errorf("got %+v", r)
	}
}

func TestTimeout(t *testing.T) {
	slow := `count(sum_over_time(shop_error_ratio[1h:1ms]))`
	if r := opsctx(t, nil, "query", slow, "--timeout", "100ms"); r.code != 5 || !strings.Contains(r.stderr, `"code":"timeout"`) {
		t.Errorf("got %+v", r)
	}
}

// TestZStoppedBackends comes last, because it stops the containers.
func TestZStoppedBackends(t *testing.T) {
	if _, err := docker("stop", "-t", "1", prometheusName); err != nil {
		t.Fatal(err)
	}
	doc := document[bundle](t, 6, "bundle", "SlowAndFailing")
	if doc.Status != "partial" || len(doc.Errors) != 1 || doc.Errors[0].Code != "unreachable" || doc.Data.Alert.Name != "SlowAndFailing" {
		t.Errorf("got %+v", doc)
	}
	if r := opsctx(t, nil, "rules"); r.code != 5 {
		t.Errorf("got %+v", r)
	}
	if _, err := docker("stop", "-t", "1", alertmanagerName); err != nil {
		t.Fatal(err)
	}
	if r := opsctx(t, nil, "alerts"); r.code != 5 || r.stdout != "" {
		t.Errorf("got %+v", r)
	}
}
