// Package catalog は、できたクラスタにあとから入れるアドオン (Argo CD、kube-prometheus-stack、cert-manager、
// metrics-server、Headlamp、Envoy Gateway、Kyverno、External Secrets Operator、Loki + Alloy、Istio ambient) のカタログ。
// Web UI のボタン 1 つで入れられるようにする。
//
// niwakubed がホストの helm を、クラスタの admin の kubeconfig で動かし、上流の Helm chart を入れる
// (helm upgrade --install --wait)。chart のバージョンは指定せず、そのときの最新を入れる (もう一度押すと最新に上げる)。
// values は niwakube のクラスタで動くように調整したもの (kubelet の自己署名の証明書、LoadBalancer など) だけを渡す。
package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	// ErrNotFound はカタログに無いアドオンのときのエラー。
	ErrNotFound = errors.New("addon not found")
	// ErrUnavailable はこのクラスタには入れられないときのエラー (k3s に組み込み、ハンズオンのクラスタ、クラスタが Ready でない)。
	ErrUnavailable = errors.New("this addon cannot be installed on this cluster")
	// ErrBusy はそのクラスタで、ほかのアドオンを入れている・外しているときのエラー。
	ErrBusy = errors.New("another addon operation is in progress on this cluster")
	// ErrNoHelm はホストに helm が無いときのエラー。
	ErrNoHelm = errors.New("helm is not installed on the host")
)

// Env はアドオンを入れるクラスタの情報。
type Env struct {
	Distro  string // kubeadm | k3s | talos
	CNI     string // cilium | flannel
	Profile string // cnd-handson などのクラスタの用途 (空なら普通のクラスタ)
	Ready   bool   // クラスタが ready か
}

// loadBalancer は type: LoadBalancer の Service に IP が付くか (Cilium の LB IPAM、k3s の ServiceLB)。
func (e Env) loadBalancer() bool { return e.CNI == "cilium" || e.Distro == "k3s" }

// Addon はカタログの 1 つ。
type Addon struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description"`
	Repo        string `json:"repo"`  // Helm chart のリポジトリ (oci:// なら OCI のレジストリ)
	Chart       string `json:"chart"` // chart の名前
	Namespace   string `json:"namespace"`
	Release     string `json:"release"`
	// MemoryMiB は動かすのに要るメモリの目安 (クラスタ全体で)
	MemoryMiB int `json:"memoryMiB"`
	// UI は Web の画面がある Service (入れたあとに LoadBalancer の IP から URL を出す)
	UI *UI `json:"ui,omitempty"`
	// Usage は使い方 (画面の開き方、初期パスワードの取り方など)
	Usage string `json:"usage"`

	values func(Env) string
	// privileged は Namespace を Pod Security の privileged にする (ノードのメトリクスを取る Pod など。Talos は既定で厳しい)
	privileged bool
	// builtin はこのクラスタにもともと入っているときの理由
	builtin func(Env) string
	// crds は、大きくて helm のリリースに収まらない CRD を入れる chart (helm template して server-side apply する)
	crds *crdChart
	// before・after は、このアドオンの chart (Release / Chart) の前とあとに入れる chart (Istio、Loki と Alloy のように
	// chart が複数あるもの)。外すときは逆の順に外す。状態とバージョンは Release / Chart のものを出す
	before, after []part
	// manifests は chart を入れたあとに apply するマニフェスト (Grafana のデータソースなど)。Namespace ごと消える場所に置く
	manifests func(Env) string
	// unsupported はこのクラスタで使えない理由 (CNI の組み合わせなど。使えるなら空)
	unsupported func(Env) string
}

// part はアドオンが入れる、ほかの helm のリリース。
type part struct {
	Release string
	Chart   string
	Repo    string // 空ならアドオンの Repo
	values  func(Env) string
}

// release はアドオンが入れる helm のリリースを、入れる順に返す。
func (a *Addon) releases() []part {
	out := append([]part{}, a.before...)
	out = append(out, part{Release: a.Release, Chart: a.Chart, values: a.values})
	return append(out, a.after...)
}

// crdChart は CRD だけの chart (アドオンと同じリポジトリにある)。
type crdChart struct {
	Chart  string
	Values string
}

// chartArgs は helm に渡す chart の指定 (OCI なら参照、そうでなければ chart の名前と --repo)。
func (a *Addon) chartArgs(chart string) []string { return chartArgs(a.Repo, chart) }

func chartArgs(repo, chart string) []string {
	if strings.HasPrefix(repo, "oci://") {
		return []string{strings.TrimSuffix(repo, "/") + "/" + chart}
	}
	return []string{chart, "--repo", repo}
}

