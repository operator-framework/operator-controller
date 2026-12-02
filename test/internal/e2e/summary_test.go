package e2e_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/operator-framework/operator-controller/test/internal/summary"
)

func TestSummaryOutsideSuiteDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/alerts":
			fmt.Fprint(w, `{"status":"success","data":{"alerts":[]}}`)
		case "/api/v1/query":
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[1,"1"]]}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("PROMETHEUS_URL", server.URL)

	path := filepath.Join(t.TempDir(), "summary.md")
	require.NoError(t, summary.PrintSummary(path))
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(content), "# 🧪 E2E Test Summary")
	require.Contains(t, string(content), "operator-controller")
	require.Contains(t, string(content), "catalogd")
	require.Contains(t, string(content), "object-controller")
	require.Contains(t, string(content), "xychart-beta")
}

// summaryServer serves a Prometheus-compatible response with the given alerts
// JSON (the contents of data.alerts) and a single-sample matrix for any query.
func summaryServer(t *testing.T, alertsJSON string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/alerts":
			fmt.Fprintf(w, `{"status":"success","data":{"alerts":[%s]}}`, alertsJSON)
		case "/api/v1/query":
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[1,"1"]]}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestSummaryCriticalAlertFailsRun(t *testing.T) {
	alertsJSON := `{"labels":{"alertname":"reconciler-panic","severity":"critical"},` +
		`"annotations":{"description":"pod panicked"},"state":"firing","activeAt":"2026-12-02T10:30:00Z"}`
	server := summaryServer(t, alertsJSON)
	t.Setenv("PROMETHEUS_URL", server.URL)

	path := filepath.Join(t.TempDir(), "summary.md")
	err := summary.PrintSummary(path)
	require.Error(t, err)
	require.Contains(t, err.Error(), "reconciler-panic")

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(content), "critical alert(s) firing")
	require.Contains(t, string(content), "reconciler-panic")
}

func TestSummaryWarningAlertDoesNotFailRun(t *testing.T) {
	alertsJSON := `{"labels":{"alertname":"catalogd-cpu-usage","severity":"warning"},` +
		`"annotations":{"description":"high cpu"},"state":"firing","activeAt":"2026-12-02T10:30:00Z"}`
	server := summaryServer(t, alertsJSON)
	t.Setenv("PROMETHEUS_URL", server.URL)

	path := filepath.Join(t.TempDir(), "summary.md")
	require.NoError(t, summary.PrintSummary(path))

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(content), "performance alert(s) over threshold")
	require.Contains(t, string(content), "catalogd-cpu-usage")
}
