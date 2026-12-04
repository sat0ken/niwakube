package metrics

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fakeHost struct {
	t      *testing.T
	proc   string
	cgroup string
}

func newFakeHost(t *testing.T) *fakeHost {
	d := t.TempDir()
	h := &fakeHost{t: t, proc: filepath.Join(d, "proc"), cgroup: filepath.Join(d, "cgroup")}
	h.write(filepath.Join(h.proc, "meminfo"), "MemTotal:       65536000 kB\nMemFree:  1000 kB\nMemAvailable:   49152000 kB\nSwapTotal: 2048000 kB\nSwapFree: 1024000 kB\n")
	h.write(filepath.Join(h.proc, "pressure", "cpu"), "some avg10=1.50 avg60=0.00 avg300=0.00 total=0\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n")
	h.write(filepath.Join(h.proc, "pressure", "memory"), "some avg10=2.25 avg60=0.00 avg300=0.00 total=0\nfull avg10=0.75 avg60=0.00 avg300=0.00 total=0\n")
	return h
}

func (h *fakeHost) write(path, s string) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

// stat は /proc/stat を、busy と idle の jiffies で書く。
func (h *fakeHost) stat(busy, idle int64) {
	h.write(filepath.Join(h.proc, "stat"), fmt.Sprintf("cpu  %d 0 0 %d 0 0 0 0 0 0\ncpu0 1 2 3 4 5 6 7 8 0 0\n", busy, idle))
}

func (h *fakeHost) node(name string, usageUsec, memBytes, inactiveFile int64) {
	dir := filepath.Join(h.cgroup, "system.slice", "niwakube-vm-"+name+".service")
	h.write(filepath.Join(dir, "cpu.stat"), fmt.Sprintf("usage_usec %d\nuser_usec 0\nsystem_usec 0\n", usageUsec))
	h.write(filepath.Join(dir, "memory.current"), fmt.Sprintf("%d\n", memBytes))
	h.write(filepath.Join(dir, "memory.stat"), fmt.Sprintf("anon 1\nfile 2\nactive_file 3\ninactive_file %d\n", inactiveFile))
}

