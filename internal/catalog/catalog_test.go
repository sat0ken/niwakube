package catalog

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

type fakeKube struct {
	mu       sync.Mutex
	applied  []string
	deleted  []string
	webhooks []string // DeleteWebhooksFor の Namespace
	objs     map[string]map[string]any
}

func (f *fakeKube) Apply(_ context.Context, m string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applied = append(f.applied, m)
	return nil
}

func (f *fakeKube) Get(_ context.Context, _, kind, ns, name string) (map[string]any, error) {
	return f.objs[kind+"/"+ns+"/"+name], nil
}

func (f *fakeKube) DeleteWebhooksFor(_ context.Context, ns string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.webhooks = append(f.webhooks, ns)
	return nil, nil
}

func (f *fakeKube) DeleteNamespace(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, name)
	return nil
}

type fakeHelm struct {
	mu    sync.Mutex
	calls [][]string
	list  string
	fail  error
	block chan struct{}
}

func (h *fakeHelm) run(_ context.Context, kc string, args ...string) ([]byte, error) {
	if kc != "kubeconfig" {
		return nil, errors.New("wrong kubeconfig")
	}
	if args[0] == "list" {
		return []byte(h.list), nil
	}
	if h.block != nil {
		<-h.block
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, args)
	if h.fail != nil {
		return []byte("line1\nError: something broke"), h.fail
	}
	return []byte("ok"), nil
}

func newManager(env Env, h *fakeHelm, k *fakeKube) *Manager {
	m := NewManager(context.Background(), "", func(context.Context, string) (*Target, error) {
		return &Target{Env: env, Kubeconfig: []byte("kubeconfig"), Kube: k}, nil
	})
	m.run = h.run
	return m
}

func wait(t *testing.T, m *Manager, cluster string) {
	t.Helper()
	for i := 0; i < 200; i++ {
		m.mu.Lock()
		j := m.jobs[cluster]
		m.mu.Unlock()
		if j == nil || j.state == "failed" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job did not finish")
}

func TestCatalogValues(t *testing.T) {
	for _, env := range []Env{{Distro: "kubeadm", CNI: "cilium"}, {Distro: "kubeadm", CNI: "flannel"}, {Distro: "k3s", CNI: "flannel"}, {Distro: "talos", CNI: "cilium"}} {
		for _, a := range Addons {
			var v map[string]any
			if err := yaml.UnmarshalStrict([]byte(a.Values(env)), &v); err != nil {
				t.Errorf("%s %+v: values are not valid YAML: %v\n%s", a.ID, env, err, a.Values(env))
			}
			if a.ID == "" || a.Repo == "" || a.Chart == "" || a.Namespace == "" || a.Release == "" || a.Usage == "" {
				t.Errorf("%s: missing fields", a.ID)
			}
			// chart が複数あるもの: ほかのリリースの values と、あとで apply するマニフェストも YAML として正しい
			for _, r := range a.releases() {
				if r.values == nil {
					continue
				}
				var v map[string]any
				if err := yaml.UnmarshalStrict([]byte(r.values(env)), &v); err != nil {
					t.Errorf("%s/%s %+v: values are not valid YAML: %v", a.ID, r.Release, env, err)
				}
			}
			if a.manifests != nil {
				var v map[string]any
				if err := yaml.UnmarshalStrict([]byte(a.manifests(env)), &v); err != nil || v["kind"] == nil {
					t.Errorf("%s: manifests: %v", a.ID, err)
				}
			}
		}
	}
	for _, id := range []string{"argo-cd", "headlamp"} {
		a, _ := Get(id)
		if !strings.Contains(a.Values(Env{CNI: "cilium"}), "LoadBalancer") || strings.Contains(a.Values(Env{Distro: "kubeadm", CNI: "flannel"}), "LoadBalancer") {
			t.Errorf("the %s UI must be a LoadBalancer only where the cluster gives it an IP", id)
		}
	}
	// k3s では、画面の Service を Traefik (80・443) と重ならない、画面ごとに違うポートにする
	ports := map[int]string{}
	for _, a := range Addons {
		if a.UI == nil {
			continue
		}
		p := a.UI.port(Env{Distro: "k3s"})
		if p == 80 || p == 443 || ports[p] != "" {
			t.Errorf("%s: port %d on k3s conflicts (%s)", a.ID, p, ports[p])
		}
		ports[p] = a.ID
		if !strings.Contains(a.Values(Env{Distro: "k3s", CNI: "flannel"}), fmt.Sprint(p)) {
			t.Errorf("%s: the k3s values do not set the port %d", a.ID, p)
		}
		if a.UI.port(Env{Distro: "kubeadm"}) != a.UI.Port {
			t.Errorf("%s: port on kubeadm", a.ID)
		}
	}
	eg, _ := Get("envoy-gateway")
	var crds map[string]any
	if err := yaml.UnmarshalStrict([]byte(eg.crds.Values), &crds); err != nil {
		t.Errorf("envoy-gateway CRD values: %v", err)
	}
	if _, err := Get("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown addon: %v", err)
	}
}

