// Package metrics は、ホスト (ミニPC) とノード (VM / コンテナ) のリソースの使用量を定期的に読み、履歴を持つ。
//
// ホストは /proc (CPU、メモリ、PSI) を読む。ノードはどのバックエンドでも systemd-run の
// unit (niwakube-vm-<名前>.service) で動くので、その cgroup (v2) の cpu.stat と memory.current を読む。
// 履歴はメモリに持ち、data-dir のファイルにも書き出して、niwakubed を再起動しても 7 日分を残す。
package metrics

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HostPoint はホストの 1 点。
type HostPoint struct {
	T          int64   `json:"t"`
	CPU        float64 `json:"cpu"`        // CPU の使用率 (%、全コアで 100)
	Mem        float64 `json:"mem"`        // 使っているメモリ (MiB。MemTotal - MemAvailable)
	Swap       float64 `json:"swap"`       // 使っているスワップ (MiB)
	PSICPU     float64 `json:"psiCpu"`     // CPU を待っていた時間の割合 (PSI の some avg10、%)
	PSIMem     float64 `json:"psiMem"`     // メモリを待っていた時間の割合 (some avg10、%)
	PSIMemFull float64 `json:"psiMemFull"` // すべてのタスクがメモリを待っていた時間の割合 (full avg10、%)
}

// NodePoint はノード 1 つの 1 点。
type NodePoint struct {
	T   int64   `json:"t"`
	CPU float64 `json:"cpu"` // 使っている CPU (コア数)
	Mem float64 `json:"mem"` // 使っているメモリ (MiB。cgroup の memory.current から inactive_file を引いた working set)
}

// Machine は使用量を読むノード (niwakubed が管理している VM / コンテナ)。
type Machine struct {
	Name      string
	Cluster   string // 所属するクラスタ (単体の VM なら空)
	Role      string
	CPUs      int
	MemoryMiB int
}

// Config は Collector の設定。
type Config struct {
	// Machines は今あるノードを返す
	Machines func(ctx context.Context) ([]Machine, error)
	// File は履歴を書き出すファイル (gzip した JSON)。空なら書き出さない
	File string
	// Interval は読む間隔 (既定 10 秒。tiers の最初の刻みと同じにする)
	Interval time.Duration
	// SaveEvery はファイルに書き出す間隔 (既定 5 分)。止めるときにも書き出す
	SaveEvery time.Duration
	// ProcRoot と CgroupRoot はテスト用 (既定 /proc と /sys/fs/cgroup)
	ProcRoot   string
	CgroupRoot string
	// Unit はノードの cgroup の CgroupRoot からの相対パス (既定 system.slice/niwakube-vm-<名前>.service)
	Unit func(name string) string
	Log  *slog.Logger
	Now  func() time.Time
}

type nodeSeries struct {
	Cluster   string             `json:"cluster,omitempty"`
	Role      string             `json:"role,omitempty"`
	CPUs      int                `json:"cpus"`
	MemoryMiB int                `json:"memoryMiB"`
	Series    *series[NodePoint] `json:"series"`
}

type cpuPrev struct {
	usage int64 // 使った CPU の時間 (ホストは jiffies の busy、ノードは usec)
	total int64 // ホストは jiffies の合計、ノードは読んだ時刻 (usec)
}

// Collector はホストとノードの使用量を読み、履歴を持つ。
type Collector struct {
	cfg Config

	mu       sync.Mutex
	host     *series[HostPoint]
	nodes    map[string]*nodeSeries
	hostPrev *cpuPrev
	nodePrev map[string]cpuPrev
}

