package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v0.7.0", "v0.6.1", true},
		{"v0.6.1", "v0.6.1", false},
		{"v0.6.0", "v0.6.1", false},
		{"v1.0.0", "v0.99.99", true},
		{"v0.10.0", "v0.9.0", true},
		{"v0.7.0", "v0.7.0-rc.1", true},
		{"v0.7.0-rc.1", "v0.7.0", false},
		{"v0.7.0-rc.2", "v0.7.0-rc.1", true},
		{"v0.7.0", "dev", true},
		{"v0.6.1", "v0.6.1-4-g1f66bdd", false}, // v0.6.1 のあとのコミットからビルドしたもの
		{"v0.6.1", "v0.6.1-4-g1f66bdd-dirty", false},
		{"v0.6.1", "v0.6.1-dirty", false},
		{"v0.7.0", "v0.6.1-4-g1f66bdd", true},
		{"latest", "v0.6.1", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// fakeBinary は --version で ver を出すシェルスクリプト (niwakubed の代わり)。
func fakeBinary(ver string) []byte {
	return []byte("#!/bin/sh\necho " + ver + "\n")
}

type fakeGitHub struct {
	*httptest.Server
	tag    string
	binary []byte
	sum    string // 空ならバイナリの正しいハッシュ
	hits   atomic.Int32
}

func newFakeGitHub(t *testing.T, tag string) *fakeGitHub {
	g := &fakeGitHub{tag: tag, binary: fakeBinary(tag)}
	asset := "niwakubed-linux-" + runtime.GOARCH
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		g.hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": g.tag, "name": g.tag, "html_url": "https://github.com/o/r/releases/tag/" + g.tag, "body": "notes",
			"published_at": "2026-12-01T00:00:00Z",
			"assets": []map[string]string{
				{"name": asset, "browser_download_url": g.URL + "/dl/" + asset},
				{"name": "niwakubed-linux-other", "browser_download_url": g.URL + "/dl/other"},
				{"name": "SHA256SUMS", "browser_download_url": g.URL + "/dl/SHA256SUMS"},
			},
		})
	})
	mux.HandleFunc("GET /dl/SHA256SUMS", func(w http.ResponseWriter, r *http.Request) {
		sum := g.sum
		if sum == "" {
			h := sha256.Sum256(g.binary)
			sum = hex.EncodeToString(h[:])
		}
		fmt.Fprintf(w, "%s  niwakubed-linux-other\n%s  %s\n", strings.Repeat("0", 64), sum, asset)
	})
	mux.HandleFunc("GET /dl/"+asset, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(g.binary) })
	g.Server = httptest.NewServer(mux)
	t.Cleanup(g.Close)
	return g
}

type harness struct {
	u        *Updater
	exe      string
	restarts atomic.Int32
	busy     atomic.Value
}

func newHarness(t *testing.T, g *fakeGitHub, current string) *harness {
	dir := t.TempDir()
	h := &harness{exe: filepath.Join(dir, "niwakubed")}
	if err := os.WriteFile(h.exe, fakeBinary(current), 0o755); err != nil {
		t.Fatal(err)
	}
	h.busy.Store("")
	h.u = New(Config{Version: current, Repo: "o/r", APIBase: g.URL, Executable: h.exe,
		Restart: func() error { h.restarts.Add(1); return nil },
		Busy:    func(context.Context) string { return h.busy.Load().(string) }})
	return h
}

