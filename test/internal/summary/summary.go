package summary

import (
	"context"
	"embed"
	"fmt"
	"math"
	"os"
	"strings"
	"text/template"
	"time"

	"github.com/prometheus/client_golang/api"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
)

//go:embed templates/*.tmpl
var templates embed.FS

// queryTimeout bounds every individual Prometheus query.
const queryTimeout = 10 * time.Second

// severityCritical is the value of an alert's "severity" label that marks it as
// a hard failure (e.g. a reconciler panic). Critical firing alerts fail the e2e
// run; all other firing alerts are informational and only shown in the summary.
const severityCritical = "critical"

// components are the controllers charted in the summary, in display order.
// A component with no metrics in Prometheus (e.g. object-controller in a
// standard install) is omitted from the output rather than failing the run.
var components = []string{"operator-controller", "catalogd", "object-controller"}

// metric describes a single time series to chart for every component.
// Query must contain exactly one %s verb, which is replaced with the
// component name to build the pod/job matcher.
type metric struct {
	Title  string
	Query  string
	YLabel string
	// Scaler converts raw samples into the human-readable unit named by
	// YLabel (e.g. bytes -> MB uses 1e-6).
	Scaler float64
}

// metrics are the per-component charts, in display order.
var metrics = []metric{
	{
		Title:  "Memory Usage",
		Query:  `container_memory_working_set_bytes{pod=~"%s.*",container="manager"}[5m]`,
		YLabel: "MB",
		Scaler: 1e-6,
	},
	{
		Title:  "Memory Growth Rate",
		Query:  `deriv(sum(container_memory_working_set_bytes{pod=~"%s.*",container="manager"})[5m:])[5m:]`,
		YLabel: "KB/s",
		Scaler: 1e-3,
	},
	{
		Title:  "CPU Usage",
		Query:  `rate(container_cpu_usage_seconds_total{pod=~"%s.*",container="manager"}[5m])[5m:]`,
		YLabel: "mCPU",
		Scaler: 1000,
	},
	{
		Title:  "API Queries Total",
		Query:  `sum(rest_client_requests_total{job=~"%s.*"})[5m:]`,
		YLabel: "# queries",
		Scaler: 1,
	},
	{
		Title:  "API Query Rate",
		Query:  `sum(rate(rest_client_requests_total{job=~"%s.*"}[5m]))[5m:]`,
		YLabel: "per sec",
		Scaler: 1,
	},
}

// report is the fully-resolved data model handed to the summary template.
// All Prometheus querying happens before rendering, so the template is pure
// presentation with no method calls that can fail mid-render.
type report struct {
	// CriticalAlerts are firing alerts labelled severity=critical. These fail
	// the run.
	CriticalAlerts []alert
	// WarningAlerts are firing alerts that are not critical (e.g. performance
	// thresholds). These are informational only.
	WarningAlerts []alert
	PendingAlerts []alert
	Components    []componentReport
}

// CriticalAlertsFiring reports whether any critical alert is firing.
func (r report) CriticalAlertsFiring() bool { return len(r.CriticalAlerts) > 0 }

// NoAlerts reports whether there are no firing alerts of any severity.
func (r report) NoAlerts() bool { return len(r.CriticalAlerts) == 0 && len(r.WarningAlerts) == 0 }

// alert is a single Prometheus alert flattened for display.
type alert struct {
	Name        string
	Description string
	Severity    string
	State       v1.AlertState
	ActiveAt    time.Time
}

// critical reports whether the alert is labelled severity=critical.
func (a alert) critical() bool { return a.Severity == severityCritical }

// componentReport holds every chart rendered for a single component.
type componentReport struct {
	Name   string
	Charts []chart
}

// chart is a single resolved xychart plus the summary statistics shown in the
// at-a-glance table.
type chart struct {
	Title  string
	YLabel string
	YMin   float64
	YMax   float64
	Peak   float64
	Latest float64
	// Data is the mermaid line-series literal, e.g. "[1,2,3]".
	Data string
}

// collector queries a Prometheus instance to build a report.
type collector struct {
	api v1.API
}

func newCollector(c api.Client) *collector {
	return &collector{api: v1.NewAPI(c)}
}

// collect builds the full report, querying alerts and every component chart.
// Missing component metrics are skipped; query failures are logged and the
// affected chart is omitted so a single bad query never blanks the summary.
func (c *collector) collect() (report, error) {
	alerts, err := c.alerts()
	if err != nil {
		return report{}, fmt.Errorf("querying alerts: %w", err)
	}

	r := report{}
	for _, a := range alerts {
		switch a.State {
		case v1.AlertStateFiring:
			if a.critical() {
				r.CriticalAlerts = append(r.CriticalAlerts, a)
			} else {
				r.WarningAlerts = append(r.WarningAlerts, a)
			}
		case v1.AlertStatePending:
			r.PendingAlerts = append(r.PendingAlerts, a)
			// Inactive alerts are not returned by the alerts endpoint.
		}
	}

	for _, name := range components {
		cr := componentReport{Name: name}
		for _, m := range metrics {
			ch, found, err := c.chart(name, m)
			switch {
			case err != nil:
				fmt.Printf("warning: %s %q query failed: %v\n", name, m.Title, err)
			case found:
				cr.Charts = append(cr.Charts, ch)
			}
		}
		if len(cr.Charts) > 0 {
			r.Components = append(r.Components, cr)
		}
	}
	return r, nil
}