func New(cfg Config) *Collector {
	if cfg.Interval <= 0 {
		cfg.Interval = tiers[0].Step
	}
	if cfg.SaveEvery <= 0 {
		cfg.SaveEvery = 5 * time.Minute
	}
	if cfg.ProcRoot == "" {
		cfg.ProcRoot = "/proc"
	}
	if cfg.CgroupRoot == "" {
		cfg.CgroupRoot = "/sys/fs/cgroup"
	}
	if cfg.Unit == nil {
		cfg.Unit = func(name string) string { return "system.slice/niwakube-vm-" + name + ".service" }
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Collector{cfg: cfg, host: newSeries[HostPoint](), nodes: map[string]*nodeSeries{}, nodePrev: map[string]cpuPrev{}}
}

// Run は ctx が終わるまで Interval ごとに読み、SaveEvery ごとと終わるときにファイルに書き出す。
// 始めにファイルから履歴を読み込む。
func (c *Collector) Run(ctx context.Context) {
	if err := c.Load(); err != nil {
		c.cfg.Log.Warn("metrics: cannot load the history (starting empty)", "file", c.cfg.File, "err", err)
	}
	tick := time.NewTicker(c.cfg.Interval)
	defer tick.Stop()
	save := time.NewTicker(c.cfg.SaveEvery)
	defer save.Stop()
	c.Sample(ctx)
	for {
		select {
		case <-ctx.Done():
			if err := c.Save(); err != nil {
				c.cfg.Log.Warn("metrics: cannot save the history", "file", c.cfg.File, "err", err)
			}
			return
		case <-tick.C:
			c.Sample(ctx)
		case <-save.C:
			if err := c.Save(); err != nil {
				c.cfg.Log.Warn("metrics: cannot save the history", "file", c.cfg.File, "err", err)
			}
		}
	}
}

// Sample はホストと動いているノードの使用量を 1 回読んで履歴に足す。
// CPU は前回との差から出すので、初回 (と、ノードが起動し直した直後) は足さない。
func (c *Collector) Sample(ctx context.Context) {
	now := c.cfg.Now()
	t := now.Unix()
	var machines []Machine
	if c.cfg.Machines != nil {
		ms, err := c.cfg.Machines(ctx)
		if err != nil {
			c.cfg.Log.Warn("metrics: cannot list the machines", "err", err)
		}
		machines = ms
	}

	hp, hostOK := c.readHost(t)
	type nodeRead struct {
		m     Machine
		usage int64 // usec
		mem   float64
	}
	var reads []nodeRead
	for _, m := range machines {
		dir := filepath.Join(c.cfg.CgroupRoot, c.cfg.Unit(m.Name))
		usage, err := readCPUUsage(filepath.Join(dir, "cpu.stat"))
		if err != nil {
			continue // 動いていない (unit が無い)
		}
		mem, err := readWorkingSet(dir)
		if err != nil {
			continue
		}
		reads = append(reads, nodeRead{m: m, usage: usage, mem: mem})
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if hostOK {
		c.host.add(hp)
	}
	seen := map[string]bool{}
	nowUsec := now.UnixMicro()
	for _, r := range reads {
		seen[r.m.Name] = true
		prev, ok := c.nodePrev[r.m.Name]
		c.nodePrev[r.m.Name] = cpuPrev{usage: r.usage, total: nowUsec}
		if !ok || r.usage < prev.usage || nowUsec <= prev.total {
			continue
		}
		ns := c.nodes[r.m.Name]
		if ns == nil {
			ns = &nodeSeries{Series: newSeries[NodePoint]()}
			c.nodes[r.m.Name] = ns
		}
		ns.Cluster, ns.Role, ns.CPUs, ns.MemoryMiB = r.m.Cluster, r.m.Role, r.m.CPUs, r.m.MemoryMiB
		cores := float64(r.usage-prev.usage) / float64(nowUsec-prev.total)
		ns.Series.add(NodePoint{T: t, CPU: round(cores, 3), Mem: round(r.mem, 1)})
	}
	for name := range c.nodePrev {
		if !seen[name] {
			delete(c.nodePrev, name) // 止まった。次に動いたときは差を取り直す
		}
	}
	// 止まっているノード・消したノードの古い点も消し、空になった履歴は捨てる
	for name, ns := range c.nodes {
		if !seen[name] {
			ns.Series.prune(t)
		}
		if ns.Series.newest() == 0 {
			delete(c.nodes, name)
		}
	}
}

// readHost はホストの使用量を読む。CPU の前回の値が無ければ false。
func (c *Collector) readHost(t int64) (HostPoint, bool) {
	p := HostPoint{T: t}
	busy, total, err := readProcStat(filepath.Join(c.cfg.ProcRoot, "stat"))
	if err != nil {
		return p, false
	}
	mi := readMeminfo(filepath.Join(c.cfg.ProcRoot, "meminfo"))
	p.Mem = round(float64(mi["MemTotal"]-mi["MemAvailable"])/1024, 1)
	p.Swap = round(float64(mi["SwapTotal"]-mi["SwapFree"])/1024, 1)
	p.PSICPU = readPSI(filepath.Join(c.cfg.ProcRoot, "pressure", "cpu"), "some")
	p.PSIMem = readPSI(filepath.Join(c.cfg.ProcRoot, "pressure", "memory"), "some")
	p.PSIMemFull = readPSI(filepath.Join(c.cfg.ProcRoot, "pressure", "memory"), "full")

	c.mu.Lock()
	prev := c.hostPrev
	c.hostPrev = &cpuPrev{usage: busy, total: total}
	c.mu.Unlock()
	if prev == nil || total <= prev.total || busy < prev.usage {
		return p, false
	}
	p.CPU = round(float64(busy-prev.usage)/float64(total-prev.total)*100, 2)
	return p, true
}

// ---------- 読み出し ----------

// Range は見る期間。
type Range struct {
	Name string
	Span time.Duration
	tier int
}

// Ranges は API で選べる期間。
var Ranges = []Range{
	{Name: "1h", Span: time.Hour, tier: 0},
	{Name: "6h", Span: 6 * time.Hour, tier: 1},
	{Name: "24h", Span: 24 * time.Hour, tier: 1},
	{Name: "7d", Span: 7 * 24 * time.Hour, tier: 2},
}

// ErrBadRange は知らない期間。
var ErrBadRange = errors.New("unknown range (1h, 6h, 24h or 7d)")

// NodeHistory はノード 1 つの履歴。
type NodeHistory struct {
	Name      string      `json:"name"`
	Cluster   string      `json:"cluster,omitempty"`
	Role      string      `json:"role,omitempty"`
	CPUs      int         `json:"cpus"`      // 割り当てた vCPU (最後に読んだとき)
	MemoryMiB int         `json:"memoryMiB"` // 割り当てたメモリ (最後に読んだとき)
	Points    []NodePoint `json:"points"`
	// Current は最後に読んだ値 (10 秒刻み)。止まっていれば無い
	Current *NodePoint `json:"current,omitempty"`
}

// History は期間の履歴。
type History struct {
	Range       string        `json:"range"`
	Step        int           `json:"step"` // 点の間隔 (秒)
	From        int64         `json:"from"`
	To          int64         `json:"to"`
	CPUs        int           `json:"cpus"`        // ホストの CPU の数
	MemTotalMiB float64       `json:"memTotalMiB"` // ホストのメモリ
	SwapTotal   float64       `json:"swapTotalMiB"`
	Host        []HostPoint   `json:"host"`
	Nodes       []NodeHistory `json:"nodes"`
	// Current は最後に読んだホストの値 (10 秒刻み)。まだ無ければ無い
	Current *HostPoint `json:"current,omitempty"`
}

// History は期間 rangeName の履歴を返す。cluster が空でなければ、そのクラスタのノードだけを返す。
// ノードは、今は無いもの (消したクラスタ) でも期間内の点があれば返す。
func (c *Collector) History(rangeName, cluster string) (*History, error) {
	var r *Range
	for i := range Ranges {
		if Ranges[i].Name == rangeName {
			r = &Ranges[i]
		}
	}
	if r == nil {
		return nil, ErrBadRange
	}
	now := c.cfg.Now().Unix()
	since := now - int64(r.Span/time.Second)
	mi := readMeminfo(filepath.Join(c.cfg.ProcRoot, "meminfo"))
	h := &History{Range: r.Name, Step: int(tiers[r.tier].Step / time.Second), From: since, To: now,
		CPUs: runtime.NumCPU(), MemTotalMiB: float64(mi["MemTotal"]) / 1024, SwapTotal: float64(mi["SwapTotal"]) / 1024,
		Nodes: []NodeHistory{}}

	fresh := now - int64(3*c.cfg.Interval/time.Second)
	c.mu.Lock()
	defer c.mu.Unlock()
	h.Host = c.host.window(r.tier, since)
	if p, ok := c.host.last(); ok && p.T >= fresh {
		h.Current = &p
	}
	for name, ns := range c.nodes {
		if cluster != "" && ns.Cluster != cluster {
			continue
		}
		ps := ns.Series.window(r.tier, since)
		if len(ps) == 0 {
			continue
		}
		nh := NodeHistory{Name: name, Cluster: ns.Cluster, Role: ns.Role, CPUs: ns.CPUs, MemoryMiB: ns.MemoryMiB, Points: ps}
		if p, ok := ns.Series.last(); ok && p.T >= fresh {
			nh.Current = &p
		}
		h.Nodes = append(h.Nodes, nh)
	}
	sort.Slice(h.Nodes, func(i, j int) bool {
		if h.Nodes[i].Cluster != h.Nodes[j].Cluster {
			return h.Nodes[i].Cluster < h.Nodes[j].Cluster
		}
		return h.Nodes[i].Name < h.Nodes[j].Name
	})
	return h, nil
}

// Current は最後に読んだホストの値。まだ無ければ nil。
func (c *Collector) Current() *HostPoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p, ok := c.host.last(); ok && p.T >= c.cfg.Now().Unix()-int64(3*c.cfg.Interval/time.Second) {
		return &p
	}
	return nil
}

// ---------- ファイル ----------

const fileVersion = 1

type fileData struct {
	Version int                    `json:"version"`
	Saved   int64                  `json:"saved"`
	Host    *series[HostPoint]     `json:"host"`
	Nodes   map[string]*nodeSeries `json:"nodes"`
}

// Save は履歴をファイルに書き出す (一時ファイルに書いてから置き換える)。
func (c *Collector) Save() error {
	if c.cfg.File == "" {
		return nil
	}
	c.mu.Lock()
	b, err := json.Marshal(fileData{Version: fileVersion, Saved: c.cfg.Now().Unix(), Host: c.host, Nodes: c.nodes})
	c.mu.Unlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.cfg.File), 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(c.cfg.File), ".metrics-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	zw := gzip.NewWriter(f)
	if _, err := zw.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o640); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), c.cfg.File)
}

