package kthw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sat0ken/niwakube/internal/machine"
	"github.com/sat0ken/niwakube/internal/store"
)

// 章ごとのスナップショット: 章を終えたところで 4 台を止めて丸ごと複製し、あとでその章の終わりに戻せるようにする。
// 1 つの章に 1 つ (取り直すと置き換える)。クラスタのスナップショットと同じく、XFS なら reflink で一瞬で取れる。
//
// 置き場所: <Dir>/snapshots/<章>/{meta.json, machines/<マシン>/}
// meta.json は最後に書くので、meta.json の無いディレクトリ (取っている途中か失敗したもの) は一覧に出さない。
// 環境の鍵は作るたびに変わるので、環境を消すとスナップショットも消す。

// ErrBusy は別の操作 (スナップショットを取る・戻す) が進んでいるときのエラー。
var ErrBusy = errors.New("kubernetes the hard way: another operation is in progress")

// Snapshot は章の終わりのスナップショット。
type Snapshot struct {
	Chapter   string    `json:"chapter"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"createdAt"`
}

type snapshotMeta struct {
	Snapshot
	Machines []store.Machine `json:"machines"`
}

func (s *Service) snapshotRoot() string { return filepath.Join(s.cfg.Dir, "snapshots") }

func (s *Service) snapshotPath(chapter string) string {
	return filepath.Join(s.snapshotRoot(), chapter)
}

// snapshotChapter は章 id がスナップショットを取れる章 (01〜12) かを確かめ、章を返す。
// 00 (はじめに) と 13 (後片付け) の終わりに戻す意味は無いので取らない。
func snapshotChapter(id string) (*Chapter, error) {
	for i := range Chapters {
		c := &Chapters[i]
		if c.ID == id && id != "00" && id != "13" {
			return c, nil
		}
	}
	return nil, fmt.Errorf("chapter %q: %w", id, ErrChapterNotFound)
}

func (s *Service) readSnapshot(chapter string) (*snapshotMeta, error) {
	if _, err := snapshotChapter(chapter); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(s.snapshotPath(chapter), "meta.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("snapshot of chapter %s: %w", chapter, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	var m snapshotMeta
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("snapshot of chapter %s: %w", chapter, err)
	}
	return &m, nil
}

// Snapshots は章の終わりのスナップショットを章の順に返す。
func (s *Service) Snapshots(ctx context.Context) ([]Snapshot, error) {
	if _, err := s.Get(ctx); err != nil {
		return nil, err
	}
	out := []Snapshot{}
	for _, c := range Chapters {
		m, err := s.readSnapshot(c.ID)
		if err != nil {
			continue
		}
		out = append(out, m.Snapshot)
	}
	return out, nil
}

// operation は進んでいる操作 (無ければ "")。
func (s *Service) operation() (op, lastErr string) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.op, s.opErr
}

// begin は操作を始める。別の操作が進んでいれば ErrBusy。s.mu を持って呼ぶ。
func (s *Service) begin(op string) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.op != "" {
		return fmt.Errorf("%w (%s)", ErrBusy, s.op)
	}
	s.op, s.opErr = op, ""
	return nil
}

func (s *Service) progress(op string) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.op = op
}

func (s *Service) finish(err error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.op = ""
	if err != nil {
		s.opErr = err.Error()
	}
}

// idle は操作が進んでいなければ nil。s.mu を持って呼ぶ。
func (s *Service) idle() error {
	if op, _ := s.operation(); op != "" {
		return fmt.Errorf("%w (%s)", ErrBusy, op)
	}
	return nil
}

// TakeSnapshot は章の終わりのスナップショットを取り始める。4 台を止めて複製し、動いていればまた起動する。
// 裏で進み、進み具合は Env.Operation に出る。同じ章のスナップショットがあれば置き換える (失敗すると無くなる)。
func (s *Service) TakeSnapshot(ctx context.Context, chapter string) (*Env, error) {
	c, err := snapshotChapter(chapter)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	env, err := s.get(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.complete(env); err != nil {
		return nil, err
	}
	if err := s.begin("snapshot " + chapter + ": starting"); err != nil {
		return nil, err
	}
	s.log.Info("kthw snapshot", "chapter", chapter)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.finish(s.takeSnapshot(c, env.Phase == "running"))
	}()
	return s.get(ctx)
}

// complete は 4 台が揃っているかを確かめる。
func (s *Service) complete(env *Env) error {
	for _, h := range env.Hosts {
		if h.Machine == nil {
			return fmt.Errorf("%s: %w", h.Name, ErrNotFound)
		}
	}
	return nil
}

