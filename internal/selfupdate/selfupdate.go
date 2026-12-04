// Package selfupdate は niwakubed を GitHub のリリースから更新する。
//
// 最新のリリースを GitHub の API で調べ、このアーキテクチャのバイナリ (niwakubed-linux-<arch>) と SHA256SUMS を取ってきて
// ハッシュを確かめ、--version が新しいタグを返すことも確かめてから、動いているバイナリと置き換える。
// 前のバイナリは <名前>.prev に残し、戻せるようにする。置き換えたら systemd に再起動を頼む
// (VM / コンテナは別の unit なので、niwakubed を再起動しても止まらない)。
package selfupdate

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// ErrBusy は更新・戻すことを今はできない (別の更新が動いている、クラスタの操作中など)。
	ErrBusy = errors.New("busy")
	// ErrNoUpdate は新しいリリースが無い。
	ErrNoUpdate = errors.New("already up to date")
	// ErrNoPrevious は戻す前のバイナリが無い。
	ErrNoPrevious = errors.New("no previous version to roll back to")
	// ErrDisabled は自己更新を使えない (systemd で動いていない、など)。
	ErrDisabled = errors.New("self-update is not available")
)

// Config は Updater の設定。
type Config struct {
	// Version は今のバージョン (v0.6.1 など。ソースからビルドしたものは dev)
	Version string
	// Repo は GitHub のリポジトリ (owner/name)
	Repo string
	// APIBase は GitHub の API (既定 https://api.github.com。テスト用)
	APIBase string
	// Executable は置き換えるバイナリ (既定 os.Executable())
	Executable string
	// Restart は niwakubed の再起動を頼む。nil なら更新できない (置き換えても新しいものが動かないため)
	Restart func() error
	// Busy は今は更新すべきでない理由を返す (クラスタの操作中など)。空なら更新してよい
	Busy func(ctx context.Context) string
	// CheckEvery は最新のリリースを調べ直す間隔 (既定 6 時間)
	CheckEvery time.Duration
	Client     *http.Client
	Log        *slog.Logger
	Now        func() time.Time
}

// Release は GitHub のリリース。
type Release struct {
	Tag         string    `json:"tag"`
	Name        string    `json:"name,omitempty"`
	URL         string    `json:"url"`
	Notes       string    `json:"notes,omitempty"`
	PublishedAt time.Time `json:"publishedAt"`
	binary      string    // このアーキテクチャのバイナリの URL
	sums        string    // SHA256SUMS の URL
}

// Status は更新の状態。
type Status struct {
	Current string `json:"current"`
	// Latest は最新のリリース (まだ調べていない・調べられなければ無い)
	Latest *Release `json:"latest,omitempty"`
	// Available は Latest が今より新しく、このアーキテクチャのバイナリがあるとき true
	Available bool      `json:"available"`
	CheckedAt time.Time `json:"checkedAt,omitzero"`
	CheckErr  string    `json:"checkError,omitempty"`
	// State は進行中の操作: "" / downloading / verifying / installing / restarting / failed
	State string `json:"state,omitempty"`
	Error string `json:"error,omitempty"`
	// Previous は戻せる前のバージョン (無ければ空)
	Previous string `json:"previous,omitempty"`
	// Enabled は更新できるとき true (systemd で動いている)。false なら Reason に理由
	Enabled bool   `json:"enabled"`
	Reason  string `json:"reason,omitempty"`
	// Busy は今は更新できない理由 (クラスタの操作中など)。空なら更新できる
	Busy string `json:"busy,omitempty"`
}

// Updater は niwakubed の自己更新。
type Updater struct {
	cfg Config

	mu        sync.Mutex
	latest    *Release
	checkedAt time.Time
	checkErr  string
	state     string
	err       string
	prev      prevCache
}

// prevCache は前のバイナリのバージョン (状態を見るたびに実行しないよう、ファイルが変わるまで覚えておく)。
type prevCache struct {
	mod     time.Time
	size    int64
	version string
}