// UI は Web の画面の Service。
type UI struct {
	Service string `json:"service"`
	Port    int    `json:"port"`
	Scheme  string `json:"scheme"` // http | https
	// K3sPort は k3s での Service のポート。k3s の ServiceLB では Traefik が 80・443 番を使っていて、
	// 同じポートの LoadBalancer には IP が付かないので、画面ごとに別のポートにする (values でも同じポートにする)
	K3sPort int `json:"-"`
}

// port はクラスタ e での Service のポート。
func (u *UI) port(e Env) int {
	if e.Distro == "k3s" && u.K3sPort != 0 {
		return u.K3sPort
	}
	return u.Port
}

// Addons はカタログ。
var Addons = []*Addon{
	{
		ID: "metrics-server", Name: "metrics-server", Category: "監視",
		Description: "ノードと Pod の CPU・メモリの使用量を集める。kubectl top と、HorizontalPodAutoscaler が使う",
		Repo:        "https://kubernetes-sigs.github.io/metrics-server/", Chart: "metrics-server",
		Namespace: "kube-system", Release: "metrics-server", MemoryMiB: 100,
		Usage: "kubectl top nodes / kubectl top pods -A で使用量が見られます (入れてから 1 分ほどかかります)。",
		// kubelet のサービング証明書は自己署名 (kubeadm、Talos) なので、確かめない
		values: func(Env) string {
			return "args:\n  - --kubelet-insecure-tls\n  - --kubelet-preferred-address-types=InternalIP\n"
		},
		builtin: func(e Env) string {
			if e.Distro == "k3s" {
				return "k3s には metrics-server が組み込まれています"
			}
			return ""
		},
	},
	{
		ID: "cert-manager", Name: "cert-manager", Category: "セキュリティ",
		Description: "TLS の証明書を発行・更新する。Issuer / Certificate で、自己署名や ACME (Let's Encrypt) の証明書を作れる",
		Repo:        "https://charts.jetstack.io", Chart: "cert-manager",
		Namespace: "cert-manager", Release: "cert-manager", MemoryMiB: 200,
		Usage: "Issuer (自己署名なら spec.selfSigned: {}) を作り、Certificate で証明書を Secret に発行します。" +
			"外しても CRD と、発行した証明書の Secret は残ります。",
		values: func(Env) string { return "crds:\n  enabled: true\n" },
	},
	{
		ID: "argo-cd", Name: "Argo CD", Category: "GitOps",
		Description: "Git のリポジトリにあるマニフェストを、クラスタに同期し続ける (GitOps)。Web の画面で同期の状態が見られる",
		Repo:        "https://argoproj.github.io/argo-helm", Chart: "argo-cd",
		Namespace: "argocd", Release: "argocd", MemoryMiB: 1024,
		UI: &UI{Service: "argocd-server", Port: 80, Scheme: "http", K3sPort: 8080},
		Usage: "ユーザー admin、初期パスワードは kubectl -n argocd get secret argocd-initial-admin-secret -o jsonpath='{.data.password}' | base64 -d で取れます。" +
			"外しても CRD (Application など) は残ります。",
		values: func(e Env) string {
			v := "fullnameOverride: argocd\nconfigs:\n  params:\n    server.insecure: true\n"
			if e.loadBalancer() {
				v += "server:\n  service:\n    type: LoadBalancer\n"
				if e.Distro == "k3s" {
					v += "    servicePortHttp: 8080\n    servicePortHttps: 8443\n"
				}
			}
			return v
		},
	},
	{
		ID: "kube-prometheus-stack", Name: "kube-prometheus-stack", Category: "監視",
		Description: "Prometheus、Alertmanager、Grafana、node-exporter、kube-state-metrics をまとめて入れ、クラスタのダッシュボードを作る",
		Repo:        "https://prometheus-community.github.io/helm-charts", Chart: "kube-prometheus-stack",
		Namespace: "monitoring", Release: "kube-prometheus-stack", MemoryMiB: 2048,
		UI: &UI{Service: "grafana", Port: 80, Scheme: "http", K3sPort: 3000},
		Usage: "Grafana のユーザー admin、パスワードは kubectl -n monitoring get secret grafana -o jsonpath='{.data.admin-password}' | base64 -d で取れます。" +
			"ほかの Namespace の ServiceMonitor / PodMonitor と、Grafana のデータソースの ConfigMap (ラベル grafana_datasource=1) も読みます。メトリクスは 3 日分で、Pod を作り直すと消えます。外しても CRD は残ります。",
		privileged: true,
		// kube-proxy、kube-scheduler、kube-controller-manager、etcd のメトリクスは 127.0.0.1 で待ち受ける (kubeadm) か無い (Cilium) ので取らない
		values: func(e Env) string {
			v := `fullnameOverride: kps
kubeControllerManager:
  enabled: false
kubeScheduler:
  enabled: false
kubeEtcd:
  enabled: false
kubeProxy:
  enabled: false
prometheus:
  prometheusSpec:
    retention: 3d
    serviceMonitorSelectorNilUsesHelmValues: false
    podMonitorSelectorNilUsesHelmValues: false
    ruleSelectorNilUsesHelmValues: false
grafana:
  fullnameOverride: grafana
  # ほかの Namespace のデータソースの ConfigMap (Loki のアドオンが置く) も読む
  sidecar:
    datasources:
      searchNamespace: ALL
`
			if e.loadBalancer() {
				v += "  service:\n    type: LoadBalancer\n"
				if e.Distro == "k3s" {
					v += "    port: 3000\n"
				}
			}
			return v
		},
	},
	{
		ID: "headlamp", Name: "Headlamp", Category: "ダッシュボード",
		Description: "Kubernetes の Web のダッシュボード。リソースの一覧・編集、Pod のログ・シェル、イベントを画面で見られる",
		Repo:        "https://kubernetes-sigs.github.io/headlamp/", Chart: "headlamp",
		Namespace: "headlamp", Release: "headlamp", MemoryMiB: 128,
		UI: &UI{Service: "headlamp", Port: 80, Scheme: "http", K3sPort: 4466},
		Usage: "ログインのトークンは kubectl -n headlamp create token headlamp で作れます。" +
			"この ServiceAccount は cluster-admin なので、トークンの扱いに気をつけてください。",
		values: func(e Env) string {
			v := "fullnameOverride: headlamp\n"
			if e.loadBalancer() {
				v += "service:\n  type: LoadBalancer\n"
				if e.Distro == "k3s" {
					v += "  port: 4466\n"
				}
			}
			return v
		},
	},
	{
		ID: "envoy-gateway", Name: "Envoy Gateway", Category: "ネットワーク",
		Description: "Gateway API (Gateway、HTTPRoute など) の実装。Gateway を作ると Envoy が立ち、外からの HTTP・gRPC・TLS を Service に振り分ける",
		Repo:        "oci://docker.io/envoyproxy", Chart: "gateway-helm",
		Namespace: "envoy-gateway-system", Release: "envoy-gateway", MemoryMiB: 512,
		Usage: "GatewayClass (spec.controllerName: gateway.envoyproxy.io/gatewayclass-controller)、Gateway、HTTPRoute を作ると、" +
			"Gateway ごとに Envoy の Pod と LoadBalancer の Service が envoy-gateway-system にできます。" +
			"IP が付くのは Cilium のクラスタです (k3s は Traefik が 80・443 番を使っているので、ほかのポートで待ち受けます)。" +
			"Gateway API と Envoy Gateway の CRD も入れ、外しても CRD は残ります。",
		// CRD は大きくて helm のリリースの上限 (1 MiB) を超えるので、別の chart を template して入れる
		values: func(Env) string { return "crds:\n  enabled: false\n" },
		crds: &crdChart{Chart: "gateway-crds-helm",
			Values: "crds:\n  gatewayAPI:\n    enabled: true\n    channel: experimental\n  envoyGateway:\n    enabled: true\n"},
	},
	{
		ID: "kyverno", Name: "Kyverno", Category: "セキュリティ",
		Description: "ポリシーエンジン。YAML で書いたポリシーで、リソースを検証 (拒否)・書き換え・生成する (ラベルを必須にする、特権コンテナを禁止するなど)",
		Repo:        "https://kyverno.github.io/kyverno/", Chart: "kyverno",
		Namespace: "kyverno", Release: "kyverno", MemoryMiB: 512,
		Usage: "ValidatingPolicy (CEL で条件を書く) を作ると、リソースの作成・更新を確かめます (validationActions: [Deny] で拒否、[Audit] なら PolicyReport に記録するだけ)。" +
			"v1.20 から、以前の ClusterPolicy (kyverno.io/v1) は新しく作れません。" +
			"外すときは Kyverno の webhook も消すので、外したあとにポリシーで止まることはありません。",
		// 外すときに、Kyverno が作った webhook の設定を消す (残ると、API サーバーへの書き込みが止まる)
		values: func(Env) string { return "webhooksCleanup:\n  enabled: true\n" },
	},
	{
		ID: "external-secrets", Name: "External Secrets Operator", Category: "セキュリティ",
		Description: "外部のシークレットの保管場所 (Vault、AWS Secrets Manager、1Password など) の値を、Kubernetes の Secret に同期する",
		Repo:        "https://charts.external-secrets.io", Chart: "external-secrets",
		Namespace: "external-secrets", Release: "external-secrets", MemoryMiB: 256,
		Usage: "SecretStore (どこから取るか) と ExternalSecret (どの値をどの Secret にするか) を作ると、Secret ができて同期され続けます。" +
			"試すだけなら SecretStore の provider に fake (値をそのまま書く) が使えます。",
		values: func(Env) string { return "installCRDs: true\n" },
	},
	{
		ID: "loki", Name: "Loki + Alloy", Category: "監視",
		Description: "クラスタの全 Pod のログを集めて (Alloy)、ためて検索する (Loki)。kube-prometheus-stack の Grafana から LogQL で見られる",
		Repo:        "https://grafana-community.github.io/helm-charts", Chart: "loki",
		Namespace: "logging", Release: "loki", MemoryMiB: 768,
		Usage: "kube-prometheus-stack の Grafana の Explore で、データソース Loki を選び {namespace=\"default\"} のように検索します" +
			" (データソースは自動で足します。kube-prometheus-stack を前に入れた場合は「最新に上げる」を押してから)。" +
			"ログは 3 日分で、Pod を作り直すと消えます。Loki の API は http://loki.logging.svc:3100 です。",
		// Loki は 1 つの Pod で動かし (Monolithic)、ログはその Pod のディスク (emptyDir) にためる
		values: func(Env) string {
			return `deploymentMode: Monolithic
loki:
  auth_enabled: false
  commonConfig:
    replication_factor: 1
  storage:
    type: filesystem
  schemaConfig:
    configs:
      - from: "2024-04-01"
        store: tsdb
        object_store: filesystem
        schema: v13
        index:
          prefix: loki_index_
          period: 24h
  limits_config:
    retention_period: 72h
  compactor:
    retention_enabled: true
    delete_request_store: filesystem
singleBinary:
  replicas: 1
  persistence:
    enabled: false
write:
  replicas: 0
read:
  replicas: 0
backend:
  replicas: 0
gateway:
  enabled: false
chunksCache:
  enabled: false
resultsCache:
  enabled: false
lokiCanary:
  enabled: false
test:
  enabled: false
`
		},
		// Alloy (Promtail の後継) は 1 つの Pod で、全 Pod のログを API サーバーから読む (ノードの /var/log を
		// マウントしないので、Namespace を privileged にしなくてよい)
		after: []part{{Release: "alloy", Chart: "alloy", Repo: "https://grafana.github.io/helm-charts", values: func(Env) string {
			return `fullnameOverride: alloy
controller:
  type: deployment
  replicas: 1
alloy:
  configMap:
    content: |
      discovery.kubernetes "pods" {
        role = "pod"
      }
      discovery.relabel "pods" {
        targets = discovery.kubernetes.pods.targets
        rule {
          source_labels = ["__meta_kubernetes_namespace"]
          target_label  = "namespace"
        }
        rule {
          source_labels = ["__meta_kubernetes_pod_name"]
          target_label  = "pod"
        }
        rule {
          source_labels = ["__meta_kubernetes_pod_container_name"]
          target_label  = "container"
        }
        rule {
          source_labels = ["__meta_kubernetes_pod_node_name"]
          target_label  = "node"
        }
      }
      loki.source.kubernetes "pods" {
        targets    = discovery.relabel.pods.output
        forward_to = [loki.write.default.receiver]
      }
      loki.write "default" {
        endpoint {
          url = "http://loki:3100/loki/api/v1/push"
        }
      }
`
		}}},
		// kube-prometheus-stack の Grafana の sidecar が読むデータソース
		manifests: func(Env) string {
			return `apiVersion: v1
kind: ConfigMap
metadata:
  name: loki-grafana-datasource
  namespace: logging
  labels:
    grafana_datasource: "1"
    app.kubernetes.io/managed-by: niwakube
data:
  loki.yaml: |
    apiVersion: 1
    datasources:
      - name: Loki
        type: loki
        uid: loki
        access: proxy
        url: http://loki.logging.svc:3100
`
		},
	},
	{
		ID: "istio-ambient", Name: "Istio (ambient)", Category: "ネットワーク",
		Description: "サイドカーの無いサービスメッシュ。ノードごとの ztunnel が Pod の通信を mTLS で暗号化し、waypoint を足すと HTTP のルーティングや認可もできる",
		Repo:        "https://istio-release.storage.googleapis.com/charts", Chart: "istiod",
		Namespace: "istio-system", Release: "istiod", MemoryMiB: 768,
		Usage: "Namespace にラベル istio.io/dataplane-mode=ambient を付けると、その Namespace の Pod の通信が ztunnel を通り、mTLS で暗号化されます (Pod を作り直す必要はありません)。" +
			"HTTP のルーティングや認可 (L7) は、istioctl waypoint apply で waypoint を足します。外すと Istio の CRD も消えます。",
		privileged: true, // istio-cni と ztunnel はノードのネットワークを触る
		unsupported: func(e Env) string {
			switch {
			case e.CNI == "cilium":
				return "Cilium と組み合わせるには Cilium の設定 (cni.exclusive=false など) を変える必要があるので、CNI が flannel のクラスタで使えます"
			case e.Distro == "talos":
				return "Talos のクラスタでは確かめていません (kubeadm、k3s の flannel のクラスタで使えます)"
			}
			return ""
		},
		before: []part{{Release: "istio-base", Chart: "base"}},
		values: func(Env) string {
			return "profile: ambient\npilot:\n  resources:\n    requests:\n      cpu: 100m\n      memory: 256Mi\n"
		},
		after: []part{
			{Release: "istio-cni", Chart: "cni", values: func(e Env) string {
				v := "profile: ambient\n"
				if e.Distro == "k3s" {
					v += "global:\n  platform: k3s\n" // k3s の CNI の設定とプラグインの場所
				}
				return v
			}},
			{Release: "ztunnel", Chart: "ztunnel", values: func(Env) string {
				return "profile: ambient\nresources:\n  requests:\n    cpu: 50m\n    memory: 128Mi\n"
			}},
		},
	},
}