func (s *Service) takeSnapshot(c *Chapter, wasRunning bool) error {
	ctx := context.Background()
	what := "snapshot " + c.ID
	dir := s.snapshotPath(c.ID)
	err := s.withStopped(ctx, what, wasRunning, func() error {
		// 取り直すときは前のものを消してから取る (バックエンドの複製は置き場所を覚えるので、あとから名前を変えない)
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(dir, "machines"), 0o700); err != nil {
			return err
		}
		meta := snapshotMeta{Snapshot: Snapshot{Chapter: c.ID, Title: c.Title, CreatedAt: time.Now().UTC()}}
		for i, h := range displayOrder {
			name := machineName(h)
			s.progress(fmt.Sprintf("%s: copying %s (%d/%d)", what, h, i+1, len(displayOrder)))
			rec, err := s.machines.Record(ctx, name)
			if err != nil {
				return err
			}
			if err := s.machines.SnapshotMachine(ctx, name, filepath.Join(dir, "machines", name)); err != nil {
				return fmt.Errorf("%s: %w", h, err)
			}
			meta.Machines = append(meta.Machines, *rec)
		}
		raw, err := json.MarshalIndent(meta, "", "  ")
		if err != nil {
			return err
		}
		tmp := filepath.Join(dir, "meta.json.tmp")
		if err := os.WriteFile(tmp, raw, 0o600); err != nil {
			return err
		}
		return os.Rename(tmp, filepath.Join(dir, "meta.json"))
	})
	if err != nil {
		_ = os.RemoveAll(dir)
		s.log.Error("kthw snapshot failed", "chapter", c.ID, "err", err)
		return fmt.Errorf("%s: %w", what, err)
	}
	s.log.Info("kthw snapshot taken", "chapter", c.ID)
	return nil
}

// RestoreSnapshot は 4 台を章の終わりのスナップショットに戻し始める。動いていれば、戻したあとに起動する。
func (s *Service) RestoreSnapshot(ctx context.Context, chapter string) (*Env, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	env, err := s.get(ctx)
	if err != nil {
		return nil, err
	}
	meta, err := s.readSnapshot(chapter)
	if err != nil {
		return nil, err
	}
	// 1 台消えていても、スナップショットから作り直せるので戻せる。動いているかは揃っているものだけで見る
	wasRunning := env.Phase == "running" || (env.Phase == "degraded" && anyRunning(env))
	if err := s.begin("restore " + chapter + ": starting"); err != nil {
		return nil, err
	}
	s.log.Info("kthw restore", "chapter", chapter)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.finish(s.restoreSnapshot(meta, wasRunning))
	}()
	return s.get(ctx)
}

func anyRunning(env *Env) bool {
	for _, h := range env.Hosts {
		if h.Machine != nil && h.Machine.DesiredState == machine.DesiredRunning {
			return true
		}
	}
	return false
}

func (s *Service) restoreSnapshot(meta *snapshotMeta, wasRunning bool) error {
	ctx := context.Background()
	what := "restore " + meta.Chapter
	dir := s.snapshotPath(meta.Chapter)
	err := s.withStopped(ctx, what, wasRunning, func() error {
		for i := range meta.Machines {
			m := &meta.Machines[i]
			s.progress(fmt.Sprintf("%s: restoring %s (%d/%d)", what, m.Name, i+1, len(meta.Machines)))
			if err := s.machines.RestoreClusterMachine(ctx, m, filepath.Join(dir, "machines", m.Name)); err != nil {
				return fmt.Errorf("%s: %w", m.Name, err)
			}
		}
		return nil
	})
	if err != nil {
		s.log.Error("kthw restore failed", "chapter", meta.Chapter, "err", err)
		return fmt.Errorf("%s: %w", what, err)
	}
	s.log.Info("kthw restored", "chapter", meta.Chapter)
	return nil
}

// withStopped は 4 台を止めて fn を動かし、wasRunning なら (fn が失敗しても) また起動する。
func (s *Service) withStopped(ctx context.Context, what string, wasRunning bool, fn func() error) error {
	s.progress(what + ": stopping machines")
	if _, err := s.each(ctx, false, s.stopOne); err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("stop: %w", err)
	}
	ferr := fn()
	if wasRunning {
		s.progress(what + ": starting machines")
		if _, err := s.each(ctx, false, s.startOne); err != nil {
			return errors.Join(ferr, fmt.Errorf("start: %w", err))
		}
	}
	return ferr
}

// DeleteSnapshot は章の終わりのスナップショットを消す。
func (s *Service) DeleteSnapshot(ctx context.Context, chapter string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.readSnapshot(chapter); err != nil {
		return err
	}
	if err := s.idle(); err != nil {
		return err
	}
	if err := os.RemoveAll(s.snapshotPath(chapter)); err != nil {
		return err
	}
	s.log.Info("kthw snapshot deleted", "chapter", chapter)
	return nil
}