// chart runs a single metric query for a component. The returned bool is false
// (with a nil error) when the component reports no samples, which is the normal
// case for a component that is not deployed.
func (c *collector) chart(component string, m metric) (chart, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()

	query := fmt.Sprintf(m.Query, component)
	result, warnings, _, err := c.api.Query(ctx, query, time.Now())
	if err != nil {
		return chart{}, false, err
	}
	if len(warnings) > 0 {
		fmt.Printf("warnings from query %q: %v\n", query, warnings)
	}
	if result.Type() != model.ValMatrix {
		return chart{}, false, fmt.Errorf("unexpected result type: want %s, got %s", model.ValMatrix, result.Type())
	}
	matrix, ok := result.(model.Matrix)
	if !ok {
		return chart{}, false, fmt.Errorf("could not cast result to matrix")
	}
	if len(matrix) == 0 {
		// No data for this component; treat as absent rather than an error.
		return chart{}, false, nil
	}

	ch := chart{
		Title:  m.Title,
		YLabel: m.YLabel,
		YMax:   math.SmallestNonzeroFloat64,
		YMin:   math.MaxFloat64,
	}
	values := make([]string, 0)
	// A matrix is not indexable; iterate the single expected series.
	for _, series := range matrix {
		for _, sample := range series.Values {
			v := float64(sample.Value) * m.Scaler
			values = append(values, fmt.Sprintf("%f", v))
			ch.YMax = math.Max(ch.YMax, v)
			ch.YMin = math.Min(ch.YMin, v)
			ch.Latest = v
		}
	}
	ch.Peak = ch.YMax
	// Pad the axis so peaks and troughs are not flush against the frame.
	ch.YMax += math.Abs(ch.YMax) * 0.05
	ch.YMin -= math.Abs(ch.YMin) * 0.05
	// Render the mermaid literal, e.g. [1,2,3].
	ch.Data = strings.ReplaceAll(fmt.Sprintf("%v", values), " ", ",")

	return ch, true, nil
}

// alerts fetches and flattens the current Prometheus alerts.
func (c *collector) alerts() ([]alert, error) {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()

	result, err := c.api.Alerts(ctx)
	if err != nil {
		return nil, err
	}
	alerts := make([]alert, 0, len(result.Alerts))
	for _, a := range result.Alerts {
		alerts = append(alerts, alert{
			Name:        string(a.Labels["alertname"]),
			Description: string(a.Annotations["description"]),
			Severity:    string(a.Labels["severity"]),
			State:       a.State,
			ActiveAt:    a.ActiveAt,
		})
	}
	return alerts, nil
}

// PrintSummary queries Prometheus and writes the rendered markdown summary to
// path. It never fails the test run for rendering or query problems (those are
// logged); it returns a non-nil error only when alerts are firing, so callers
// can surface that condition.
func PrintSummary(path string) error {
	if path == "" {
		fmt.Println("No summary output path specified; skipping")
		return nil
	}
	promURL := os.Getenv("PROMETHEUS_URL")
	if promURL == "" {
		fmt.Println("PROMETHEUS_URL not set; skipping summary generation")
		return nil
	}

	client, err := api.NewClient(api.Config{Address: promURL})
	if err != nil {
		fmt.Printf("warning: failed to initialize promQL client: %v\n", err)
		return nil
	}

	r, err := newCollector(client).collect()
	if err != nil {
		fmt.Printf("warning: failed to collect e2e summary data: %v\n", err)
		return nil
	}

	markdown, err := render(r)
	if err != nil {
		fmt.Printf("warning: failed to render e2e test summary: %v\n", err)
		return nil
	}
	if err := os.WriteFile(path, []byte(markdown), 0o600); err != nil {
		fmt.Printf("warning: failed to write e2e test summary to %s: %v\n", path, err)
		return nil
	}
	fmt.Printf("Test summary written to %s\n", path)

	if r.CriticalAlertsFiring() {
		names := make([]string, 0, len(r.CriticalAlerts))
		for _, a := range r.CriticalAlerts {
			names = append(names, a.Name)
		}
		return fmt.Errorf("critical alerts firing during test run: %s; see the e2e test summary for details", strings.Join(names, ", "))
	}
	return nil
}

// render executes the summary template against the resolved report.
func render(r report) (string, error) {
	tmpl, err := template.New("summary.md.tmpl").Funcs(template.FuncMap{
		"num": formatNumber,
	}).ParseFS(templates, "templates/*.tmpl")
	if err != nil {
		return "", err
	}
	var buf strings.Builder
	if err := tmpl.ExecuteTemplate(&buf, "summary.md.tmpl", r); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// formatNumber renders a float for the stats table: trimmed to two decimals,
// without a trailing ".00" for whole numbers.
func formatNumber(f float64) string {
	s := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", f), "0"), ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}