// Get はアドオンを返す。
func Get(id string) (*Addon, error) {
	i := slices.IndexFunc(Addons, func(a *Addon) bool { return a.ID == id })
	if i < 0 {
		return nil, fmt.Errorf("%s: %w", id, ErrNotFound)
	}
	return Addons[i], nil
}

// Values はクラスタ e に渡す values (YAML)。
func (a *Addon) Values(e Env) string {
	if a.values == nil {
		return ""
	}
	return a.values(e)
}

// unavailable はクラスタ e に入れられない理由 (入れられるなら空)。
func (a *Addon) unavailable(e Env) string {
	switch {
	case strings.HasPrefix(e.Profile, "cnd-handson"):
		return "ハンズオンのクラスタには、ハンズオンの手順で入れます"
	case a.builtin != nil && a.builtin(e) != "":
		return a.builtin(e)
	case a.unsupported != nil && a.unsupported(e) != "":
		return a.unsupported(e)
	case !e.Ready:
		return "クラスタが Ready ではありません"
	}
	return ""
}

// Status はクラスタでのアドオンの状態。
type Status struct {
	*Addon
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	// State は "" (入っていない)、installing、uninstalling、installed、failed (Error に理由)
	State      string `json:"state"`
	Version    string `json:"version,omitempty"`    // 入っている chart のバージョン
	AppVersion string `json:"appVersion,omitempty"` // 入っているアプリのバージョン
	Updated    string `json:"updated,omitempty"`
	Error      string `json:"error,omitempty"`
	// URL は Web の画面の URL (LoadBalancer の IP があるとき。ミニPC から開ける)
	URL string `json:"url,omitempty"`
}