func (h *fakeHost) stopNode(name string) {
	if err := os.RemoveAll(filepath.Join(h.cgroup, "system.slice", "niwakube-vm-"+name+".service")); err != nil {
		h.t.Fatal(err)
	}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock               { return &clock{t: time.Unix(1_800_000_000, 0)} } // 10 分の区切り
func machines(ms ...Machine) func(context.Context) ([]Machine, error) {
	return func(context.Context) ([]Machine, error) { return ms, nil }
}

func TestSampleHostAndNodes(t *testing.T) {
	h := newFakeHost(t)
	clk := newClock()
	c := New(Config{ProcRoot: h.proc, CgroupRoot: h.cgroup, Now: clk.now,
		Machines: machines(
			Machine{Name: "a-cp", Cluster: "a", Role: "control-plane", CPUs: 2, MemoryMiB: 4096},
			Machine{Name: "a-w1", Cluster: "a", Role: "worker", CPUs: 2, MemoryMiB: 4096},
			Machine{Name: "vm1", CPUs: 1, MemoryMiB: 1024},
		)})
	ctx := context.Background()

	h.stat(1000, 9000)
	h.node("a-cp", 1_000_000, 3<<30, 1<<30)
	h.node("a-w1", 0, 1<<30, 0)
	// vm1 は止まっている (cgroup が無い)
	c.Sample(ctx)
	if got := c.Current(); got != nil {
		t.Fatalf("first sample has no CPU delta, got %+v", got)
	}

	clk.add(10 * time.Second)
	h.stat(1000+250, 9000+750)                         // 25%
	h.node("a-cp", 1_000_000+15_000_000, 3<<30, 1<<30) // 10 秒で 15 秒分 = 1.5 コア
	h.node("a-w1", 5_000_000, 1<<30, 0)
	c.Sample(ctx)

	cur := c.Current()
	if cur == nil {
		t.Fatal("no current host point")
	}
	if cur.CPU != 25 || cur.Mem != 16000 || cur.Swap != 1000 || cur.PSICPU != 1.5 || cur.PSIMem != 2.25 || cur.PSIMemFull != 0.75 {
		t.Errorf("host point = %+v", *cur)
	}

	hist, err := c.History("1h", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(hist.Host) != 1 || hist.Step != 10 || hist.MemTotalMiB != 64000 {
		t.Errorf("history host = %+v step %d memTotal %v", hist.Host, hist.Step, hist.MemTotalMiB)
	}
	if len(hist.Nodes) != 2 {
		t.Fatalf("nodes = %+v", hist.Nodes)
	}
	cp := hist.Nodes[0]
	if cp.Name != "a-cp" || cp.Cluster != "a" || cp.Role != "control-plane" || cp.CPUs != 2 || cp.MemoryMiB != 4096 {
		t.Errorf("node = %+v", cp)
	}
	if p := cp.Points[0]; p.CPU != 1.5 || p.Mem != 2048 {
		t.Errorf("a-cp point = %+v (want 1.5 cores, 2048 MiB working set)", p)
	}
	if p := hist.Nodes[1].Points[0]; p.CPU != 0.5 || p.Mem != 1024 {
		t.Errorf("a-w1 point = %+v", p)
	}
	if hist.Current == nil || hist.Current.CPU != 25 || cp.Current == nil || cp.Current.CPU != 1.5 {
		t.Errorf("current: host %+v node %+v", hist.Current, cp.Current)
	}

	// クラスタで絞る
	if hist, _ := c.History("1h", "b"); len(hist.Nodes) != 0 {
		t.Errorf("cluster b nodes = %+v", hist.Nodes)
	}
	if _, err := c.History("2d", ""); err != ErrBadRange {
		t.Errorf("bad range err = %v", err)
	}

	// 止めて起動し直したノードは、差を取り直す (起動し直した直後は足さない)
	h.stopNode("a-w1")
	clk.add(40 * time.Second)
	h.stat(1500, 10000)
	c.Sample(ctx)
	if hist, _ := c.History("1h", "a"); hist.Nodes[1].Current != nil || hist.Nodes[0].Current == nil {
		t.Errorf("a-w1 was stopped: current = %+v / %+v", hist.Nodes[0].Current, hist.Nodes[1].Current)
	}
	h.node("a-w1", 100, 1<<30, 0)
	clk.add(10 * time.Second)
	h.stat(1600, 10100)
	c.Sample(ctx)
	hist, _ = c.History("1h", "a")
	if n := len(hist.Nodes[1].Points); n != 1 {
		t.Errorf("a-w1 should not get a point right after the restart, got %d points", n)
	}

}

func TestDownsampleAndRetention(t *testing.T) {
	s := newSeries[NodePoint]()
	start := int64(1_800_000_000) // 10 分の区切り
	// 2 分間、10 秒ごとに CPU = 分の番号 (0, 1)
	for i := int64(0); i < 12; i++ {
		s.add(NodePoint{T: start + i*10, CPU: float64(i / 6), Mem: 100})
	}
	if n := len(s.Tiers[0]); n != 12 {
		t.Fatalf("raw points = %d", n)
	}
	// 最初の 1 分は閉じている。次の 1 分はまだ途中 (window で平均として見える)
	if len(s.Tiers[1]) != 1 || s.Tiers[1][0].CPU != 0 || s.Tiers[1][0].T != start {
		t.Fatalf("minute tier = %+v", s.Tiers[1])
	}
	w := s.window(1, start)
	if len(w) != 2 || w[1].CPU != 1 || w[1].T != start+60 || w[1].Mem != 100 {
		t.Fatalf("minute window = %+v", w)
	}
	if w := s.window(2, start); len(w) != 1 || w[0].CPU != 0.5 || w[0].T != start {
		t.Fatalf("10 minute window = %+v", w)
	}

	// 2 時間後: 10 秒刻みは 1 時間より前を消す。1 分刻みは残る
	s.add(NodePoint{T: start + 2*3600, CPU: 3})
	if len(s.Tiers[0]) != 1 {
		t.Errorf("raw points after 2h = %d", len(s.Tiers[0]))
	}
	if len(s.Tiers[1]) < 2 {
		t.Errorf("minute points after 2h = %+v", s.Tiers[1])
	}
	// 8 日後: すべて消える
	s.prune(start + 8*24*3600)
	if s.newest() != 0 {
		t.Errorf("points left after 8 days: %+v", s)
	}
}

func TestSaveAndLoad(t *testing.T) {
	h := newFakeHost(t)
	clk := newClock()
	file := filepath.Join(t.TempDir(), "metrics", "metrics.json.gz")
	ms := machines(Machine{Name: "a-cp", Cluster: "a", CPUs: 2, MemoryMiB: 2048})
	c := New(Config{ProcRoot: h.proc, CgroupRoot: h.cgroup, Now: clk.now, File: file, Machines: ms})
	ctx := context.Background()
	for i := int64(0); i < 100; i++ {
		h.stat(100*i, 300*i)
		h.node("a-cp", i*5_000_000, 1<<30, 0)
		c.Sample(ctx)
		clk.add(10 * time.Second)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o640 {
		t.Fatalf("saved file: %v %v", fi, err)
	}
	before, _ := c.History("24h", "")

	// 再起動 (1 時間後): 1 分刻みの履歴は残り、10 秒刻みは古くなって消える
	clk.add(time.Hour)
	c2 := New(Config{ProcRoot: h.proc, CgroupRoot: h.cgroup, Now: clk.now, File: file, Machines: ms})
	if err := c2.Load(); err != nil {
		t.Fatal(err)
	}
	after, _ := c2.History("24h", "")
	if len(after.Host) != len(before.Host) || len(after.Nodes) != 1 || len(after.Nodes[0].Points) != len(before.Nodes[0].Points) {
		t.Errorf("history after load: host %d/%d nodes %+v", len(after.Host), len(before.Host), after.Nodes)
	}
	if after.Nodes[0].Cluster != "a" || after.Nodes[0].MemoryMiB != 2048 {
		t.Errorf("node meta after load = %+v", after.Nodes[0])
	}
	if raw, _ := c2.History("1h", ""); len(raw.Host) != 0 {
		t.Errorf("raw points older than 1h survived: %d", len(raw.Host))
	}

	// 8 日後に読み込むと空になる
	clk.add(8 * 24 * time.Hour)
	c3 := New(Config{ProcRoot: h.proc, CgroupRoot: h.cgroup, Now: clk.now, File: file})
	if err := c3.Load(); err != nil {
		t.Fatal(err)
	}
	if hist, _ := c3.History("7d", ""); len(hist.Host) != 0 || len(hist.Nodes) != 0 {
		t.Errorf("history after 8 days = %+v", hist)
	}

	// ファイルが無ければ空で始める
	c4 := New(Config{File: filepath.Join(t.TempDir(), "none.json.gz")})
	if err := c4.Load(); err != nil {
		t.Errorf("load missing file: %v", err)
	}
}

func TestRunSavesOnStop(t *testing.T) {
	h := newFakeHost(t)
	h.stat(1, 1)
	file := filepath.Join(t.TempDir(), "m.json.gz")
	c := New(Config{ProcRoot: h.proc, CgroupRoot: h.cgroup, File: file, Interval: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	cancel()
	<-done
	if _, err := os.Stat(file); err != nil {
		t.Errorf("not saved on stop: %v", err)
	}
}
