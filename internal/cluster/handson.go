package cluster

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/sat0ken/niwakube/internal/distro"
	"github.com/sat0ken/niwakube/internal/distro/kubeadm"
	"github.com/sat0ken/niwakube/internal/store"
)

// ProfileHandson は CloudNative Days のハンズオン (https://github.com/cloudnativedaysjp/cnd-handson) 用のクラスタ。
//
// ハンズオンは kind (kubeadm) で CP 1 台 + ワーカー 2 台を作り、Cilium・Envoy Gateway を入れて、
// ホストのポートを CP の NodePort につなぐ。niwakube では同じものをクラスタの作成と一緒に用意する:
//   - kubeadm、Kubernetes v1.36 (Cilium 1.20 と Envoy Gateway 1.9 が対応する範囲)、ワーカー 2 台
//   - ハンズオンの設定の Cilium と、Envoy Gateway と Gateway handson-gateway (distro/handson.go)
//   - ホストの 80・8080・8443・18080・18443 から CP の NodePort への転送
const ProfileHandson = "cnd-handson"

// ProfileHandsonAmbient はハンズオンの chapter_istio-ambient-mode の 2 つ目のクラスタ。
// ハンズオンは kind の既定 (kindnet と kube-proxy、Cilium 無し) でワーカー 1 台のクラスタを作り、
// ホストの 28080 を Kiali の NodePort 32766 につなぐ。niwakube では kubeadm + flannel (kube-proxy あり) で同じ形にする。
// Kiali の PVC が使う StorageClass standard (kind の既定の名前) も local-path で用意する。
const ProfileHandsonAmbient = "cnd-handson-ambient"

// ハンズオンのターミナルの kubeconfig のコンテキスト名 (資料の kubectl config use-context がそのまま使えるように)
const (
	handsonContext        = "kind-kind"
	handsonAmbientContext = "kind-istio-ambient"
)

type profilePort struct {
	HostPort, NodePort int
	What               string
}

// profileForwards は Profile がつなぐホストのポート (ホスト → CP の NodePort)。
func profileForwards(profile string) []profilePort {
	switch profile {
	case ProfileHandson:
		var out []profilePort
		for _, p := range distro.HandsonNodePorts {
			out = append(out, profilePort{p.HostPort, p.NodePort, p.What})
		}
		return out
	case ProfileHandsonAmbient:
		return []profilePort{{28080, 32766, "Kiali (chapter_istio-ambient-mode)"}}
	}
	return nil
}

// applyProfile は Profile の既定値を入れ、合わない指定を断る。
func applyProfile(req *CreateRequest) error {
	switch req.Profile {
	case "":
		return nil
	case ProfileHandson:
	case ProfileHandsonAmbient:
		return applyAmbientProfile(req)
	default:
		return invalid("unknown profile %q (choose %s or %s)", req.Profile, ProfileHandson, ProfileHandsonAmbient)
	}
	if req.Distro == "" {
		req.Distro = kubeadm.Name
	}
	if req.Distro != kubeadm.Name {
		return invalid("profile %s uses kubeadm (like kind in the hands-on), not %s", ProfileHandson, req.Distro)
	}
	if req.Version == "" {
		req.Version = distro.HandsonKubernetesVersion
	}
	if req.CNI == "" {
		req.CNI = distro.CNICilium
	}
	if req.CNI != distro.CNICilium {
		return invalid("profile %s needs cni: cilium", ProfileHandson)
	}
	if req.Hubble != nil && !*req.Hubble {
		return invalid("profile %s needs hubble", ProfileHandson)
	}
	t := true
	req.Hubble = &t
	return nil
}

func applyAmbientProfile(req *CreateRequest) error {
	if req.Distro == "" {
		req.Distro = kubeadm.Name
	}
	if req.Distro != kubeadm.Name {
		return invalid("profile %s uses kubeadm (like kind in the hands-on), not %s", ProfileHandsonAmbient, req.Distro)
	}
	if req.Version == "" {
		req.Version = distro.HandsonKubernetesVersion
	}
	if req.CNI == "" {
		req.CNI = distro.CNIFlannel
	}
	if req.CNI != distro.CNIFlannel {
		// Istio ambient の章は Cilium の無いクラスタで進める (Cilium と ztunnel の組み合わせを避けている)
		return invalid("profile %s needs cni: flannel (the chapter avoids Cilium)", ProfileHandsonAmbient)
	}
	if req.Workers == nil {
		one := 1
		req.Workers = &one
	}
	return nil
}

// checkProfileForwards は、Profile が使うホストのポートが空いているか確かめる (クラスタを作る前に)。
func (s *Service) checkProfileForwards(ctx context.Context, profile string) error {
	ports := profileForwards(profile)
	if len(ports) == 0 {
		return nil
	}
	fs, err := s.store.ListForwards(ctx, "")
	if err != nil {
		return err
	}
	for _, f := range fs {
		for _, p := range ports {
			if f.Proto == "tcp" && f.HostPort == p.HostPort {
				return fmt.Errorf("host port %d (%s) is already forwarded to cluster %s; delete that forward or cluster first: %w",
					p.HostPort, p.What, f.Cluster, store.ErrExists)
			}
		}
	}
	return nil
}