// Target はアドオンを入れるクラスタ。
type Target struct {
	Env        Env
	Kubeconfig []byte
	Kube       Kube
}

// Kube はクラスタの Kubernetes の操作 (kube.Client が満たす)。
type Kube interface {
	Apply(ctx context.Context, manifest string) error
	Get(ctx context.Context, apiVersion, kind, ns, name string) (map[string]any, error)
	DeleteNamespace(ctx context.Context, name string) error
	// DeleteWebhooksFor は Namespace の Service を呼ぶ webhook の設定を消し、消したものの名前を返す
	DeleteWebhooksFor(ctx context.Context, ns string) ([]string, error)
}

// Manager はアドオンを入れる・外す。入れる・外すのは時間がかかるので、裏で動かして状態を覚えておく。
type Manager struct {
	// Helm はホストの helm のパス。空なら使えない
	Helm string
	// Dir は helm のキャッシュと設定、一時的な kubeconfig を置くディレクトリ
	Dir string
	// Connect はクラスタ名から入れる相手を作る
	Connect func(ctx context.Context, cluster string) (*Target, error)
	// Timeout は helm の --timeout (既定 15 分)
	Timeout time.Duration

	// run は helm を動かす (テストで差し替える)
	run func(ctx context.Context, kubeconfig string, args ...string) ([]byte, error)

	mu   sync.Mutex
	jobs map[string]*job // クラスタ名 → 進行中か最後に失敗した操作
	base context.Context
}

