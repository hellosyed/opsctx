package cli

import (
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hellosyed/opsctx/internal/api"
	"github.com/hellosyed/opsctx/internal/matcher"
	"github.com/hellosyed/opsctx/internal/report"
)

const day = 24 * time.Hour

// maxQuery is the longest query that is accepted, in bytes. It has to fit in
// the URL of a GET request.
const maxQuery = 8192

type options struct {
	prometheusURL, alertmanagerURL string

	dryRun, pretty bool
	timeout        duration
	maxBytes       int
	maxText        int

	maxItems, maxSeries, maxPoints int

	matchers matchers
	names    stringList
	state    string
	all      bool

	at            timestamp
	since, step   duration
	before, after duration

	bounds []bound
}

// bound is a flag with a smallest and a largest value. A maximum can't be
// turned off, so that output stays bounded whatever an agent asks for.
type bound struct {
	flag     string
	value    func() float64
	min, max float64
	show     func(float64) string
}

func (o *options) flagSet(cmd command) *flag.FlagSet {
	fs := flag.NewFlagSet(cmd.name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if cmd.name == "guide" {
		return fs
	}
	fs.BoolVar(&o.pretty, "pretty", false, "indent the JSON")
	o.maxText = 1000
	if cmd.offline {
		o.maxBytes = 1 << 20
		return fs
	}
	fs.StringVar(&o.prometheusURL, "prometheus-url", "", "base `url`, instead of OPSCTX_PROMETHEUS_URL")
	fs.StringVar(&o.alertmanagerURL, "alertmanager-url", "", "base `url`, instead of OPSCTX_ALERTMANAGER_URL")
	fs.BoolVar(&o.dryRun, "dry-run", false, "print the requests and send nothing")
	o.duration(fs, &o.timeout, "timeout", 10*time.Second, 100*time.Millisecond, time.Minute, "`duration` that each request may take")
	o.int(fs, &o.maxBytes, "max-bytes", 64<<10, 4<<10, 1<<20, "size limit of the output, in bytes")
	o.int(fs, &o.maxText, "max-text", 1000, 50, 10000, "length limit of each label, annotation and other text")
	if cmd.flags != nil {
		cmd.flags(fs, o)
	}
	return fs
}

func (o *options) int(fs *flag.FlagSet, p *int, name string, def, least, most int, usage string) {
	fs.IntVar(p, name, def, fmt.Sprintf("%s, at most %d", usage, most))
	o.bounds = append(o.bounds, bound{
		flag: name, value: func() float64 { return float64(*p) }, min: float64(least), max: float64(most),
		show: func(f float64) string { return strconv.Itoa(int(f)) },
	})
}

func (o *options) duration(fs *flag.FlagSet, p *duration, name string, def, least, most time.Duration, usage string) {
	*p = duration(def)
	fs.Var(p, name, fmt.Sprintf("%s, at most %s", usage, duration(most)))
	o.bounds = append(o.bounds, bound{
		flag: name, value: func() float64 { return float64(*p) }, min: float64(least), max: float64(most),
		show: func(f float64) string { return orZero(duration(f)) },
	})
}

func (o *options) validate(cmd command) error {
	for _, b := range o.bounds {
		if v := b.value(); v < b.min || v > b.max {
			return report.Usage(
				fmt.Sprintf("--%s is %s, but has to be from %s to %s", b.flag, b.show(v), b.show(b.min), b.show(b.max)),
				"run opsctx "+cmd.name+" --help for the limits")
		}
	}
	return nil
}

func (o *options) matchFlag(fs *flag.FlagSet, usage string) {
	fs.Var(&o.matchers, "match", usage)
}

func (o *options) itemsFlag(fs *flag.FlagSet, what string) {
	o.int(fs, &o.maxItems, "max-items", 20, 1, 200, "number of "+what)
}

func (o *options) seriesFlags(fs *flag.FlagSet) {
	o.int(fs, &o.maxSeries, "max-series", 10, 1, 100, "number of series")
	o.int(fs, &o.maxPoints, "max-points", 60, 2, 500, "number of points per series; the step grows to fit")
}

// client returns the client for a backend.
func (c *call) client(backend string) (*api.Client, error) {
	prefix := api.EnvPrefix(backend)
	raw, name := c.opts.prometheusURL, "--prometheus-url"
	if backend == api.Alertmanager {
		raw, name = c.opts.alertmanagerURL, "--alertmanager-url"
	}
	if raw == "" {
		raw, name = c.app.Env(prefix+"_URL"), prefix+"_URL"
	}
	if raw == "" {
		return nil, report.Usage("the URL of "+backend+" is not set", "set "+prefix+"_URL or pass --"+backend+"-url")
	}
	// The value is not repeated in errors, as it may contain a password.
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, report.Usage(name+" is not an http or https URL", "write it like http://127.0.0.1:9090")
	}
	if u.User != nil {
		return nil, report.Usage(name+" contains a login", "use "+prefix+"_USERNAME and "+prefix+"_PASSWORD instead")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, report.Usage(name+" has a query string or fragment", "use the base URL only")
	}

	b := api.Backend{Name: backend, URL: u, Username: c.app.Env(prefix + "_USERNAME")}
	if b.Token, err = c.secret(prefix + "_TOKEN"); err != nil {
		return nil, err
	}
	if b.Password, err = c.secret(prefix + "_PASSWORD"); err != nil {
		return nil, err
	}
	if b.Token != "" && (b.Username != "" || b.Password != "") {
		return nil, report.Usage("both a token and a username or password are set for "+backend, "set only one of them")
	}
	if b.Password != "" && b.Username == "" {
		return nil, report.Usage("a password is set for "+backend+", but no username", "set "+prefix+"_USERNAME")
	}
	if file := c.app.Env(prefix + "_CA_FILE"); file != "" {
		pem, err := os.ReadFile(file)
		if err != nil {
			return nil, report.Usage("could not read the file in "+prefix+"_CA_FILE: "+reason(err), "")
		}
		b.CA = x509.NewCertPool()
		if !b.CA.AppendCertsFromPEM(pem) {
			return nil, report.Usage("the file in "+prefix+"_CA_FILE has no PEM certificates", "")
		}
	}
	if u.Scheme == "http" && b.Token+b.Username != "" && !loopback(u.Hostname()) {
		c.doc.Warnings = append(c.doc.Warnings, "the login for "+backend+" is sent over plain HTTP")
	}
	return api.NewClient(b, time.Duration(c.opts.timeout), api.DefaultMaxBody, "opsctx/"+c.app.Version), nil
}

