package catalog

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

type fakeKube struct {
	mu      sync.Mutex
	applied []string
	deleted []string
	objs    map[string]map[string]any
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
		}
	}
	argo, _ := Get("argo-cd")
	if !strings.Contains(argo.Values(Env{CNI: "cilium"}), "LoadBalancer") || strings.Contains(argo.Values(Env{Distro: "kubeadm", CNI: "flannel"}), "LoadBalancer") {
		t.Error("the Argo CD UI must be a LoadBalancer only where the cluster gives it an IP")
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
	if s := by["argo-cd"]; s.State != "installed" || s.Version != "9.1.0" || s.URL != "http://172.30.1.100" {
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
