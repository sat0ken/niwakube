package kthw

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/sat0ken/niwakube/internal/backend"
	"github.com/sat0ken/niwakube/internal/backend/fake"
	"github.com/sat0ken/niwakube/internal/ipam"
	"github.com/sat0ken/niwakube/internal/machine"
	"github.com/sat0ken/niwakube/internal/nodeexec"
	"github.com/sat0ken/niwakube/internal/store"
)

func newTest(t *testing.T, poolEnd string) (*Service, *machine.Service, *fake.Backend, Config) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fb := fake.New()
	ms, err := machine.NewService(machine.Config{
		Bridge:         "nkbr0",
		Subnet:         netip.MustParsePrefix("172.30.0.0/16"),
		Gateway:        netip.MustParseAddr("172.30.0.1"),
		Pool:           ipam.Pool{Start: netip.MustParseAddr("172.30.0.10"), End: netip.MustParseAddr(poolEnd)},
		DNS:            []netip.Addr{netip.MustParseAddr("1.1.1.1")},
		DefaultSSHKeys: []string{"ssh-ed25519 HOSTKEY niwakube"},
	}, st, nil, fb)
	if err != nil {
		t.Fatal(err)
	}
	imgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(imgDir, Image+".raw"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Dir: filepath.Join(t.TempDir(), "kthw"), ImageDir: imgDir}
	return New(cfg, ms, nil), ms, fb, cfg
}

type cloudConfig struct {
	Hostname       string `yaml:"hostname"`
	FQDN           string `yaml:"fqdn"`
	ManageEtcHosts bool   `yaml:"manage_etc_hosts"`
	DisableRoot    bool   `yaml:"disable_root"`
	WriteFiles     []struct {
		Path        string `yaml:"path"`
		Content     string `yaml:"content"`
		Permissions string `yaml:"permissions"`
	} `yaml:"write_files"`
}

func (c *cloudConfig) file(path string) (string, bool) {
	for _, f := range c.WriteFiles {
		if f.Path == path {
			return f.Content, true
		}
	}
	return "", false
}

func parseUserData(t *testing.T, fb *fake.Backend, name string) *cloudConfig {
	t.Helper()
	spec, ok := fb.Spec(name)
	if !ok {
		t.Fatalf("%s was not created", name)
	}
	if spec.Image != Image {
		t.Errorf("%s: image %q", name, spec.Image)
	}
	var c cloudConfig
	if err := yaml.Unmarshal(spec.Seed.UserData, &c); err != nil {
		t.Fatalf("%s: %v\n%s", name, err, spec.Seed.UserData)
	}
	return &c
}