// Load はファイルから履歴を読み込む。ファイルが無ければ何もしない。古くなった点は捨てる。
func (c *Collector) Load() error {
	if c.cfg.File == "" {
		return nil
	}
	f, err := os.Open(c.cfg.File)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	var d fileData
	if err := json.NewDecoder(zr).Decode(&d); err != nil {
		return err
	}
	if d.Version != fileVersion {
		return fmt.Errorf("unknown version %d", d.Version)
	}
	now := c.cfg.Now().Unix()
	c.mu.Lock()
	defer c.mu.Unlock()
	if d.Host != nil {
		d.Host.fix()
		d.Host.prune(now)
		c.host = d.Host
	}
	c.nodes = map[string]*nodeSeries{}
	for name, ns := range d.Nodes {
		if ns == nil || ns.Series == nil {
			continue
		}
		ns.Series.fix()
		ns.Series.prune(now)
		if ns.Series.newest() > 0 {
			c.nodes[name] = ns
		}
	}
	return nil
}

// ---------- /proc と cgroup ----------

// readProcStat は /proc/stat の cpu 行から、busy と合計の jiffies を返す (iowait は待ちとして busy に入れない)。
func readProcStat(path string) (busy, total int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 5 || fields[0] != "cpu" {
			continue
		}
		var idle int64
		// user nice system idle iowait irq softirq steal (guest と guest_nice は user に含まれている)
		for i, s := range fields[1:] {
			if i >= 8 {
				break
			}
			v, _ := strconv.ParseInt(s, 10, 64)
			total += v
			if i == 3 || i == 4 {
				idle += v
			}
		}
		return total - idle, total, nil
	}
	return 0, 0, fmt.Errorf("%s: no cpu line", path)
}