// secret reads a secret from the variable key, or from the file in key_FILE.
func (c *call) secret(key string) (string, error) {
	value, file := c.app.Env(key), c.app.Env(key+"_FILE")
	if value != "" && file != "" {
		return "", report.Usage("both "+key+" and "+key+"_FILE are set", "set only one of them")
	}
	if file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return "", report.Usage("could not read the file in "+key+"_FILE: "+reason(err), "")
		}
		value = strings.TrimSpace(string(data))
		if value == "" {
			return "", report.Usage("the file in "+key+"_FILE is empty", "")
		}
	}
	if strings.ContainsAny(value, "\r\n") {
		return "", report.Usage(key+" has more than one line", "")
	}
	return value, nil
}

// reason returns why a file could not be read, without its path.
func reason(err error) string {
	if e, ok := errors.AsType[*os.PathError](err); ok {
		return e.Err.Error()
	}
	return err.Error()
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

type stringList []string

func (l *stringList) String() string     { return "" }
func (l *stringList) Set(s string) error { *l = append(*l, s); return nil }

type matchers []matcher.Matcher

func (m *matchers) String() string { return "" }
func (m *matchers) Set(s string) error {
	parsed, err := matcher.Parse(s)
	if err != nil {
		return err
	}
	*m = append(*m, parsed)
	return nil
}

// duration is a time.Duration that can also be given in days.
type duration time.Duration

func (d duration) String() string {
	switch t := time.Duration(d); {
	case t == 0:
		return ""
	case t%day == 0:
		return fmt.Sprintf("%dd", t/day)
	case t%time.Hour == 0:
		return fmt.Sprintf("%dh", t/time.Hour)
	case t%time.Minute == 0:
		return fmt.Sprintf("%dm", t/time.Minute)
	default:
		return t.String()
	}
}

func (d *duration) Set(s string) error {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.ParseUint(days, 10, 16); err == nil {
			*d = duration(time.Duration(n) * day)
			return nil
		}
	}
	parsed, err := time.ParseDuration(s)
	if err != nil {
		return errors.New("write a duration like 90s, 15m, 2h or 7d")
	}
	*d = duration(parsed)
	return nil
}

// timestamp is a moment in RFC 3339 or in Unix seconds.
type timestamp struct{ time.Time }

func (t *timestamp) String() string { return "" }
func (t *timestamp) Set(s string) error {
	if seconds, err := strconv.ParseInt(s, 10, 64); err == nil && seconds > 0 && seconds < 1<<40 {
		t.Time = time.Unix(seconds, 0).UTC()
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return errors.New("write a time like 2026-01-31T14:00:00Z, or Unix seconds")
	}
	t.Time = parsed.UTC()
	return nil
}