// addProfileForwards は Profile のポートの転送を作る (ホスト → CP の NodePort)。
func (s *Service) addProfileForwards(ctx context.Context, rec *store.Cluster) error {
	ports := profileForwards(rec.Spec.Profile)
	if len(ports) == 0 {
		return nil
	}
	cp := s.cpNode(rec, 1).IP
	for _, p := range ports {
		f := &store.Forward{Proto: "tcp", HostPort: p.HostPort, Cluster: rec.Name, TargetIP: cp, TargetPort: p.NodePort, CreatedAt: time.Now()}
		if err := s.store.InsertForward(ctx, f); err != nil {
			return err
		}
	}
	if err := s.applyForwards(ctx); err != nil {
		return fmt.Errorf("apply forwards: %w", err)
	}
	s.log.Info("hands-on port forwards added", "cluster", rec.Name, "profile", rec.Spec.Profile, "target", cp)
	return nil
}

// TerminalKubeconfig はターミナルに渡す kubeconfig。ハンズオン用のクラスタでは、資料と同じコンテキスト名
// (kind-kind) にし、chapter_istio-ambient-mode の 2 つ目のクラスタがあれば kind-istio-ambient として足す。
func (s *Service) TerminalKubeconfig(ctx context.Context, name string) ([]byte, error) {
	rec, err := s.store.GetCluster(ctx, name)
	if err != nil {
		return nil, err
	}
	if rec.Spec.Profile != ProfileHandson {
		return s.Kubeconfig(ctx, name)
	}
	e, err := s.kubeconfigEntry(ctx, name, "")
	if err != nil {
		return nil, err
	}
	e.context.Name = handsonContext
	entries := []kubeconfigEntry{e}
	recs, err := s.store.ListClusters(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range recs {
		if r.Spec.Profile != ProfileHandsonAmbient {
			continue
		}
		a, err := s.kubeconfigEntry(ctx, r.Name, "")
		if err != nil {
			return nil, err
		}
		a.context.Name = handsonAmbientContext
		entries = append(entries, a)
		break
	}
	return marshalKubeconfig(entries)
}

// ClusterKey はクラスタを作り直しても別物になるキー (名前と作成時刻)。ハンズオンの進み具合などに使う。
func (s *Service) ClusterKey(ctx context.Context, name string) (string, error) {
	rec, err := s.store.GetCluster(ctx, name)
	if err != nil {
		return "", err
	}
	return homeID(rec), nil
}

// ClusterKeys は今あるクラスタのキーの一覧 (消したクラスタのデータを消すのに使う)。
func (s *Service) ClusterKeys(ctx context.Context) ([]string, error) {
	recs, err := s.store.ListClusters(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(recs))
	for _, r := range recs {
		out = append(out, homeID(r))
	}
	return out, nil
}

// HandsonHostnames は、ハンズオン (chapter_setup) が PC の hosts に書く名前。
var HandsonHostnames = []string{
	"hello-world.example.com", "rollout.example.com", "blue-green.example.com", "app.example.com",
	"prometheus.example.com", "grafana.example.com", "jaeger.example.com", "argocd.example.com",
	"app-argocd.example.com", "app-cicd.example.com", "dev-kustomize-argocd.example.com", "prd-kustomize-argocd.example.com",
	"helm-argocd.example.com", "app-preview-argocd.example.com", "headlamp.example.com", "argocdupdate.example.com",
	"app-rollouts.example.com", "app-preview-rollouts.example.com", "kiali.example.com", "kiali-ambient.example.com",
	"app-cilium.example.com", "hubble-cilium.example.com", "pyroscope.example.com", "troubleshoot.example.com",
	"cnd-web.example.com",
}

// TerminalOptions は Web UI のターミナルに渡す、クラスタごとの設定。
type TerminalOptions struct {
	// HomeID が空でなければ、ターミナルのホームを閉じても残す (ハンズオンは一日かけて同じホームで進めるため)
	HomeID string
	// HostIP と HostNames は、ターミナルの /etc/hosts に足す名前 (ハンズオンの *.example.com をホストの転送に向ける)
	HostIP    netip.Addr
	HostNames []string
}

func homeID(rec *store.Cluster) string { return fmt.Sprintf("%s-%d", rec.Name, rec.CreatedAt.Unix()) }

// gateway はブリッジのホスト側のアドレス。ここ宛ての接続はホストのポートの転送 (DNAT) を通る。
func (s *Service) gateway() netip.Addr {
	if s.cfg.Gateway.IsValid() {
		return s.cfg.Gateway
	}
	return s.hostIP(0, 1)
}

// TerminalOptions はクラスタのターミナルの設定を返す。
func (s *Service) TerminalOptions(ctx context.Context, name string) (TerminalOptions, error) {
	rec, err := s.store.GetCluster(ctx, name)
	if err != nil {
		return TerminalOptions{}, err
	}
	if rec.Spec.Profile != ProfileHandson {
		return TerminalOptions{}, nil
	}
	return TerminalOptions{HomeID: homeID(rec), HostIP: s.gateway(), HostNames: HandsonHostnames}, nil
}

// TerminalHomes は、ターミナルのホームを残すクラスタの HomeID の一覧 (消したクラスタのホームを消すのに使う)。
func (s *Service) TerminalHomes(ctx context.Context) ([]string, error) {
	recs, err := s.store.ListClusters(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range recs {
		if r.Spec.Profile == ProfileHandson {
			out = append(out, homeID(r))
		}
	}
	return out, nil
}
