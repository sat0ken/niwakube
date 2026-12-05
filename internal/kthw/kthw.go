// Package kthw は Kubernetes The Hard Way (kelseyhightower/kubernetes-the-hard-way) の環境を用意する。
//
// 資料が求める 4 台 (jumpbox / server / node-0 / node-1) を Debian 13 の VM で作る。
// niwakube がやるのは、資料の「01 Prerequisites」と「03 Provisioning Compute Resources」の下ごしらえまで:
//
//   - 4 台に root で SSH できる (niwakube の鍵と、jumpbox の root の鍵)
//   - jumpbox の /root/machines.txt (資料の machine database)
//   - ホスト名 (server.kubernetes.local など) と /etc/hosts の 127.0.1.1 の行
//
// Kubernetes そのもの (証明書・etcd・コントロールプレーン・ワーカー) は、資料を見ながら自分で入れる。
// クラスタ (cluster パッケージ) とは別の、単体の VM の集まりとして扱う (Role が "kthw" のマシン)。
package kthw

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/sat0ken/niwakube/internal/backend"
	"github.com/sat0ken/niwakube/internal/machine"
	"github.com/sat0ken/niwakube/internal/nodeexec"
	"github.com/sat0ken/niwakube/internal/store"
)

const (
	// Image は 4 台に使うイメージの論理名。資料は Debian 12 だが、最新の 13 (trixie) を使う
	Image = "debian-13"
	// Role はこの環境のマシンの Role (クラスタには属さない単体の VM として登録する)
	Role = "kthw"
	// Prefix はマシン名の接頭辞 (kthw-jumpbox など)
	Prefix = "kthw-"
	// Domain は資料の FQDN のドメイン
	Domain = "kubernetes.local"
	// RepoURL は資料のリポジトリ
	RepoURL = "https://github.com/kelseyhightower/kubernetes-the-hard-way"
)

var (
	// ErrNotFound は環境がまだ無いときのエラー。
	ErrNotFound = errors.New("kubernetes the hard way environment not found")
	// ErrUnavailable はこのホストでは作れないときのエラー (イメージが無い、コンテナ型のバックエンドなど)。
	ErrUnavailable = errors.New("kubernetes the hard way is not available")
)

// host は資料の 1 台。
type host struct {
	Name      string
	PodSubnet string // ワーカーだけ (資料の machines.txt の 4 列目)
	CPUs      int
	MemoryMiB int
	DiskGiB   int
}

// hosts は資料の 4 台。作る順 (jumpbox は machines.txt に他の 3 台の IP を書くので最後) に並べる。
// 大きさは資料 (1 CPU、jumpbox 512MB / ほか 2GB) より少し余裕を持たせる。
var hosts = []host{
	{Name: "server", CPUs: 2, MemoryMiB: 2048, DiskGiB: 20},
	{Name: "node-0", PodSubnet: "10.200.0.0/24", CPUs: 2, MemoryMiB: 2048, DiskGiB: 20},
	{Name: "node-1", PodSubnet: "10.200.1.0/24", CPUs: 2, MemoryMiB: 2048, DiskGiB: 20},
	{Name: "jumpbox", CPUs: 1, MemoryMiB: 1024, DiskGiB: 10},
}

// displayOrder は画面に出す順 (資料の表と同じ)。
var displayOrder = []string{"jumpbox", "server", "node-0", "node-1"}

func machineName(h string) string { return Prefix + h }

// Config は Service の設定。
type Config struct {
	// Dir は環境の秘密鍵 (jumpbox の root の鍵。niwakubed が 4 台に入るのにも使う) を置くディレクトリ
	Dir string
	// ImageDir はベースイメージのディレクトリ (<ImageDir>/debian-13.raw があるかを見る)。空なら確かめない
	ImageDir string
	// HostKey はミニPC から VM に入る niwakube の鍵のパス (画面に出す ssh のコマンド用)
	HostKey string
}

// Service は Kubernetes The Hard Way の環境 (1 つだけ) を作る・消す・止める。
type Service struct {
	cfg      Config
	machines *machine.Service
	log      *slog.Logger
	mu       sync.Mutex

	// 裏で進む操作 (章ごとのスナップショットを取る・戻す)。op が空でなければ進んでいる
	opMu  sync.Mutex
	op    string
	opErr string
	wg    sync.WaitGroup
}

func New(cfg Config, ms *machine.Service, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{cfg: cfg, machines: ms, log: log}
}

