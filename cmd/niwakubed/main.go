// niwakubed は niwakube のデーモン。VM の作成・削除を REST API で受け付ける。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sat0ken/niwakube/internal/api"
	"github.com/sat0ken/niwakube/internal/auth"
	"github.com/sat0ken/niwakube/internal/backend"
	"github.com/sat0ken/niwakube/internal/backend/ch"
	"github.com/sat0ken/niwakube/internal/backend/fake"
	"github.com/sat0ken/niwakube/internal/backend/nspawn"
	"github.com/sat0ken/niwakube/internal/catalog"
	"github.com/sat0ken/niwakube/internal/cluster"
	"github.com/sat0ken/niwakube/internal/distro"
	"github.com/sat0ken/niwakube/internal/distro/k3s"
	"github.com/sat0ken/niwakube/internal/distro/kubeadm"
	"github.com/sat0ken/niwakube/internal/distro/talos"
	"github.com/sat0ken/niwakube/internal/handson"
	"github.com/sat0ken/niwakube/internal/ipam"
	"github.com/sat0ken/niwakube/internal/kthw"
	"github.com/sat0ken/niwakube/internal/kube"
	"github.com/sat0ken/niwakube/internal/machine"
	"github.com/sat0ken/niwakube/internal/metrics"
	"github.com/sat0ken/niwakube/internal/netx"
	"github.com/sat0ken/niwakube/internal/nodeexec"
	"github.com/sat0ken/niwakube/internal/practice"
	"github.com/sat0ken/niwakube/internal/regcache"
	"github.com/sat0ken/niwakube/internal/selfupdate"
	"github.com/sat0ken/niwakube/internal/store"
	"github.com/sat0ken/niwakube/internal/sys"
	"github.com/sat0ken/niwakube/internal/terminal"
	"github.com/sat0ken/niwakube/internal/webui"
)

// version はビルド時に -ldflags "-X main.version=..." で埋め込む。
var version = "dev"

// serveRegistryCache はイメージのキャッシュを addr で待ち受ける。ブリッジがまだ無ければ、できるまで待つ。
func serveRegistryCache(addr string, c *regcache.Cache, log *slog.Logger) {
	srv := &http.Server{Handler: c, ReadHeaderTimeout: 10 * time.Second}
	warned := false
	for {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			if !warned {
				log.Warn("registry cache: cannot listen yet (waiting for the bridge)", "addr", addr, "err", err)
				warned = true
			}
			time.Sleep(10 * time.Second)
			continue
		}
		log.Info("registry cache listening", "addr", addr)
		if err := srv.Serve(ln); err != nil {
			log.Error("registry cache stopped", "err", err)
		}
		return
	}
}

// practiceSnapshots は練習問題が使う、クラスタ 1 つのスナップショットの操作。
type practiceSnapshots struct {
	clusters *cluster.Service
	name     string
}

func (p practiceSnapshots) Has(ctx context.Context, snap string) (bool, error) {
	return p.clusters.HasSnapshot(ctx, p.name, snap)
}

func (p practiceSnapshots) Take(ctx context.Context, snap string) error {
	return p.clusters.SnapshotAndWait(ctx, p.name, snap)
}