func TestListStatus(t *testing.T) {
	h := &fakeHelm{list: `[{"name":"cert-manager","namespace":"cert-manager","status":"deployed","chart":"cert-manager-v1.19.1","app_version":"v1.19.1","updated":"2026-12-01"},
		{"name":"argocd","namespace":"argocd","status":"deployed","chart":"argo-cd-9.1.0","app_version":"v3.2.0"},
		{"name":"other","namespace":"default","status":"deployed","chart":"x-1"}]`}
	k := &fakeKube{objs: map[string]map[string]any{
		"Service/argocd/argocd-server": {"status": map[string]any{"loadBalancer": map[string]any{"ingress": []any{map[string]any{"ip": "172.30.1.100"}}}}},
	}}
	m := newManager(Env{Distro: "k3s", CNI: "cilium", Ready: true}, h, k)
	sts, err := m.List(context.Background(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Status{}
	for _, s := range sts {
		by[s.ID] = s
	}
	if s := by["cert-manager"]; s.State != "installed" || s.Version != "v1.19.1" || !s.Available {
		t.Errorf("cert-manager: %+v", s)
	}
	if s := by["argo-cd"]; s.State != "installed" || s.Version != "9.1.0" || s.URL != "http://172.30.1.100:8080" { // k3s では Traefik と重ならないポート
		t.Errorf("argo-cd: %+v", s)
	}
	if s := by["metrics-server"]; s.Available || !strings.Contains(s.Reason, "k3s") || s.State != "" {
		t.Errorf("metrics-server on k3s: %+v", s)
	}
	if s := by["kube-prometheus-stack"]; s.State != "" || !s.Available {
		t.Errorf("kube-prometheus-stack: %+v", s)
	}

	m = newManager(Env{Distro: "kubeadm", CNI: "cilium", Profile: "cnd-handson", Ready: true}, h, k)
	sts, _ = m.List(context.Background(), "demo")
	for _, s := range sts {
		if s.Available {
			t.Errorf("%s must not be available on a hands-on cluster", s.ID)
		}
	}
	if err := m.Install(context.Background(), "demo", "cert-manager"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("install on hands-on cluster: %v", err)
	}
}

func TestInstallAndUninstall(t *testing.T) {
	ctx := context.Background()
	h := &fakeHelm{list: "[]", block: make(chan struct{})}
	k := &fakeKube{}
	m := newManager(Env{Distro: "talos", CNI: "cilium", Ready: true}, h, k)
	if err := m.Install(ctx, "demo", "kube-prometheus-stack"); err != nil {
		t.Fatal(err)
	}
	// 動いている間は、同じクラスタのほかの操作は待たせる
	if err := m.Install(ctx, "demo", "cert-manager"); !errors.Is(err, ErrBusy) {
		t.Errorf("second install: %v", err)
	}
	sts, _ := m.List(ctx, "demo")
	for _, s := range sts {
		if s.ID == "kube-prometheus-stack" && s.State != "installing" {
			t.Errorf("state: %+v", s)
		}
	}
	close(h.block)
	wait(t, m, "demo")
	if len(h.calls) != 1 {
		t.Fatalf("helm calls: %v", h.calls)
	}
	args := strings.Join(h.calls[0], " ")
	for _, want := range []string{"upgrade --install kube-prometheus-stack kube-prometheus-stack", "--repo https://prometheus-community.github.io/helm-charts", "--namespace monitoring", "--wait"} {
		if !strings.Contains(args, want) {
			t.Errorf("helm args %q lack %q", args, want)
		}
	}
	if len(k.applied) != 1 || !strings.Contains(k.applied[0], "pod-security.kubernetes.io/enforce: privileged") {
		t.Errorf("namespace: %v", k.applied)
	}

	// metrics-server は kube-system に入れるので、Namespace は作らず、外しても消さない
	if err := m.Install(ctx, "demo", "metrics-server"); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "demo")
	if len(k.applied) != 1 {
		t.Errorf("kube-system must not be applied: %v", k.applied)
	}
	if err := m.Uninstall(ctx, "demo", "metrics-server"); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "demo")
	if err := m.Uninstall(ctx, "demo", "argo-cd"); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "demo")
	if strings.Join(k.deleted, ",") != "argocd" {
		t.Errorf("deleted namespaces: %v", k.deleted)
	}
	// 残った webhook の設定を片付けるのも、kube-system 以外だけ
	if strings.Join(k.webhooks, ",") != "argocd" {
		t.Errorf("webhook cleanup: %v", k.webhooks)
	}

	// 失敗したら理由を覚えておき、次の操作はできる
	h.fail = errors.New("exit status 1")
	if err := m.Install(ctx, "demo", "cert-manager"); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "demo")
	sts, _ = m.List(ctx, "demo")
	for _, s := range sts {
		if s.ID == "cert-manager" && (s.State != "failed" || !strings.Contains(s.Error, "something broke")) {
			t.Errorf("failed state: %+v", s)
		}
	}
	h.fail = nil
	if err := m.Install(ctx, "demo", "cert-manager"); err != nil {
		t.Errorf("retry after failure: %v", err)
	}
	wait(t, m, "demo")
}