func TestCreate(t *testing.T) {
	ctx := context.Background()
	s, _, fb, _ := newTest(t, "172.30.0.20")

	st, err := s.Status(ctx)
	if err != nil || !st.Available || st.Env != nil {
		t.Fatalf("status before create: %+v, %v", st, err)
	}
	env, err := s.Create(ctx, CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if env.Phase != "running" || len(env.Hosts) != 4 || env.Hosts[0].Name != "jumpbox" {
		t.Fatalf("unexpected env: %+v", env)
	}
	ips := map[string]string{}
	for _, h := range env.Hosts {
		ips[h.Name] = h.IP
		if h.Machine == nil || h.Machine.Name != "kthw-"+h.Name || h.Machine.Role != Role || h.Machine.Cluster != "" {
			t.Errorf("%s: unexpected machine %+v", h.Name, h.Machine)
		}
	}
	want := ips["server"] + " server.kubernetes.local server\n" +
		ips["node-0"] + " node-0.kubernetes.local node-0 10.200.0.0/24\n" +
		ips["node-1"] + " node-1.kubernetes.local node-1 10.200.1.0/24\n"
	if env.MachinesTxt != want {
		t.Errorf("machines.txt:\n%s\nwant:\n%s", env.MachinesTxt, want)
	}
	if env.SSH != "sudo ssh -i /var/lib/niwakube/ssh/id_ed25519 root@"+ips["jumpbox"] {
		t.Errorf("ssh: %q", env.SSH)
	}

	key, err := s.Key()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := nodeexec.AuthorizedKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"jumpbox", "server", "node-0", "node-1"} {
		c := parseUserData(t, fb, "kthw-"+name)
		if c.Hostname != name || c.FQDN != name+".kubernetes.local" || c.ManageEtcHosts || c.DisableRoot {
			t.Errorf("%s: unexpected cloud-config %+v", name, c)
		}
		hosts, _ := c.file("/etc/hosts")
		if !strings.Contains(hosts, "127.0.1.1\t"+name+".kubernetes.local "+name+"\n") {
			t.Errorf("%s: /etc/hosts:\n%s", name, hosts)
		}
		ak, _ := c.file("/root/.ssh/authorized_keys")
		if !strings.Contains(ak, "HOSTKEY") || !strings.Contains(ak, pub) {
			t.Errorf("%s: authorized_keys:\n%s", name, ak)
		}
		_, hasKey := c.file("/root/.ssh/id_ed25519")
		mt, hasMT := c.file("/root/machines.txt")
		if name == "jumpbox" {
			if !hasKey || !hasMT || mt != want {
				t.Errorf("jumpbox: key %v, machines.txt %q", hasKey, mt)
			}
		} else if hasKey || hasMT {
			t.Errorf("%s: jumpbox files leaked (key %v, machines.txt %v)", name, hasKey, hasMT)
		}
	}

	if _, err := s.Create(ctx, CreateRequest{}); !errors.Is(err, store.ErrExists) {
		t.Errorf("second create: %v", err)
	}

	if env, err = s.Stop(ctx); err != nil || env.Phase != "stopped" {
		t.Fatalf("stop: %+v, %v", env, err)
	}
	if env, err = s.Start(ctx); err != nil || env.Phase != "running" {
		t.Fatalf("start: %+v, %v", env, err)
	}

	if err := s.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx); !errors.Is(err, ErrNotFound) {
		t.Errorf("get after delete: %v", err)
	}
	if _, err := s.Key(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("key after delete: %v", err)
	}
	if err := s.Delete(ctx); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
}

func TestCreateRollback(t *testing.T) {
	ctx := context.Background()
	// プールに 3 つしか IP が無いので、最後の jumpbox で失敗する
	s, ms, _, _ := newTest(t, "172.30.0.12")
	if _, err := s.Create(ctx, CreateRequest{}); err == nil {
		t.Fatal("create should fail")
	}
	all, err := ms.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 0 {
		t.Errorf("machines left after rollback: %d", len(all))
	}
	if _, err := s.Key(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("key left after rollback: %v", err)
	}
}

func TestDegradedAndOtherMachines(t *testing.T) {
	ctx := context.Background()
	s, ms, _, _ := newTest(t, "172.30.0.20")
	// 自分で作った同じ接頭辞の VM は環境に含めない
	if _, err := ms.Create(ctx, machine.CreateRequest{Name: "kthw-mine"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	if _, err := s.Create(ctx, CreateRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := ms.Delete(ctx, "kthw-node-1"); err != nil {
		t.Fatal(err)
	}
	env, err := s.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if env.Phase != "degraded" || env.Hosts[3].Machine != nil || env.Hosts[3].IP != "" {
		t.Errorf("unexpected env: %+v", env)
	}
	if err := s.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := ms.Get(ctx, "kthw-mine"); err != nil {
		t.Errorf("own vm was deleted: %v", err)
	}
}

func TestUnavailable(t *testing.T) {
	ctx := context.Background()
	s, _, fb, cfg := newTest(t, "172.30.0.20")
	if err := os.Remove(filepath.Join(cfg.ImageDir, Image+".raw")); err != nil {
		t.Fatal(err)
	}
	st, err := s.Status(ctx)
	if err != nil || st.Available || !strings.Contains(st.Reason, "host-setup.sh") {
		t.Errorf("status without image: %+v, %v", st, err)
	}
	if _, err := s.Create(ctx, CreateRequest{}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("create without image: %v", err)
	}

	s.cfg.ImageDir = ""
	fb.Caps = &backend.Capabilities{Isolation: backend.IsolationContainer}
	if st, _ := s.Status(ctx); st.Available || !strings.Contains(st.Reason, "cloud-hypervisor") {
		t.Errorf("status on containers: %+v", st)
	}

	fb.Caps = nil
	fb.CreateErr = backend.ErrImageNotFound
	if _, err := s.Create(ctx, CreateRequest{}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("create with missing image in the backend: %v", err)
	}
}