// Host は環境の 1 台。
type Host struct {
	Name      string           `json:"name"`
	FQDN      string           `json:"fqdn"`
	IP        string           `json:"ip"`
	PodSubnet string           `json:"podSubnet,omitempty"`
	Machine   *machine.Machine `json:"machine"`
}

// Env は作った環境。
type Env struct {
	// Phase は running | stopped | degraded (一部だけ動いている・足りない)
	Phase   string `json:"phase"`
	Message string `json:"message,omitempty"`
	Hosts   []Host `json:"hosts"`
	// MachinesTxt は jumpbox の /root/machines.txt と同じもの
	MachinesTxt string `json:"machinesTxt"`
	// SSH はミニPC から jumpbox に root で入るコマンド (niwakube の鍵は root しか読めないので sudo を付ける)
	SSH string `json:"ssh"`
	// Operation は裏で進んでいる操作 (章のスナップショットを取る・戻す)。無ければ空
	Operation string `json:"operation,omitempty"`
	// OperationError は最後の操作が失敗したときのエラー (次の操作を始めると消える)
	OperationError string `json:"operationError,omitempty"`
}

// Status は API で返すもの。Env は環境が無ければ nil。
type Status struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	Image     string `json:"image"`
	RepoURL   string `json:"repoURL"`
	Env       *Env   `json:"env"`
}

// Status は作れるかどうかと、作った環境を返す。
func (s *Service) Status(ctx context.Context) (*Status, error) {
	st := &Status{Image: Image, RepoURL: RepoURL}
	if err := s.available(""); err != nil {
		st.Reason = strings.TrimPrefix(err.Error(), ErrUnavailable.Error()+": ")
	} else {
		st.Available = true
	}
	env, err := s.Get(ctx)
	switch {
	case err == nil:
		st.Env = env
	case !errors.Is(err, ErrNotFound):
		return nil, err
	}
	return st, nil
}

// available は backendName (空なら既定) で作れるかを返す。
func (s *Service) available(backendName string) error {
	_, caps, err := s.machines.ResolveBackend(backendName)
	if err != nil {
		return err
	}
	if caps.Isolation != backend.IsolationVM {
		return fmt.Errorf("%w: Kubernetes The Hard Way は VM のバックエンド (cloud-hypervisor) で動かします (いまは %s)", ErrUnavailable, caps.Isolation)
	}
	if s.cfg.ImageDir != "" {
		p := filepath.Join(s.cfg.ImageDir, Image+".raw")
		if _, err := os.Stat(p); err != nil {
			return fmt.Errorf("%w: Debian 13 のイメージ (%s) がありません。sudo ./scripts/host-setup.sh を実行し直すと取ってきます", ErrUnavailable, p)
		}
	}
	return nil
}

func (s *Service) keyPath() string { return filepath.Join(s.cfg.Dir, "id_ed25519") }