func New(cfg Config) *Updater {
	if cfg.Repo == "" {
		cfg.Repo = "sat0ken/niwakube"
	}
	if cfg.APIBase == "" {
		cfg.APIBase = "https://api.github.com"
	}
	if cfg.Executable == "" {
		if exe, err := os.Executable(); err == nil {
			if real, err := filepath.EvalSymlinks(exe); err == nil {
				exe = real
			}
			cfg.Executable = exe
		}
	}
	if cfg.CheckEvery <= 0 {
		cfg.CheckEvery = 6 * time.Hour
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: 10 * time.Minute}
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Updater{cfg: cfg}
}

// Run は ctx が終わるまで、CheckEvery ごとに最新のリリースを調べる (起動直後にも調べる)。
func (u *Updater) Run(ctx context.Context) {
	t := time.NewTicker(u.cfg.CheckEvery)
	defer t.Stop()
	for {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		if err := u.Check(cctx); err != nil && ctx.Err() == nil {
			u.cfg.Log.Warn("self-update: cannot check the latest release", "repo", u.cfg.Repo, "err", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (u *Updater) assetName() string { return "niwakubed-linux-" + runtime.GOARCH }

// Check は GitHub で最新のリリースを調べる。
func (u *Updater) Check(ctx context.Context) error {
	rel, err := u.fetchLatest(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.checkedAt = u.cfg.Now()
	if err != nil {
		u.checkErr = err.Error()
		return err
	}
	u.latest, u.checkErr = rel, ""
	return nil
}

func (u *Updater) fetchLatest(ctx context.Context) (*Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/repos/%s/releases/latest", u.cfg.APIBase, u.cfg.Repo), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "niwakubed/"+u.cfg.Version)
	res, err := u.cfg.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API: %s", res.Status)
	}
	var r struct {
		TagName     string    `json:"tag_name"`
		Name        string    `json:"name"`
		HTMLURL     string    `json:"html_url"`
		Body        string    `json:"body"`
		PublishedAt time.Time `json:"published_at"`
		Draft       bool      `json:"draft"`
		Prerelease  bool      `json:"prerelease"`
		Assets      []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&r); err != nil {
		return nil, fmt.Errorf("GitHub API: %w", err)
	}
	if r.TagName == "" {
		return nil, errors.New("GitHub API: the release has no tag")
	}
	rel := &Release{Tag: r.TagName, Name: r.Name, URL: r.HTMLURL, Notes: r.Body, PublishedAt: r.PublishedAt}
	for _, a := range r.Assets {
		switch a.Name {
		case u.assetName():
			rel.binary = a.URL
		case "SHA256SUMS":
			rel.sums = a.URL
		}
	}
	return rel, nil
}

// Status は今の状態を返す。
func (u *Updater) Status(ctx context.Context) Status {
	u.mu.Lock()
	st := Status{Current: u.cfg.Version, Latest: u.latest, CheckedAt: u.checkedAt, CheckErr: u.checkErr, State: u.state, Error: u.err}
	u.mu.Unlock()
	if st.Latest != nil {
		st.Available = st.Latest.binary != "" && st.Latest.sums != "" && Newer(st.Latest.Tag, st.Current)
	}
	st.Previous = u.previousVersion(ctx)
	st.Enabled, st.Reason = u.enabled()
	if st.Enabled && u.cfg.Busy != nil {
		st.Busy = u.cfg.Busy(ctx)
	}
	return st
}

func (u *Updater) enabled() (bool, string) {
	if u.cfg.Restart == nil {
		return false, "niwakubed が systemd で動いていないので、置き換えても再起動できません"
	}
	if u.cfg.Executable == "" {
		return false, "niwakubed のバイナリの場所がわかりません"
	}
	return true, ""
}

func (u *Updater) prevPath() string { return u.cfg.Executable + ".prev" }

// previousVersion は前のバイナリのバージョン (--version)。無ければ空。
func (u *Updater) previousVersion(ctx context.Context) string {
	if u.cfg.Executable == "" {
		return ""
	}
	fi, err := os.Stat(u.prevPath())
	if err != nil {
		return ""
	}
	u.mu.Lock()
	c := u.prev
	u.mu.Unlock()
	if c.version != "" && c.mod.Equal(fi.ModTime()) && c.size == fi.Size() {
		return c.version
	}
	v, err := binaryVersion(ctx, u.prevPath())
	if err != nil {
		v = "(不明)"
	}
	u.mu.Lock()
	u.prev = prevCache{mod: fi.ModTime(), size: fi.Size(), version: v}
	u.mu.Unlock()
	return v
}

// begin は操作を始められるか確かめ、state にする。
func (u *Updater) begin(ctx context.Context, state string) error {
	if ok, reason := u.enabled(); !ok {
		return fmt.Errorf("%w: %s", ErrDisabled, reason)
	}
	if u.cfg.Busy != nil {
		if why := u.cfg.Busy(ctx); why != "" {
			return fmt.Errorf("%w: %s", ErrBusy, why)
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state != "" && u.state != "failed" {
		return fmt.Errorf("%w: %s", ErrBusy, u.state)
	}
	u.state, u.err = state, ""
	return nil
}

func (u *Updater) setState(s string) {
	u.mu.Lock()
	u.state = s
	u.mu.Unlock()
}

func (u *Updater) fail(err error) {
	u.cfg.Log.Error("self-update failed", "err", err)
	u.mu.Lock()
	u.state, u.err = "failed", err.Error()
	u.mu.Unlock()
}

// Update は最新のリリースに更新する (裏で動かす)。新しいリリースが無ければ ErrNoUpdate。
func (u *Updater) Update(ctx context.Context) error {
	st := u.Status(ctx)
	if !st.Available {
		return ErrNoUpdate
	}
	if err := u.begin(ctx, "downloading"); err != nil {
		return err
	}
	rel := st.Latest
	go func() {
		if err := u.install(context.Background(), rel); err != nil {
			u.fail(err)
			return
		}
		u.restart(rel.Tag)
	}()
	return nil
}

// Rollback は前のバイナリに戻す (裏で動かす)。
func (u *Updater) Rollback(ctx context.Context) error {
	if _, err := os.Stat(u.prevPath()); err != nil {
		return ErrNoPrevious
	}
	if err := u.begin(ctx, "installing"); err != nil {
		return err
	}
	go func() {
		prev := u.previousVersion(context.Background())
		// 今のバイナリと前のバイナリを入れ替える (もう一度戻すと、また今のものになる)
		tmp := u.cfg.Executable + ".swap"
		if err := os.Rename(u.cfg.Executable, tmp); err != nil {
			u.fail(err)
			return
		}
		if err := os.Rename(u.prevPath(), u.cfg.Executable); err != nil {
			_ = os.Rename(tmp, u.cfg.Executable)
			u.fail(err)
			return
		}
		if err := os.Rename(tmp, u.prevPath()); err != nil {
			u.cfg.Log.Warn("self-update: cannot keep the current binary as .prev", "err", err)
		}
		u.restart(prev)
	}()
	return nil
}

func (u *Updater) restart(to string) {
	u.setState("restarting")
	u.cfg.Log.Info("self-update: restarting niwakubed", "from", u.cfg.Version, "to", to)
	if err := u.cfg.Restart(); err != nil {
		u.fail(fmt.Errorf("置き換えましたが、再起動できません (sudo systemctl restart niwakubed で再起動してください): %w", err))
	}
}

// install はリリースのバイナリを取ってきて確かめ、今のバイナリと置き換える (前のものは .prev に残す)。
func (u *Updater) install(ctx context.Context, rel *Release) error {
	dir := filepath.Dir(u.cfg.Executable)
	sums, err := u.download(ctx, rel.sums, 1<<20)
	if err != nil {
		return fmt.Errorf("SHA256SUMS: %w", err)
	}
	want, err := sumFor(string(sums), u.assetName())
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".niwakubed-new-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := u.downloadTo(ctx, rel.binary, tmp); err != nil {
		tmp.Close()
		return fmt.Errorf("%s: %w", u.assetName(), err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	u.setState("verifying")
	got, err := fileSHA256(tmp.Name())
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s のハッシュが SHA256SUMS と合いません (%s / %s)", u.assetName(), got, want)
	}
	if v, err := binaryVersion(ctx, tmp.Name()); err != nil {
		return fmt.Errorf("新しいバイナリを実行できません: %w", err)
	} else if v != rel.Tag {
		return fmt.Errorf("新しいバイナリのバージョンが %s です (%s のはず)", v, rel.Tag)
	}

	u.setState("installing")
	// 今のバイナリを .prev に残す (ハードリンク。できなければ複製)。動いているプロセスは古い inode を使い続ける
	_ = os.Remove(u.prevPath())
	if err := os.Link(u.cfg.Executable, u.prevPath()); err != nil {
		if err := copyFile(u.cfg.Executable, u.prevPath()); err != nil {
			return fmt.Errorf("今のバイナリを残せません: %w", err)
		}
	}
	if err := os.Rename(tmp.Name(), u.cfg.Executable); err != nil {
		return err
	}
	return nil
}

func (u *Updater) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "niwakubed/"+u.cfg.Version)
	res, err := u.cfg.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("download: %s", res.Status)
	}
	return res, nil
}

func (u *Updater) download(ctx context.Context, url string, limit int64) ([]byte, error) {
	res, err := u.get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return io.ReadAll(io.LimitReader(res.Body, limit))
}

func (u *Updater) downloadTo(ctx context.Context, url string, w io.Writer) error {
	res, err := u.get(ctx, url)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, err = io.Copy(w, io.LimitReader(res.Body, 1<<30))
	return err
}

// sumFor は SHA256SUMS (sha256sum の出力) から name のハッシュを探す。
func sumFor(sums, name string) (string, error) {
	sc := bufio.NewScanner(strings.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS に %s がありません", name)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// binaryVersion は path --version の出力を返す。
func binaryVersion(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// describeRe は git describe の「タグのあとのコミット」の部分 (v0.6.1-4-g1f66bdd、-dirty 付きも)。
var describeRe = regexp.MustCompile(`-[0-9]+-g[0-9a-f]+(-dirty)?$|-dirty$`)

// Newer は a が b より新しいバージョンなら true。b が vX.Y.Z の形でなければ (dev など) true。
// プレリリース (v1.2.3-rc.1) は同じ番号の正式版より古いとみなす。
// b が git describe の形 (v0.6.1-4-g1f66bdd: v0.6.1 のあとのコミット) なら、a が v0.6.1 より新しいときだけ true。
func Newer(a, b string) bool {
	pa, ok := parse(a)
	if !ok {
		return false
	}
	if base := describeRe.ReplaceAllString(b, ""); base != b {
		pb, ok := parse(base)
		if !ok {
			return true
		}
		return pa.n != pb.n && Newer(a, base)
	}
	pb, ok := parse(b)
	if !ok {
		return true
	}
	for i := range 3 {
		if pa.n[i] != pb.n[i] {
			return pa.n[i] > pb.n[i]
		}
	}
	switch {
	case pa.pre == pb.pre:
		return false
	case pa.pre == "":
		return true
	case pb.pre == "":
		return false
	}
	return pa.pre > pb.pre
}

type semver struct {
	n   [3]int
	pre string
}

func parse(v string) (semver, bool) {
	var s semver
	v, ok := strings.CutPrefix(v, "v")
	if !ok {
		return s, false
	}
	v, s.pre, _ = strings.Cut(v, "-")
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return s, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return s, false
		}
		s.n[i] = n
	}
	return s, true
}

// SystemdRestart は niwakubed が systemd の unit で動いているとき、その unit を再起動する関数を返す。
// systemd で動いていなければ nil。再起動は systemd がこのプロセスを止めてから行う (--no-block で待たない)。
func SystemdRestart(unit string) func() error {
	if os.Getenv("INVOCATION_ID") == "" || unit == "" {
		return nil
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return nil
	}
	return func() error {
		out, err := exec.Command("systemctl", "--no-block", "restart", unit).CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemctl restart %s: %v: %s", unit, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
}
