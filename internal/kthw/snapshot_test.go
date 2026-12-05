package kthw

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestSnapshots(t *testing.T) {
	ctx := context.Background()
	s, ms, _, _ := newTest(t, "172.30.0.20")
	if _, err := s.Snapshots(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("snapshots without env: %v", err)
	}
	created, err := s.Create(ctx, CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	ips := map[string]string{}
	for _, h := range created.Hosts {
		ips[h.Name] = h.IP
	}
	if list, err := s.Snapshots(ctx); err != nil || len(list) != 0 {
		t.Fatalf("snapshots after create: %v, %v", list, err)
	}
	for _, id := range []string{"00", "13", "99", "x"} {
		if _, err := s.TakeSnapshot(ctx, id); !errors.Is(err, ErrChapterNotFound) {
			t.Errorf("snapshot of chapter %s: %v", id, err)
		}
	}

	// 07 の終わりを取る。動いていたので、取ったあとはまた動いている
	env, err := s.TakeSnapshot(ctx, "07")
	if err != nil {
		t.Fatal(err)
	}
	if env.Operation == "" {
		t.Errorf("operation is not shown: %+v", env)
	}
	s.wg.Wait()
	env, err = s.Get(ctx)
	if err != nil || env.Phase != "running" || env.Operation != "" || env.OperationError != "" {
		t.Fatalf("after snapshot: %+v, %v", env, err)
	}
	list, err := s.Snapshots(ctx)
	if err != nil || len(list) != 1 || list[0].Chapter != "07" || list[0].Title == "" || list[0].CreatedAt.IsZero() {
		t.Fatalf("snapshots: %+v, %v", list, err)
	}
	// 取り直すと置き換える
	if _, err := s.TakeSnapshot(ctx, "07"); err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	if _, err := s.TakeSnapshot(ctx, "03"); err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	if list, _ := s.Snapshots(ctx); len(list) != 2 || list[0].Chapter != "03" || list[1].Chapter != "07" {
		t.Fatalf("snapshots must be in chapter order: %+v", list)
	}

	// 操作が進んでいる間は、ほかの操作を受け付けない
	if err := s.begin("snapshot 08: copying"); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"snapshot":        func() error { _, err := s.TakeSnapshot(ctx, "08"); return err }(),
		"restore":         func() error { _, err := s.RestoreSnapshot(ctx, "07"); return err }(),
		"start":           func() error { _, err := s.Start(ctx); return err }(),
		"stop":            func() error { _, err := s.Stop(ctx); return err }(),
		"delete":          s.Delete(ctx),
		"delete snapshot": s.DeleteSnapshot(ctx, "07"),
	} {
		if !errors.Is(err, ErrBusy) {
			t.Errorf("%s while busy: %v", name, err)
		}
	}
	s.finish(errors.New("boom"))
	if env, _ := s.Get(ctx); env.OperationError != "boom" {
		t.Errorf("operation error is not shown: %+v", env)
	}

	// node-1 を消しても、07 の終わりに戻すと同じ IP で戻る
	if err := ms.Delete(ctx, "kthw-node-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestoreSnapshot(ctx, "07"); err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	env, err = s.Get(ctx)
	if err != nil || env.Phase != "running" || env.OperationError != "" {
		t.Fatalf("after restore: %+v, %v", env, err)
	}
	for _, h := range env.Hosts {
		if h.IP != ips[h.Name] {
			t.Errorf("%s: ip %s, want %s", h.Name, h.IP, ips[h.Name])
		}
	}

	// 止めてあれば、戻したあとも止まったまま
	if _, err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestoreSnapshot(ctx, "03"); err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	if env, _ := s.Get(ctx); env.Phase != "stopped" || env.OperationError != "" {
		t.Errorf("restore of a stopped env: %+v", env)
	}
	if _, err := s.RestoreSnapshot(ctx, "08"); !errors.Is(err, ErrNotFound) {
		t.Errorf("restore without snapshot: %v", err)
	}

	if err := s.DeleteSnapshot(ctx, "03"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSnapshot(ctx, "03"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
	if list, _ := s.Snapshots(ctx); len(list) != 1 || list[0].Chapter != "07" {
		t.Errorf("snapshots after delete: %+v", list)
	}

	// 環境を消すとスナップショットも消える
	if err := s.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.snapshotRoot()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("snapshots left after delete: %v", err)
	}
}

func TestSnapshotNeedsAllMachines(t *testing.T) {
	ctx := context.Background()
	s, ms, _, _ := newTest(t, "172.30.0.20")
	if _, err := s.Create(ctx, CreateRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := ms.Delete(ctx, "kthw-server"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeSnapshot(ctx, "05"); !errors.Is(err, ErrNotFound) {
		t.Errorf("snapshot with a missing machine: %v", err)
	}
}