type job struct {
	addon string
	state string // installing | uninstalling | failed
	err   string
}

// NewManager は Manager を作る。helm が見つからなければ Helm は空 (一覧は出せるが、入れられない)。
// ctx は裏で動かす helm の親 (niwakubed が止まると止める)。
func NewManager(ctx context.Context, dir string, connect func(ctx context.Context, cluster string) (*Target, error)) *Manager {
	m := &Manager{Dir: dir, Connect: connect, base: ctx, jobs: map[string]*job{}}
	if p, err := exec.LookPath("helm"); err == nil {
		m.Helm = p
	} else if _, err := os.Stat("/usr/local/bin/helm"); err == nil {
		m.Helm = "/usr/local/bin/helm" // systemd の PATH に /usr/local/bin が無いとき
	}
	return m
}

// helm は helm を動かし、stdout と stderr をまとめて返す (エラーの理由に使う)。
func (m *Manager) helm(ctx context.Context, kubeconfig string, args ...string) ([]byte, error) {
	out, _, err := m.helmSplit(ctx, kubeconfig, true, args...)
	return out, err
}

// helmStdout は helm を動かし、stdout と stderr を分けて返す (helm template の出力に、
// OCI の chart を取ったときの "Pulled: ..." などの stderr を混ぜない)。
func (m *Manager) helmStdout(ctx context.Context, kubeconfig string, args ...string) (stdout, stderr []byte, err error) {
	return m.helmSplit(ctx, kubeconfig, false, args...)
}

