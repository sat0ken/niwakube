package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sat0ken/niwakube/internal/selfupdate"
)

func TestUpdateAPI(t *testing.T) {
	ts := newTestServer(t)
	res, err := http.Get(ts.URL + "/api/update")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotImplemented {
		t.Errorf("disabled: status = %d", res.StatusCode)
	}

	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v0.6.1","html_url":"https://example.com","assets":[]}`))
	}))
	defer gh.Close()
	u := selfupdate.New(selfupdate.Config{Version: "v0.6.1", Repo: "o/r", APIBase: gh.URL, Executable: "/nonexistent"})
	ts = newTestServer(t, Options{Update: u})

	res, err = http.Post(ts.URL+"/api/update/check", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var st selfupdate.Status
	if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || st.Latest == nil || st.Latest.Tag != "v0.6.1" || st.Available || st.Enabled {
		t.Errorf("check: %d %+v", res.StatusCode, st)
	}
	for path, want := range map[string]int{"/api/update": http.StatusConflict, "/api/update/rollback": http.StatusNotFound} {
		res, err := http.Post(ts.URL+path, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("POST %s = %d, want %d", path, res.StatusCode, want)
		}
	}
}
