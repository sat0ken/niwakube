package api

import (
	"net/http"
	"strings"
	"testing"
)

func TestO11yChapters(t *testing.T) {
	ts := newTestServer(t)
	resp, body := do(t, http.MethodGet, ts.URL+"/api/o11y/chapters", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"id":"07"`) || !strings.Contains(body, `"kube-prometheus-stack"`) {
		t.Errorf("chapters: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodGet, ts.URL+"/api/o11y/chapters/03", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, "ServiceMonitor") {
		t.Errorf("chapter: %d %s", resp.StatusCode, body)
	}
	if resp, _ = do(t, http.MethodGet, ts.URL+"/api/o11y/chapters/99", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown chapter: %d", resp.StatusCode)
	}
}
