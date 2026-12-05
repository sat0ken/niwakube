package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sat0ken/niwakube/internal/backend/fake"
	"github.com/sat0ken/niwakube/internal/cluster"
	"github.com/sat0ken/niwakube/internal/distro/k3s"
	"github.com/sat0ken/niwakube/internal/ipam"
	"github.com/sat0ken/niwakube/internal/kthw"
	"github.com/sat0ken/niwakube/internal/machine"
	"github.com/sat0ken/niwakube/internal/store"
)

func TestKTHWAPI(t *testing.T) {
	if resp, _ := do(t, http.MethodGet, newTestServer(t).URL+"/api/kthw", ""); resp.StatusCode != http.StatusNotImplemented {
		t.Errorf("without the service: %d", resp.StatusCode)
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc, err := machine.NewService(machine.Config{
		Bridge: "nkbr0", Subnet: netip.MustParsePrefix("172.30.0.0/16"), Gateway: netip.MustParseAddr("172.30.0.1"),
		Pool: ipam.Pool{Start: netip.MustParseAddr("172.30.0.10"), End: netip.MustParseAddr("172.30.0.254")},
	}, st, nil, fake.New())
	if err != nil {
		t.Fatal(err)
	}
	cs, err := cluster.NewService(cluster.Config{Subnet: netip.MustParsePrefix("172.30.0.0/16")}, st, svc, nil, nil, k3s.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cs.Close)
	k := kthw.New(kthw.Config{Dir: t.TempDir()}, svc, nil)
	ts := httptest.NewServer(New(svc, cs, nil, Options{KTHW: k}).Handler())
	t.Cleanup(ts.Close)
	base := ts.URL + "/api/kthw"

	resp, body := do(t, http.MethodGet, base, "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"available":true`) || !strings.Contains(body, `"env":null`) {
		t.Fatalf("status: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodPost, base+"/stop", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("stop before create: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodGet, base+"/chapters", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"id":"13"`) {
		t.Errorf("chapters: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodGet, base+"/chapters/03", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, "machines.txt") {
		t.Errorf("chapter 03: %d", resp.StatusCode)
	}
	if resp, body = do(t, http.MethodGet, base+"/chapters/99", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown chapter: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodGet, base+"/terminal", ""); resp.StatusCode != http.StatusNotImplemented {
		t.Errorf("terminal without the terminal manager: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodPost, base, `{"backend":"nope"}`); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown backend: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodPost, base, ""); resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	var env kthw.Env
	if err := json.Unmarshal([]byte(body), &env); err != nil || env.Phase != "running" || len(env.Hosts) != 4 {
		t.Fatalf("create: %+v %v", env, err)
	}
	if resp, body = do(t, http.MethodPost, base, "{}"); resp.StatusCode != http.StatusConflict {
		t.Errorf("second create: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodPost, base+"/stop", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"phase":"stopped"`) {
		t.Errorf("stop: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodPost, base+"/start", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"phase":"running"`) {
		t.Errorf("start: %d %s", resp.StatusCode, body)
	}

	// 章の終わりのスナップショット
	idle := func() {
		t.Helper()
		for range 100 {
			_, body := do(t, http.MethodGet, base, "")
			if !strings.Contains(body, `"operation":`) {
				if strings.Contains(body, `"operationError":`) {
					t.Fatalf("operation failed: %s", body)
				}
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("operation did not finish")
	}
	if resp, body = do(t, http.MethodGet, base+"/snapshots", ""); resp.StatusCode != http.StatusOK || body != "[]\n" {
		t.Errorf("snapshots: %d %q", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodPost, base+"/snapshots", `{"chapter":"13"}`); resp.StatusCode != http.StatusNotFound {
		t.Errorf("snapshot of chapter 13: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodPost, base+"/snapshots", `{"chapter":"07"}`); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("take snapshot: %d %s", resp.StatusCode, body)
	}
	idle()
	if resp, body = do(t, http.MethodGet, base+"/snapshots", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"chapter":"07"`) {
		t.Errorf("snapshots: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodPost, base+"/snapshots/08/restore", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("restore without snapshot: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodPost, base+"/snapshots/07/restore", ""); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("restore: %d %s", resp.StatusCode, body)
	}
	idle()
	if resp, body = do(t, http.MethodDelete, base+"/snapshots/07", ""); resp.StatusCode != http.StatusNoContent {
		t.Errorf("delete snapshot: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodDelete, base+"/snapshots/07", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("second delete snapshot: %d %s", resp.StatusCode, body)
	}

	if resp, body = do(t, http.MethodDelete, base, ""); resp.StatusCode != http.StatusNoContent {
		t.Errorf("delete: %d %s", resp.StatusCode, body)
	}
	if resp, body = do(t, http.MethodDelete, base, ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("second delete: %d %s", resp.StatusCode, body)
	}
}