func (m *Manager) helmSplit(ctx context.Context, kubeconfig string, combined bool, args ...string) ([]byte, []byte, error) {
	if m.run != nil {
		out, err := m.run(ctx, kubeconfig, args...)
		return out, nil, err
	}
	if m.Helm == "" {
		return nil, nil, ErrNoHelm
	}
	dir, err := os.MkdirTemp(m.Dir, "kubeconfig-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	kc := filepath.Join(dir, "config")
	if err := os.WriteFile(kc, []byte(kubeconfig), 0o600); err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, m.Helm, append(args, "--kubeconfig", kc)...)
	cmd.Dir = dir
	// root のホームや、ほかの helm の設定を使わない
	cmd.Env = []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=" + dir,
		"HELM_CACHE_HOME=" + filepath.Join(m.Dir, "cache"),
		"HELM_CONFIG_HOME=" + filepath.Join(m.Dir, "config"),
		"HELM_DATA_HOME=" + filepath.Join(m.Dir, "data"),
	}
	for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy", "SSL_CERT_FILE"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	if combined {
		out, err := cmd.CombinedOutput()
		return out, nil, err
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

// release は helm list -o json の 1 行。
type release struct {
	Name       string `json:"name"`
	Namespace  string `json:"namespace"`
	Status     string `json:"status"`
	Chart      string `json:"chart"`
	AppVersion string `json:"app_version"`
	Updated    string `json:"updated"`
}