// OCI の chart は --repo を付けずに参照で渡し、大きな CRD は helm template して先に apply する
func TestInstallOCIWithCRDs(t *testing.T) {
	ctx := context.Background()
	h := &fakeHelm{list: "[]"}
	k := &fakeKube{}
	m := newManager(Env{Distro: "kubeadm", CNI: "cilium", Ready: true}, h, k)
	if err := m.Install(ctx, "demo", "envoy-gateway"); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "demo")
	if len(h.calls) != 2 {
		t.Fatalf("helm calls: %v", h.calls)
	}
	tmpl, up := strings.Join(h.calls[0], " "), strings.Join(h.calls[1], " ")
	if !strings.HasPrefix(tmpl, "template envoy-gateway-crds oci://docker.io/envoyproxy/gateway-crds-helm --values ") {
		t.Errorf("template args: %s", tmpl)
	}
	if !strings.HasPrefix(up, "upgrade --install envoy-gateway oci://docker.io/envoyproxy/gateway-helm --namespace envoy-gateway-system ") {
		t.Errorf("upgrade args: %s", up)
	}
	if strings.Contains(tmpl+up, "--repo") {
		t.Error("an OCI chart must not be given --repo")
	}
	// Namespace、helm template の出力 (fakeHelm は "ok" を返す) の順に apply する
	if len(k.applied) != 2 || !strings.Contains(k.applied[0], "kind: Namespace") || k.applied[1] != "ok" {
		t.Errorf("applied: %q", k.applied)
	}

	// CRD を入れられなければ、helm upgrade はしない
	h2 := &fakeHelm{list: "[]", fail: errors.New("exit status 1")}
	m = newManager(Env{Distro: "kubeadm", CNI: "cilium", Ready: true}, h2, &fakeKube{})
	if err := m.Install(ctx, "demo", "envoy-gateway"); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "demo")
	if len(h2.calls) != 1 {
		t.Errorf("helm calls after a failed template: %v", h2.calls)
	}
	sts, _ := m.List(ctx, "demo")
	for _, s := range sts {
		if s.ID == "envoy-gateway" && (s.State != "failed" || !strings.Contains(s.Error, "helm template gateway-crds-helm")) {
			t.Errorf("state: %+v", s)
		}
	}
}