// readMeminfo は /proc/meminfo を kB の値で返す。
func readMeminfo(path string) map[string]int64 {
	out := map[string]int64{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		v, _ := strconv.ParseInt(fields[1], 10, 64)
		out[strings.TrimSuffix(fields[0], ":")] = v
	}
	return out
}

// readPSI は /proc/pressure/* の kind (some / full) の行の avg10 を返す。読めなければ 0。
func readPSI(path, kind string) float64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != kind {
			continue
		}
		for _, f := range fields[1:] {
			if v, ok := strings.CutPrefix(f, "avg10="); ok {
				x, _ := strconv.ParseFloat(v, 64)
				return x
			}
		}
	}
	return 0
}

// readCPUUsage は cgroup の cpu.stat の usage_usec を返す。
func readCPUUsage(path string) (int64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
			return strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		}
	}
	return 0, fmt.Errorf("%s: no usage_usec", path)
}

// readWorkingSet は cgroup のメモリの working set (memory.current - inactive_file) を MiB で返す。
// ページキャッシュのうち、すぐに捨てられる分は使っているメモリに数えない (kubelet や cAdvisor と同じ)。
func readWorkingSet(dir string) (float64, error) {
	b, err := os.ReadFile(filepath.Join(dir, "memory.current"))
	if err != nil {
		return 0, err
	}
	cur, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, err
	}
	if st, err := os.ReadFile(filepath.Join(dir, "memory.stat")); err == nil {
		for _, line := range strings.Split(string(st), "\n") {
			if v, ok := strings.CutPrefix(line, "inactive_file "); ok {
				n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
				if n < cur {
					cur -= n
				}
				break
			}
		}
	}
	return float64(cur) / (1 << 20), nil
}

func round(v float64, digits int) float64 {
	p := 1.0
	for range digits {
		p *= 10
	}
	if v < 0 {
		return -float64(int64(-v*p+0.5)) / p
	}
	return float64(int64(v*p+0.5)) / p
}
