package handson

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Progress はハンズオンの進み具合 (終えた章と、その時刻) をクラスタごとに覚える。
// キーはクラスタの名前と作成時刻 (作り直したクラスタは最初から)。1 クラスタ 1 ファイルの JSON。
type Progress struct {
	Dir string
	mu  sync.Mutex
}

var keyRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)

// ErrInvalid は知らない章やおかしなキー。
var ErrInvalid = errors.New("invalid")

func (p *Progress) path(key string) (string, error) {
	if !keyRe.MatchString(key) {
		return "", fmt.Errorf("progress key %q: %w", key, ErrInvalid)
	}
	return filepath.Join(p.Dir, key+".json"), nil
}

// Get は終えた章 (章の id → 終えた時刻) を返す。
func (p *Progress) Get(key string) (map[string]time.Time, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.load(key)
}

func (p *Progress) load(key string) (map[string]time.Time, error) {
	path, err := p.path(key)
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}

// Set は章を終えた (done) か、終えたのを取り消すかを覚え、終えた章を返す。
func (p *Progress) Set(key, chapter string, done bool) (map[string]time.Time, error) {
	if _, ok := find(chapter); !ok {
		return nil, fmt.Errorf("chapter %q: %w", chapter, ErrNotFound)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	m, err := p.load(key)
	if err != nil {
		return nil, err
	}
	if done {
		if _, ok := m[chapter]; !ok {
			m[chapter] = time.Now().UTC().Truncate(time.Second)
		}
	} else {
		delete(m, chapter)
	}
	path, _ := p.path(key)
	if err := os.MkdirAll(p.Dir, 0o750); err != nil {
		return nil, err
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o640); err != nil {
		return nil, err
	}
	return m, os.Rename(tmp, path)
}

// Prune は keep に無いキー (消したクラスタ) の進み具合を消す。
func (p *Progress) Prune(keep []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entries, err := os.ReadDir(p.Dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		key, ok := strings.CutSuffix(e.Name(), ".json")
		if ok && !slices.Contains(keep, key) {
			_ = os.Remove(filepath.Join(p.Dir, e.Name()))
		}
	}
}