// chart が複数あるもの (Istio) は順に入れ、逆の順に外す。どれかが欠けていれば failed と出す
func TestMultiReleaseAddon(t *testing.T) {
	ctx := context.Background()
	h := &fakeHelm{list: "[]"}
	k := &fakeKube{}
	m := newManager(Env{Distro: "k3s", CNI: "flannel", Ready: true}, h, k)
	if err := m.Install(ctx, "demo", "istio-ambient"); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "demo")
	var order []string
	for _, c := range h.calls {
		order = append(order, c[0]+" "+c[2])
		if c[0] == "upgrade" && strings.Contains(strings.Join(c, " "), "--repo") && !strings.Contains(strings.Join(c, " "), "--repo https://istio-release.storage.googleapis.com/charts") {
			t.Errorf("repo: %v", c)
		}
	}
	if strings.Join(order, ",") != "upgrade istio-base,upgrade istiod,upgrade istio-cni,upgrade ztunnel" {
		t.Errorf("install order: %v", order)
	}
	h.calls = nil
	if err := m.Uninstall(ctx, "demo", "istio-ambient"); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "demo")
	order = nil
	for _, c := range h.calls {
		order = append(order, c[0]+" "+c[1])
	}
	if strings.Join(order, ",") != "uninstall ztunnel,uninstall istio-cni,uninstall istiod,uninstall istio-base" {
		t.Errorf("uninstall order: %v", order)
	}

	// Loki はあとから入れる Alloy に別のリポジトリを使い、最後に Grafana のデータソースを apply する
	h.calls, k.applied = nil, nil
	if err := m.Install(ctx, "demo", "loki"); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "demo")
	if len(h.calls) != 2 || !strings.Contains(strings.Join(h.calls[1], " "), "upgrade --install alloy alloy --repo https://grafana.github.io/helm-charts --namespace logging") {
		t.Errorf("loki calls: %v", h.calls)
	}
	if len(k.applied) != 2 || !strings.Contains(k.applied[1], "grafana_datasource") {
		t.Errorf("loki applied: %v", k.applied)
	}

	h.list = `[{"name":"istiod","namespace":"istio-system","status":"deployed","chart":"istiod-1.30.9"},
		{"name":"istio-base","namespace":"istio-system","status":"deployed","chart":"base-1.30.9"},
		{"name":"istio-cni","namespace":"istio-system","status":"failed","chart":"cni-1.30.9"},
		{"name":"loki","namespace":"logging","status":"deployed","chart":"loki-21.6.5"}]`
	sts, _ := m.List(ctx, "demo")
	for _, s := range sts {
		switch s.ID {
		case "istio-ambient":
			if s.State != "failed" || s.Version != "1.30.9" || !strings.Contains(s.Error, "istio-cni") {
				t.Errorf("istio: %+v", s)
			}
		case "loki":
			if s.State != "failed" || !strings.Contains(s.Error, "alloy が入っていません") {
				t.Errorf("loki: %+v", s)
			}
		}
	}
}

// Istio ambient は flannel の kubeadm・k3s だけで使える
func TestUnsupported(t *testing.T) {
	a, _ := Get("istio-ambient")
	for _, c := range []struct {
		env Env
		ok  bool
	}{
		{Env{Distro: "kubeadm", CNI: "flannel", Ready: true}, true},
		{Env{Distro: "k3s", CNI: "flannel", Ready: true}, true},
		{Env{Distro: "kubeadm", CNI: "cilium", Ready: true}, false},
		{Env{Distro: "talos", CNI: "flannel", Ready: true}, false},
	} {
		if got := a.unavailable(c.env) == ""; got != c.ok {
			t.Errorf("%+v: available = %v (%s)", c.env, got, a.unavailable(c.env))
		}
	}
	if !strings.Contains(a.releases()[2].values(Env{Distro: "k3s"}), "platform: k3s") || strings.Contains(a.releases()[2].values(Env{Distro: "kubeadm"}), "platform") {
		t.Error("istio-cni must set global.platform=k3s only on k3s")
	}
}

func TestNoHelm(t *testing.T) {
	m := NewManager(context.Background(), "", func(context.Context, string) (*Target, error) {
		return &Target{Env: Env{Distro: "kubeadm", CNI: "cilium", Ready: true}, Kube: &fakeKube{}}, nil
	})
	m.Helm = ""
	if err := m.Install(context.Background(), "demo", "cert-manager"); !errors.Is(err, ErrNoHelm) {
		t.Errorf("install without helm: %v", err)
	}
	sts, err := m.List(context.Background(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if sts[0].Available || !strings.Contains(sts[0].Reason, "helm") {
		t.Errorf("status without helm: %+v", sts[0])
	}
}

// helm template の出力には、OCI の chart を取ったときの stderr ("Pulled: ...") を混ぜない
func TestHelmStdoutSplitsStderr(t *testing.T) {
	dir := t.TempDir()
	helm := filepath.Join(dir, "helm")
	script := "#!/bin/sh\necho 'Pulled: docker.io/envoyproxy/gateway-crds-helm:v1.9.1' >&2\necho 'Digest: sha256:00' >&2\necho 'kind: CustomResourceDefinition'\n"
	if err := os.WriteFile(helm, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	m := &Manager{Helm: helm, Dir: dir}
	out, errOut, err := m.helmStdout(context.Background(), "kubeconfig", "template", "x")
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "kind: CustomResourceDefinition\n" || !strings.Contains(string(errOut), "Pulled:") {
		t.Errorf("stdout %q stderr %q", out, errOut)
	}
	if out, _ := m.helm(context.Background(), "kubeconfig", "upgrade"); !strings.Contains(string(out), "Pulled:") || !strings.Contains(string(out), "kind:") {
		t.Errorf("combined output: %q", out)
	}
}