func (p practiceSnapshots) Restore(ctx context.Context, snap string) error {
	return p.clusters.RestoreAndWait(ctx, p.name, snap)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "niwakubed:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		showVer     = flag.Bool("version", false, "バージョンを表示して終了する")
		listen      = flag.String("listen", "127.0.0.1:8080", "HTTP の待ち受けアドレス")
		dataDir     = flag.String("data-dir", "/var/lib/niwakube", "データディレクトリ")
		runDir      = flag.String("run-dir", "/run/niwakube", "API socket を置くディレクトリ")
		bridge      = flag.String("bridge", "nkbr0", "VM をつなぐブリッジ")
		subnet      = flag.String("subnet", "172.30.0.0/16", "VM のサブネット")
		gateway     = flag.String("gateway", "172.30.0.1", "VM のデフォルトゲートウェイ (ブリッジのアドレス)")
		pool        = flag.String("pool", "172.30.0.10-172.30.0.254", "単体 VM に払い出すアドレス範囲")
		dns         = flag.String("dns", "1.1.1.1,8.8.8.8", "VM に設定する DNS サーバー (カンマ区切り)")
		chBinary    = flag.String("ch-binary", "/usr/local/bin/cloud-hypervisor", "cloud-hypervisor のパス")
		sshKey      = flag.String("ssh-key", "", "全 VM に入れる公開鍵 (既定: <data-dir>/ssh/id_ed25519.pub)")
		defCNI      = flag.String("default-cni", "cilium", "クラスタの既定の CNI (cilium | flannel)")
		defRT       = flag.String("default-runtime", "runc", "クラスタの既定のコンテナランタイム (runc | crun | youki)")
		defRTs      = flag.String("default-runtimes", "", "クラスタに既定で追加するランタイム (カンマ区切り。例: crun,youki)")
		nfsRoot     = flag.String("nfs-root", "", "NFS で export しているディレクトリ (既定: <data-dir>/nfs。無ければ NFS の StorageClass は作らない)")
		backendName = flag.String("backend", "cloud-hypervisor", "ノードを作るバックエンド (cloud-hypervisor: VM / nspawn: systemd-nspawn のコンテナ)")
		devFake     = flag.Bool("dev-fake-backend", false, "VM を実際には作らない (KVM の無い PC で Web UI を開発するため)")
		regCache    = flag.Bool("registry-cache", true, "コンテナイメージのキャッシュ (ノードの containerd のミラー) を動かす")
		regPort     = flag.Int("registry-cache-port", 5000, "イメージのキャッシュの待ち受けポート (ブリッジのアドレスで待ち受ける)")
		regMaxGiB   = flag.Int("registry-cache-max-gib", 30, "イメージのキャッシュの上限 (GiB)。超えたら使われていない順に消す。0 なら上限なし")
		regMaxAge   = flag.Duration("registry-cache-max-age", 30*24*time.Hour, "これより長く使われていないイメージのキャッシュは消す。0 なら消さない")
		authConfig  = flag.String("auth-config", "/etc/niwakube/auth.json", "ログイン (Google / GitHub) と API トークンの設定。無ければログインなし")
		updRepo     = flag.String("update-repo", "sat0ken/niwakube", "自己更新で最新のリリースを調べる GitHub のリポジトリ (owner/name)")
		updAPI      = flag.String("update-api", "https://api.github.com", "自己更新で使う GitHub の API")
		updUnit     = flag.String("update-unit", "niwakubed.service", "自己更新のあとに再起動する systemd の unit")
		updCheck    = flag.Bool("update-check", true, "GitHub で新しいリリースを定期的に調べる (Web UI から更新できる)")
	)
	flag.Parse()
	if *showVer {
		fmt.Println(version)
		return nil
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if os.Geteuid() != 0 && !*devFake {
		log.Warn("not running as root; creating taps and systemd units will fail")
	}

	cfg := machine.Config{Bridge: *bridge}
	var err error
	if cfg.Subnet, err = netip.ParsePrefix(*subnet); err != nil {
		return fmt.Errorf("-subnet: %w", err)
	}
	if cfg.Gateway, err = netip.ParseAddr(*gateway); err != nil {
		return fmt.Errorf("-gateway: %w", err)
	}
	if cfg.Pool, err = ipam.ParsePool(*pool); err != nil {
		return fmt.Errorf("-pool: %w", err)
	}
	for _, d := range strings.Split(*dns, ",") {
		a, err := netip.ParseAddr(strings.TrimSpace(d))
		if err != nil {
			return fmt.Errorf("-dns: %w", err)
		}
		cfg.DNS = append(cfg.DNS, a)
	}
	keyPath := *sshKey
	if keyPath == "" {
		keyPath = filepath.Join(*dataDir, "ssh", "id_ed25519.pub")
	}
	if b, err := os.ReadFile(keyPath); err == nil {
		cfg.DefaultSSHKeys = []string{strings.TrimSpace(string(b))}
	} else {
		log.Warn("default ssh key not loaded", "path", keyPath, "err", err)
	}

	if err := os.MkdirAll(*dataDir, 0o750); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(*dataDir, "niwakube.db"))
	if err != nil {
		return err
	}
	defer st.Close()

	var be backend.Backend
	switch *backendName {
	case ch.Name:
		be = ch.New(ch.Config{Binary: *chBinary, DataDir: *dataDir, RunDir: *runDir}, sys.ExecRunner{})
	case nspawn.Name:
		// コンテナ型: ホストのカーネルを共有するので、クラスタの既定の CNI は flannel になる
		be = nspawn.New(nspawn.Config{DataDir: *dataDir}, sys.ExecRunner{})
	default:
		return fmt.Errorf("-backend: unknown backend %q (cloud-hypervisor or nspawn)", *backendName)
	}
	if *devFake {
		log.Warn("using the fake backend: VMs are not actually created (for UI development)")
		be = fake.New()
	}
	svc, err := machine.NewService(cfg, st, log, be)
	if err != nil {
		return err
	}
	defaults := cluster.Defaults{CNI: *defCNI, Runtime: store.Runtime{Default: *defRT, Install: splitList(*defRTs)}}
	var fwd cluster.ForwardApplier = netx.Forwarder{Run: sys.ExecRunner{}, Bridge: *bridge, Dir: *runDir}
	if *devFake {
		fwd = nil
	}
	nfs := cluster.NFSConfig{Server: cfg.Gateway, Root: *nfsRoot}
	if nfs.Root == "" {
		nfs.Root = filepath.Join(*dataDir, "nfs")
	}
	if fi, err := os.Stat(nfs.Root); err != nil || !fi.IsDir() {
		log.Warn("NFS is disabled (run host-setup.sh to set up the NFS server)", "root", nfs.Root)
		nfs.Root = ""
	}
	// コンテナイメージのキャッシュ。ブリッジのアドレス (VM とコンテナから見えるが、LAN には出ない) で待ち受ける
	var cache *regcache.Cache
	mirror := ""
	if *regCache && !*devFake {
		cache, err = regcache.New(regcache.Config{Dir: filepath.Join(*dataDir, "registry-cache"), Upstreams: distro.MirroredRegistries, Log: log,
			MaxBytes: int64(*regMaxGiB) << 30, MaxAge: *regMaxAge, MinFreeRatio: 0.1})
		if err != nil {
			return err
		}
		addr := net.JoinHostPort(cfg.Gateway.String(), strconv.Itoa(*regPort))
		mirror = "http://" + addr
		go serveRegistryCache(addr, cache, log)
	}
	clusters, err := cluster.NewService(cluster.Config{Subnet: cfg.Subnet, Defaults: defaults, Forwarder: fwd, NFS: nfs,
		SnapshotDir: filepath.Join(*dataDir, "snapshots"), RegistryMirror: mirror, Gateway: cfg.Gateway},
		st, svc, nil, log, k3s.New(), kubeadm.New(), talos.New())
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Web UI のターミナル。シェルは systemd-run の一時ユーザーとサンドボックスで動かし、
	// VM のディスクや秘密鍵のあるデータディレクトリと API socket のディレクトリは見せない
	term := terminal.New(terminal.Config{
		Dir:     filepath.Join(*runDir, "term"),
		Sandbox: !*devFake,
		Hidden:  []string{*dataDir, *runDir},
	}, log)
	if *devFake {
		log.Warn("terminal runs without the sandbox (dev mode)")
	}
	term.Cleanup(ctx)
	// ハンズオンのクラスタはターミナルのホームを残す。消したクラスタのホームはここで消す
	if homes, err := clusters.TerminalHomes(ctx); err == nil {
		term.PruneHomes(homes)
	}
	// ハンズオンの資料と進み具合。消したクラスタの進み具合はここで消す
	hs := handson.New()
	hs.Progress = &handson.Progress{Dir: filepath.Join(*dataDir, "handson")}
	if keys, err := clusters.ClusterKeys(ctx); err == nil {
		hs.Progress.Prune(keys)
	}
	if cache != nil {
		// 起動時と 1 時間ごとに、使われていないイメージを消す (上限・期限・ディスクの空き)
		go cache.Run(ctx, time.Hour)
	}

	// CKA / CKAD / CKS の練習問題。問題を出すクラスタには admin の kubeconfig でつなぎ、ノードにはクラスタの鍵で SSH する
	drills, err := practice.NewService(func(ctx context.Context, name string) (*practice.Target, error) {
		kc, err := clusters.Kubeconfig(ctx, name)
		if err != nil {
			return nil, err
		}
		kc2, err := kube.New(kc)
		if err != nil {
			return nil, err
		}
		d, ver, err := clusters.DistroOf(ctx, name)
		if err != nil {
			return nil, err
		}
		t := &practice.Target{Kube: kc2, Distro: d, Version: ver, Snapshots: practiceSnapshots{clusters, name}}
		a, err := clusters.NodeAccess(ctx, name)
		switch {
		case err == nil:
			t.Nodes = map[string]string{}
			ips := map[string]string{}
			for _, n := range a.Nodes {
				t.Nodes[n.Alias] = n.Name
				ips[n.Alias] = n.IP
			}
			t.Run = func(ctx context.Context, node, script string) (*nodeexec.Result, error) {
				ctx, cancel := context.WithTimeout(ctx, 20*time.Minute) // アップグレードの模範解答は数分かかる
				defer cancel()
				return nodeexec.Run(ctx, ips[node], a.User, a.Key, script)
			}
		case !errors.Is(err, backend.ErrNotSupported):
			return nil, err
		}
		return t, nil
	})
	if err != nil {
		log.Error("load practice problems", "err", err)
		os.Exit(1)
	}

	// あとから入れるアドオンのカタログ。ホストの helm を、クラスタの admin の kubeconfig で動かす
	helmDir := filepath.Join(*dataDir, "helm")
	if err := os.MkdirAll(helmDir, 0o700); err != nil {
		return fmt.Errorf("helm dir: %w", err)
	}
	addonCatalog := catalog.NewManager(ctx, helmDir, func(ctx context.Context, name string) (*catalog.Target, error) {
		c, err := clusters.Get(ctx, name)
		if err != nil {
			return nil, err
		}
		kc, err := clusters.Kubeconfig(ctx, name)
		if err != nil {
			return nil, err
		}
		k, err := kube.New(kc)
		if err != nil {
			return nil, err
		}
		env := catalog.Env{Distro: c.Distro, CNI: c.CNI, Profile: c.Profile, Ready: c.Status.Phase == "ready"}
		return &catalog.Target{Env: env, Kubeconfig: kc, Kube: k}, nil
	})
	if addonCatalog.Helm == "" {
		log.Info("the addon catalog needs helm on the host (not found)")
	}

	// ホストとノードのリソースの使用量。10 秒ごとに読み、7 日分を data-dir に書き出しておく
	usage := metrics.New(metrics.Config{
		File: filepath.Join(*dataDir, "metrics", "metrics.json.gz"),
		Log:  log,
		Machines: func(ctx context.Context) ([]metrics.Machine, error) {
			ms, err := st.ListMachines(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]metrics.Machine, 0, len(ms))
			for _, m := range ms {
				out = append(out, metrics.Machine{Name: m.Name, Cluster: m.Cluster, Role: m.Role, CPUs: m.CPUs, MemoryMiB: m.MemoryMiB})
			}
			return out, nil
		},
	})
	usageDone := make(chan struct{})
	go func() {
		usage.Run(ctx)
		close(usageDone)
	}()

	// niwakubed の自己更新。GitHub のリリースを 6 時間ごとに調べ、Web UI から置き換えて再起動できる。
	// クラスタの操作中・アドオンを入れている間は、再起動で止まってしまうので更新しない
	var updater *selfupdate.Updater
	if *updCheck {
		updater = selfupdate.New(selfupdate.Config{
			Version: version,
			Repo:    *updRepo,
			APIBase: *updAPI,
			Restart: selfupdate.SystemdRestart(*updUnit),
			Log:     log,
			Busy: func(ctx context.Context) string {
				cs, err := clusters.List(ctx)
				if err != nil {
					return "クラスタの状態を読めません: " + err.Error()
				}
				for _, c := range cs {
					if c.Operation != "" && !strings.HasPrefix(c.Operation, "failed:") {
						return fmt.Sprintf("クラスタ %s を操作中です (%s)", c.Name, c.Operation)
					}
					if c.Status.Phase == "provisioning" && c.DesiredState == "running" {
						return fmt.Sprintf("クラスタ %s を構築中です", c.Name)
					}
				}
				if name := addonCatalog.Busy(); name != "" {
					return fmt.Sprintf("クラスタ %s にアドオンを入れています (外しています)", name)
				}
				return ""
			},
		})
		go updater.Run(ctx)
	}

	// ホスト再起動後などに、起動しているはずの VM を起動し直す
	go func() {
		svc.Reconcile(ctx)
		clusters.Reconcile(ctx)
	}()

	// ログイン。設定ファイルが無ければ今までどおりログインなし (localhost だけで待ち受けるので、ミニPC に入れる人だけが使える)
	var authn *auth.Authenticator
	switch acfg, err := auth.LoadFile(*authConfig); {
	case errors.Is(err, auth.ErrNoConfig):
		log.Info("login is disabled (no auth config)", "path", *authConfig)
	case err != nil:
		return fmt.Errorf("auth config: %w", err)
	default:
		if acfg.Key, err = auth.LoadKey(filepath.Join(*dataDir, "auth", "session.key")); err != nil {
			return fmt.Errorf("auth session key: %w", err)
		}
		acfg.Log = log
		if authn, err = auth.New(acfg); err != nil {
			return err
		}
		var names []string
		for _, p := range acfg.Providers {
			names = append(names, p.Name)
		}
		log.Info("login is enabled", "providers", names, "apiToken", acfg.Token != "")
	}

	// Kubernetes The Hard Way の環境 (Debian 13 の 4 台)。イメージは host-setup.sh が images/debian-13.raw に置く
	kcfg := kthw.Config{Dir: filepath.Join(*dataDir, "kthw"), ImageDir: filepath.Join(*dataDir, "images"),
		HostKey: strings.TrimSuffix(keyPath, ".pub")}
	if *devFake {
		kcfg.ImageDir = ""
	}
	hardway := kthw.New(kcfg, svc, log)

	srv := &http.Server{
		Addr: *listen,
		Handler: api.New(svc, clusters, log, api.Options{
			Version:      version,
			DataDir:      *dataDir,
			LoopbackOnly: api.IsLoopbackListen(*listen),
			UI:           webui.Handler(),
			Terminal:     term,
			Practice:     drills,
			Cache:        cache,
			Handson:      hs,
			Catalog:      addonCatalog,
			Auth:         authn,
			Metrics:      usage,
			Update:       updater,
			KTHW:         hardway,
		}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", *listen, "version", version)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down (VMs keep running)")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := srv.Shutdown(shutdownCtx)
		// 使用量の履歴をファイルに書き出し終わるのを待つ
		select {
		case <-usageDone:
		case <-shutdownCtx.Done():
		}
		return err
	}
	return nil
}

func splitList(s string) []string {
	out := []string{}
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}
