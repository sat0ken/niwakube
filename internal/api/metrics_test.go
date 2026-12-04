package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/sat0ken/niwakube/internal/metrics"
)

func TestMetricsAPI(t *testing.T) {
	// 無効なら 501
	ts := newTestServer(t)
	res, err := http.Get(ts.URL + "/api/metrics")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotImplemented {
		t.Errorf("disabled: status = %d", res.StatusCode)
	}

	ts = newTestServer(t, Options{Metrics: metrics.New(metrics.Config{})})
	res, err = http.Get(ts.URL + "/api/metrics?range=7d&cluster=a")
	if err != nil {
		t.Fatal(err)
	}
	var h metrics.History
	if err := json.NewDecoder(res.Body).Decode(&h); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || h.Range != "7d" || h.Step != 600 || h.Host == nil || h.Nodes == nil {
		t.Errorf("status %d history %+v", res.StatusCode, h)
	}

	res, err = http.Get(ts.URL + "/api/metrics?range=2d")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad range: status = %d", res.StatusCode)
	}
}