// wait は操作が終わる (restarting か failed になる) まで待つ。
func (h *harness) wait(t *testing.T) Status {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st := h.u.Status(context.Background())
		if st.State == "restarting" || st.State == "failed" {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the operation did not finish")
	return Status{}
}

func version(t *testing.T, path string) string {
	t.Helper()
	v, err := binaryVersion(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestUpdateAndRollback(t *testing.T) {
	ctx := context.Background()
	g := newFakeGitHub(t, "v0.7.0")
	h := newHarness(t, g, "v0.6.1")

	// まだ調べていない
	if st := h.u.Status(ctx); st.Available || st.Latest != nil || !st.Enabled {
		t.Fatalf("before check: %+v", st)
	}
	if err := h.u.Update(ctx); !errors.Is(err, ErrNoUpdate) {
		t.Fatalf("update before check: %v", err)
	}
	if err := h.u.Check(ctx); err != nil {
		t.Fatal(err)
	}
	st := h.u.Status(ctx)
	if !st.Available || st.Latest.Tag != "v0.7.0" || st.Latest.Notes != "notes" || st.Previous != "" {
		t.Fatalf("after check: %+v", st)
	}

	// クラスタの操作中は更新しない
	h.busy.Store("クラスタ a を操作中です")
	if err := h.u.Update(ctx); !errors.Is(err, ErrBusy) {
		t.Fatalf("update while busy: %v", err)
	}
	h.busy.Store("")

	if err := h.u.Update(ctx); err != nil {
		t.Fatal(err)
	}
	if st := h.wait(t); st.State != "restarting" || st.Error != "" {
		t.Fatalf("update: %+v", st)
	}
	if v := version(t, h.exe); v != "v0.7.0" {
		t.Errorf("installed binary = %s", v)
	}
	if v := version(t, h.exe+".prev"); v != "v0.6.1" {
		t.Errorf("previous binary = %s", v)
	}
	if h.restarts.Load() != 1 {
		t.Errorf("restarts = %d", h.restarts.Load())
	}
	if st := h.u.Status(ctx); st.Previous != "v0.6.1" {
		t.Errorf("previous = %q", st.Previous)
	}
	// 再起動を待っている間は、もう一度は受け付けない
	if err := h.u.Rollback(ctx); !errors.Is(err, ErrBusy) {
		t.Errorf("rollback while restarting: %v", err)
	}

	// 再起動したあと (新しい Updater) に戻す: 今のものと前のものが入れ替わる
	h2 := &harness{exe: h.exe}
	h2.u = New(Config{Version: "v0.7.0", Repo: "o/r", APIBase: g.URL, Executable: h.exe, Restart: func() error { h2.restarts.Add(1); return nil }})
	if err := h2.u.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if st := h2.wait(t); st.State != "restarting" {
		t.Fatalf("rollback: %+v", st)
	}
	if v := version(t, h.exe); v != "v0.6.1" {
		t.Errorf("after rollback = %s", v)
	}
	if v := version(t, h.exe+".prev"); v != "v0.7.0" {
		t.Errorf("previous after rollback = %s", v)
	}
	if h2.restarts.Load() != 1 {
		t.Errorf("restarts = %d", h2.restarts.Load())
	}
}

func TestUpdateRejectsBadBinary(t *testing.T) {
	ctx := context.Background()
	for name, setup := range map[string]func(g *fakeGitHub){
		"hash":    func(g *fakeGitHub) { g.sum = strings.Repeat("a", 64) },
		"version": func(g *fakeGitHub) { g.binary = fakeBinary("v0.6.9") },
	} {
		t.Run(name, func(t *testing.T) {
			g := newFakeGitHub(t, "v0.7.0")
			setup(g)
			h := newHarness(t, g, "v0.6.1")
			if err := h.u.Check(ctx); err != nil {
				t.Fatal(err)
			}
			if err := h.u.Update(ctx); err != nil {
				t.Fatal(err)
			}
			st := h.wait(t)
			if st.State != "failed" || st.Error == "" {
				t.Fatalf("status = %+v", st)
			}
			if v := version(t, h.exe); v != "v0.6.1" {
				t.Errorf("binary was replaced: %s", v)
			}
			if _, err := os.Stat(h.exe + ".prev"); err == nil {
				t.Error(".prev should not exist")
			}
			if h.restarts.Load() != 0 {
				t.Error("restarted after a failed update")
			}
			entries, _ := os.ReadDir(filepath.Dir(h.exe))
			if len(entries) != 1 {
				t.Errorf("leftover files: %v", entries)
			}
		})
	}
}

func TestNoUpdateWhenLatest(t *testing.T) {
	ctx := context.Background()
	g := newFakeGitHub(t, "v0.6.1")
	h := newHarness(t, g, "v0.6.1")
	if err := h.u.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if st := h.u.Status(ctx); st.Available {
		t.Errorf("available on the latest version: %+v", st)
	}
	if err := h.u.Update(ctx); !errors.Is(err, ErrNoUpdate) {
		t.Errorf("update = %v", err)
	}
	if err := h.u.Rollback(ctx); !errors.Is(err, ErrNoPrevious) {
		t.Errorf("rollback = %v", err)
	}
}

func TestDisabledWithoutSystemd(t *testing.T) {
	ctx := context.Background()
	g := newFakeGitHub(t, "v0.7.0")
	h := newHarness(t, g, "v0.6.1")
	h.u.cfg.Restart = nil
	_ = h.u.Check(ctx)
	st := h.u.Status(ctx)
	if st.Enabled || st.Reason == "" || !st.Available {
		t.Errorf("status = %+v", st)
	}
	if err := h.u.Update(ctx); !errors.Is(err, ErrDisabled) {
		t.Errorf("update = %v", err)
	}
}

func TestCheckError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "rate limited", http.StatusForbidden) }))
	defer srv.Close()
	u := New(Config{Version: "v0.6.1", Repo: "o/r", APIBase: srv.URL, Executable: "/nonexistent"})
	if err := u.Check(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if st := u.Status(context.Background()); st.CheckErr == "" || st.CheckedAt.IsZero() {
		t.Errorf("status = %+v", st)
	}
}