// Key は環境の秘密鍵 (OpenSSH 形式) を返す。4 台の root に入れる。
func (s *Service) Key() (string, error) {
	b, err := os.ReadFile(s.keyPath())
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CreateRequest は環境の作成のリクエスト。
type CreateRequest struct {
	Backend string `json:"backend,omitempty"`
}

// Create は 4 台を作って起動する。途中で失敗したら作ったものを消す。
func (s *Service) Create(ctx context.Context, req CreateRequest) (env *Env, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(req.Backend); err != nil {
		return nil, err
	}
	if err := s.idle(); err != nil {
		return nil, err
	}
	if ms, err := s.list(ctx); err != nil {
		return nil, err
	} else if len(ms) > 0 {
		return nil, fmt.Errorf("kubernetes the hard way: %w", store.ErrExists)
	}

	key, err := nodeexec.NewKey("root@jumpbox")
	if err != nil {
		return nil, err
	}
	pub, err := nodeexec.AuthorizedKey(key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.cfg.Dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(s.keyPath(), []byte(key), 0o600); err != nil {
		return nil, err
	}
	// 前の環境のスナップショットは鍵も IP も違うので使えない
	if err := os.RemoveAll(s.snapshotRoot()); err != nil {
		return nil, err
	}
	rootKeys := append(s.machines.DefaultSSHKeys(), pub)

	var created []string
	defer func() {
		if err == nil {
			return
		}
		for _, name := range created {
			if derr := s.machines.Delete(context.WithoutCancel(ctx), name); derr != nil {
				s.log.Error("kthw rollback failed", "machine", name, "err", derr)
			}
		}
		_ = os.Remove(s.keyPath())
	}()

	ips := map[string]string{}
	for _, h := range hosts {
		files := []map[string]any{
			file("/root/.ssh/authorized_keys", strings.Join(rootKeys, "\n")+"\n", "0600"),
		}
		if h.Name == "jumpbox" {
			files = append(files,
				file("/root/.ssh/id_ed25519", key, "0600"),
				file("/root/.ssh/id_ed25519.pub", pub+"\n", "0644"),
				// 資料のループ (ssh -n root@${IP} ...) が初回の確認で止まらないように、初めてのホストの鍵は受け入れる
				file("/root/.ssh/config", "Host *\n  StrictHostKeyChecking accept-new\n", "0600"),
				file("/root/machines.txt", machinesTxt(ips), "0644"),
			)
		}
		m, err := s.machines.Create(ctx, machine.CreateRequest{
			Name: machineName(h.Name), Backend: req.Backend, Image: Image,
			CPUs: h.CPUs, MemoryMiB: h.MemoryMiB, DiskGiB: h.DiskGiB,
			Role: Role, UserData: userData(h.Name, files),
		})
		if m != nil {
			created = append(created, m.Name)
		}
		if err != nil {
			if errors.Is(err, backend.ErrImageNotFound) {
				return nil, fmt.Errorf("%w: Debian 13 のイメージがありません。sudo ./scripts/host-setup.sh を実行し直すと取ってきます (%v)", ErrUnavailable, err)
			}
			return nil, fmt.Errorf("create %s: %w", h.Name, err)
		}
		ips[h.Name] = m.IP
		s.log.Info("kthw machine created", "host", h.Name, "machine", m.Name, "ip", m.IP)
	}
	return s.get(ctx)
}

func file(path, content, perm string) map[string]any {
	return map[string]any{"path": path, "content": content, "permissions": perm, "owner": "root:root"}
}

// userData は 1 台の cloud-init の追加分。ホスト名は資料の名前にし、/etc/hosts は cloud-init に管理させない
// (資料の手順で行を書き足すので、再起動で消えないように)。
func userData(name string, files []map[string]any) map[string]any {
	fqdn := name + "." + Domain
	hostsFile := "127.0.0.1\tlocalhost\n" +
		"127.0.1.1\t" + fqdn + " " + name + "\n" +
		"\n" +
		"# The following lines are desirable for IPv6 capable hosts\n" +
		"::1     localhost ip6-localhost ip6-loopback\n" +
		"ff02::1 ip6-allnodes\n" +
		"ff02::2 ip6-allrouters\n"
	return map[string]any{
		"hostname":                  name,
		"fqdn":                      fqdn,
		"prefer_fqdn_over_hostname": false,
		"manage_etc_hosts":          false,
		"disable_root":              false,
		"write_files":               append([]map[string]any{file("/etc/hosts", hostsFile, "0644")}, files...),
	}
}

// machinesTxt は資料の machine database (IPV4_ADDRESS FQDN HOSTNAME POD_SUBNET)。jumpbox は入れない。
func machinesTxt(ips map[string]string) string {
	var b strings.Builder
	for _, h := range hosts {
		if h.Name == "jumpbox" {
			continue
		}
		line := []string{ips[h.Name], h.Name + "." + Domain, h.Name}
		if h.PodSubnet != "" {
			line = append(line, h.PodSubnet)
		}
		b.WriteString(strings.Join(line, " ") + "\n")
	}
	return b.String()
}

// list は環境のマシンを返す。
func (s *Service) list(ctx context.Context) ([]*machine.Machine, error) {
	all, err := s.machines.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []*machine.Machine
	for _, m := range all {
		if m.Role == Role && m.Cluster == "" && strings.HasPrefix(m.Name, Prefix) {
			out = append(out, m)
		}
	}
	return out, nil
}

// Get は作った環境を返す。無ければ ErrNotFound。
func (s *Service) Get(ctx context.Context) (*Env, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.get(ctx)
}

func (s *Service) get(ctx context.Context) (*Env, error) {
	ms, err := s.list(ctx)
	if err != nil {
		return nil, err
	}
	if len(ms) == 0 {
		return nil, ErrNotFound
	}
	byName := map[string]*machine.Machine{}
	for _, m := range ms {
		byName[strings.TrimPrefix(m.Name, Prefix)] = m
	}
	env := &Env{}
	ips := map[string]string{}
	running, stopped := 0, 0
	for _, name := range displayOrder {
		m := byName[name]
		h := Host{Name: name, FQDN: name + "." + Domain, PodSubnet: podSubnet(name), Machine: m}
		if m != nil {
			h.IP = m.IP
			ips[name] = m.IP
			switch m.Status.State {
			case backend.StateRunning:
				running++
			case backend.StateStopped:
				stopped++
			}
		}
		env.Hosts = append(env.Hosts, h)
	}
	switch {
	case len(ms) < len(hosts):
		env.Phase, env.Message = "degraded", fmt.Sprintf("%d/%d machines exist", len(ms), len(hosts))
	case running == len(hosts):
		env.Phase = "running"
	case stopped == len(hosts):
		env.Phase = "stopped"
	default:
		env.Phase, env.Message = "degraded", fmt.Sprintf("%d/%d machines running", running, len(hosts))
	}
	env.MachinesTxt = machinesTxt(ips)
	env.Operation, env.OperationError = s.operation()
	if ip := ips["jumpbox"]; ip != "" {
		key := s.cfg.HostKey
		if key == "" {
			key = "/var/lib/niwakube/ssh/id_ed25519"
		}
		env.SSH = "sudo ssh -i " + key + " root@" + ip
	}
	return env, nil
}

func podSubnet(name string) string {
	for _, h := range hosts {
		if h.Name == name {
			return h.PodSubnet
		}
	}
	return ""
}

// Delete は 4 台と鍵と章のスナップショットを消す。
func (s *Service) Delete(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.idle(); err != nil {
		return err
	}
	ms, err := s.list(ctx)
	if err != nil {
		return err
	}
	if len(ms) == 0 {
		return ErrNotFound
	}
	var errs []error
	for _, m := range ms {
		if err := s.machines.Delete(ctx, m.Name); err != nil {
			errs = append(errs, fmt.Errorf("delete %s: %w", m.Name, err))
		}
	}
	if len(errs) == 0 {
		if err := os.Remove(s.keyPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
		if err := os.RemoveAll(s.snapshotRoot()); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Start は 4 台を起動する。
func (s *Service) Start(ctx context.Context) (*Env, error) {
	return s.each(ctx, true, s.startOne)
}

// Stop は 4 台を止める (ゲストに正常終了を依頼する)。
func (s *Service) Stop(ctx context.Context) (*Env, error) {
	return s.each(ctx, true, s.stopOne)
}

func (s *Service) startOne(ctx context.Context, name string) error {
	_, err := s.machines.Start(ctx, name)
	return err
}

func (s *Service) stopOne(ctx context.Context, name string) error {
	_, err := s.machines.Stop(ctx, name, false)
	return err
}

// each は 4 台に fn をまとめて動かす。checkIdle なら、裏で操作が進んでいるときは ErrBusy にする
// (裏の操作そのものからは false で呼ぶ)。
func (s *Service) each(ctx context.Context, checkIdle bool, fn func(ctx context.Context, name string) error) (*Env, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if checkIdle {
		if err := s.idle(); err != nil {
			return nil, err
		}
	}
	ms, err := s.list(ctx)
	if err != nil {
		return nil, err
	}
	if len(ms) == 0 {
		return nil, ErrNotFound
	}
	// 正常終了を待つと 1 台で数十秒かかるので、4 台まとめて動かす
	errs := make([]error, len(ms))
	var wg sync.WaitGroup
	for i, m := range ms {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(ctx, m.Name); err != nil {
				errs[i] = fmt.Errorf("%s: %w", m.Name, err)
			}
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return s.get(ctx)
}

// Access は環境の 4 台に root で入るための鍵と、名前 (jumpbox など) → IP を返す (Web UI のターミナル用)。
func (s *Service) Access(ctx context.Context) (key string, ips map[string]string, err error) {
	env, err := s.Get(ctx)
	if err != nil {
		return "", nil, err
	}
	if key, err = s.Key(); err != nil {
		return "", nil, fmt.Errorf("kthw key: %w", err)
	}
	ips = map[string]string{}
	for _, h := range env.Hosts {
		if h.IP != "" {
			ips[h.Name] = h.IP
		}
	}
	if ips["jumpbox"] == "" {
		return "", nil, fmt.Errorf("jumpbox: %w", ErrNotFound)
	}
	return key, ips, nil
}