// List はカタログに、クラスタでの状態を付けて返す。
func (m *Manager) List(ctx context.Context, cluster string) ([]Status, error) {
	t, err := m.Connect(ctx, cluster)
	if err != nil {
		return nil, err
	}
	var rels []release
	if m.Helm != "" || m.run != nil {
		if t.Env.Ready {
			lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			out, err := m.helm(lctx, string(t.Kubeconfig), "list", "--all-namespaces", "-o", "json")
			cancel()
			if err != nil {
				return nil, fmt.Errorf("helm list: %w: %s", err, lastLines(out, 3))
			}
			if err := json.Unmarshal(out, &rels); err != nil {
				return nil, fmt.Errorf("helm list: %w", err)
			}
		}
	}
	m.mu.Lock()
	j := m.jobs[cluster]
	var jc job
	if j != nil {
		jc = *j
	}
	m.mu.Unlock()

	out := make([]Status, 0, len(Addons))
	for _, a := range Addons {
		st := Status{Addon: a}
		st.Reason = a.unavailable(t.Env)
		if st.Reason == "" && m.Helm == "" && m.run == nil {
			st.Reason = "ホストに helm がありません (scripts/host-setup.sh で入ります)"
		}
		st.Available = st.Reason == ""
		for _, r := range rels {
			if r.Name == a.Release && r.Namespace == a.Namespace {
				st.State = "installed"
				st.Version = strings.TrimPrefix(r.Chart, a.Chart+"-")
				st.AppVersion, st.Updated = r.AppVersion, r.Updated
				if r.Status != "deployed" {
					st.State, st.Error = "failed", "helm のリリースの状態が "+r.Status+" です"
				}
			}
		}
		// chart が複数あるものは、ほかのリリースもそろっているか見る
		if st.State == "installed" {
			for _, p := range append(append([]part{}, a.before...), a.after...) {
				if st.State != "installed" {
					break // 最初に見つけたものを出す
				}
				i := slices.IndexFunc(rels, func(r release) bool { return r.Name == p.Release && r.Namespace == a.Namespace })
				switch {
				case i < 0:
					st.State, st.Error = "failed", p.Release+" が入っていません (もう一度入れてください)"
				case rels[i].Status != "deployed":
					st.State, st.Error = "failed", p.Release+" の helm のリリースの状態が "+rels[i].Status+" です"
				}
			}
		}
		if j != nil && jc.addon == a.ID {
			st.State = jc.state
			st.Error = jc.err
		}
		if st.State == "installed" && a.UI != nil {
			st.URL = m.uiURL(ctx, t, a)
		}
		out = append(out, st)
	}
	return out, nil
}

// uiURL は Web の画面の Service に LoadBalancer の IP があれば、その URL を返す。
func (m *Manager) uiURL(ctx context.Context, t *Target, a *Addon) string {
	svc, err := t.Kube.Get(ctx, "v1", "Service", a.Namespace, a.UI.Service)
	if err != nil || svc == nil {
		return ""
	}
	status, _ := svc["status"].(map[string]any)
	lb, _ := status["loadBalancer"].(map[string]any)
	ingress, _ := lb["ingress"].([]any)
	for _, in := range ingress {
		if ip, _ := in.(map[string]any)["ip"].(string); ip != "" {
			u := fmt.Sprintf("%s://%s", a.UI.Scheme, ip)
			if port := a.UI.port(t.Env); !(a.UI.Scheme == "http" && port == 80) && !(a.UI.Scheme == "https" && port == 443) {
				u += fmt.Sprintf(":%d", port)
			}
			return u
		}
	}
	return ""
}

// Busy は、入れている・外しているアドオンがあればそのクラスタの名前を返す (無ければ空)。
func (m *Manager) Busy() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for cluster, j := range m.jobs {
		if j.state != "failed" {
			return cluster
		}
	}
	return ""
}

// start は裏で fn を動かす。そのクラスタで別の操作が動いていれば ErrBusy。
func (m *Manager) start(cluster, addon, state string, fn func(ctx context.Context) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j := m.jobs[cluster]; j != nil && j.state != "failed" {
		return ErrBusy
	}
	m.jobs[cluster] = &job{addon: addon, state: state}
	base := m.base
	if base == nil {
		base = context.Background()
	}
	go func() {
		err := fn(base)
		m.mu.Lock()
		defer m.mu.Unlock()
		if err != nil {
			m.jobs[cluster] = &job{addon: addon, state: "failed", err: err.Error()}
			return
		}
		delete(m.jobs, cluster)
	}()
	return nil
}

func (m *Manager) prepare(ctx context.Context, cluster, id string) (*Addon, *Target, error) {
	a, err := Get(id)
	if err != nil {
		return nil, nil, err
	}
	if m.Helm == "" && m.run == nil {
		return nil, nil, ErrNoHelm
	}
	t, err := m.Connect(ctx, cluster)
	if err != nil {
		return nil, nil, err
	}
	if r := a.unavailable(t.Env); r != "" {
		return nil, nil, fmt.Errorf("%s: %s: %w", id, r, ErrUnavailable)
	}
	return a, t, nil
}

func (m *Manager) timeout() time.Duration {
	if m.Timeout > 0 {
		return m.Timeout
	}
	return 15 * time.Minute
}

// Install はアドオンを入れる (入っていれば最新の chart に上げる)。裏で動かし、すぐに返る。
func (m *Manager) Install(ctx context.Context, cluster, id string) error {
	a, t, err := m.prepare(ctx, cluster, id)
	if err != nil {
		return err
	}
	return m.start(cluster, id, "installing", func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, m.timeout()+5*time.Minute)
		defer cancel()
		if a.Namespace != "kube-system" {
			if err := t.Kube.Apply(ctx, namespaceManifest(a)); err != nil {
				return fmt.Errorf("namespace %s: %w", a.Namespace, err)
			}
		}
		dir, err := os.MkdirTemp(m.Dir, "values-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		if a.crds != nil {
			if err := m.applyCRDs(ctx, t, a, dir); err != nil {
				return err
			}
		}
		for _, r := range a.releases() {
			values := filepath.Join(dir, r.Release+".yaml")
			v := ""
			if r.values != nil {
				v = r.values(t.Env)
			}
			if err := os.WriteFile(values, []byte(v), 0o600); err != nil {
				return err
			}
			repo := r.Repo
			if repo == "" {
				repo = a.Repo
			}
			args := append([]string{"upgrade", "--install", r.Release}, chartArgs(repo, r.Chart)...)
			args = append(args, "--namespace", a.Namespace, "--create-namespace", "--values", values,
				"--wait", "--timeout", m.timeout().String())
			out, err := m.helm(ctx, string(t.Kubeconfig), args...)
			if err != nil {
				return fmt.Errorf("helm upgrade --install %s: %w: %s", r.Release, err, lastLines(out, 5))
			}
		}
		if a.manifests != nil {
			if err := t.Kube.Apply(ctx, a.manifests(t.Env)); err != nil {
				return fmt.Errorf("%s のマニフェスト: %w", a.Name, err)
			}
		}
		return nil
	})
}

// applyCRDs は a.crds の chart を helm template して、CRD を server-side apply する。
func (m *Manager) applyCRDs(ctx context.Context, t *Target, a *Addon, dir string) error {
	values := filepath.Join(dir, "crds-values.yaml")
	if err := os.WriteFile(values, []byte(a.crds.Values), 0o600); err != nil {
		return err
	}
	args := append([]string{"template", a.Release + "-crds"}, a.chartArgs(a.crds.Chart)...)
	out, errOut, err := m.helmStdout(ctx, string(t.Kubeconfig), append(args, "--values", values)...)
	if err != nil {
		return fmt.Errorf("helm template %s: %w: %s", a.crds.Chart, err, lastLines(append(out, errOut...), 5))
	}
	if err := t.Kube.Apply(ctx, string(out)); err != nil {
		return fmt.Errorf("%s の CRD: %w", a.Name, err)
	}
	return nil
}

// Uninstall はアドオンを外す (helm uninstall のあと、kube-system 以外なら、その Namespace を呼ぶ webhook の設定と Namespace も消す)。裏で動かし、すぐに返る。
func (m *Manager) Uninstall(ctx context.Context, cluster, id string) error {
	a, err := Get(id)
	if err != nil {
		return err
	}
	if m.Helm == "" && m.run == nil {
		return ErrNoHelm
	}
	t, err := m.Connect(ctx, cluster)
	if err != nil {
		return err
	}
	return m.start(cluster, id, "uninstalling", func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, m.timeout()+5*time.Minute)
		defer cancel()
		rels := a.releases()
		for i := len(rels) - 1; i >= 0; i-- {
			out, err := m.helm(ctx, string(t.Kubeconfig), "uninstall", rels[i].Release, "--namespace", a.Namespace,
				"--ignore-not-found", "--wait", "--timeout", m.timeout().String())
			if err != nil {
				return fmt.Errorf("helm uninstall %s: %w: %s", rels[i].Release, err, lastLines(out, 5))
			}
		}
		if a.Namespace != "kube-system" {
			// helm の外でアドオンが作った webhook の設定 (Kyverno の cleanup-controller のものなど) は残り、
			// もう無い Service を呼び続けるので消す
			if _, err := t.Kube.DeleteWebhooksFor(ctx, a.Namespace); err != nil {
				return fmt.Errorf("webhooks for %s: %w", a.Namespace, err)
			}
			if err := t.Kube.DeleteNamespace(ctx, a.Namespace); err != nil {
				return fmt.Errorf("delete namespace %s: %w", a.Namespace, err)
			}
		}
		return nil
	})
}

// Forget はクラスタの覚えている操作を消す (クラスタを消したとき)。
func (m *Manager) Forget(cluster string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j := m.jobs[cluster]; j != nil && j.state == "failed" {
		delete(m.jobs, cluster)
	}
}

func namespaceManifest(a *Addon) string {
	labels := "    app.kubernetes.io/managed-by: niwakube\n"
	if a.privileged {
		labels += "    pod-security.kubernetes.io/enforce: privileged\n"
	}
	return fmt.Sprintf("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: %s\n  labels:\n%s", a.Namespace, labels)
}

// lastLines は helm の出力の最後の n 行 (エラーの理由)。
func lastLines(out []byte, n int) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " / ")
}
