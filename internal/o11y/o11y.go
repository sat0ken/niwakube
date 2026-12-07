// Package o11y は niwakube オリジナルの可観測性のハンズオン (メトリクス・ログ・アラート) の教材を出す。
//
// 教材 (docs/*.md) は niwakubed に組み込み、Web UI でクラスタのターミナルと並べて表示する。
// アドオンのカタログの kube-prometheus-stack と Loki + Alloy を使う。教材の ```bash のコードブロックは、
// 上から順にそのまま実行できるように書いてあり、E2E (scripts/o11y-run.sh) が実際のクラスタで通しで動かす。
package o11y

import (
	"embed"
	"errors"
	"fmt"

	"github.com/sat0ken/niwakube/internal/handson"
)

//go:embed docs/*.md
var docsFS embed.FS

// ErrChapterNotFound は無い章。
var ErrChapterNotFound = errors.New("chapter not found")

// Addons はこのハンズオンで使うアドオンのカタログの id。
var Addons = []string{"kube-prometheus-stack", "loki"}

// SourceURL は教材を GitHub で見る URL の頭。
const SourceURL = "https://github.com/sat0ken/niwakube/blob/main/internal/o11y/"

// Chapter は教材の章。
type Chapter struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	File  string `json:"file"` // docs/ の中のファイル
}

// Chapters は章の一覧 (順番どおり)。
var Chapters = []Chapter{
	{ID: "00", Title: "はじめに", File: "docs/00-introduction.md"},
	{ID: "01", Title: "準備", File: "docs/01-setup.md"},
	{ID: "02", Title: "クラスタのメトリクスを見る", File: "docs/02-metrics.md"},
	{ID: "03", Title: "アプリのメトリクスを集める", File: "docs/03-app-metrics.md"},
	{ID: "04", Title: "ログを見る", File: "docs/04-logs.md"},
	{ID: "05", Title: "アラートを作る", File: "docs/05-alerts.md"},
	{ID: "06", Title: "障害を起こして追いかける", File: "docs/06-incidents.md"},
	{ID: "07", Title: "後片付け", File: "docs/07-cleanup.md"},
}

func findChapter(id string) (*Chapter, bool) {
	for i := range Chapters {
		if Chapters[i].ID == id {
			return &Chapters[i], true
		}
	}
	return nil, false
}

// Page は 1 章の教材。
type Page struct {
	Chapter Chapter `json:"chapter"`
	HTML    string  `json:"html"`
	Source  string  `json:"source"` // GitHub で見る URL
}

// linker は教材の中の相対リンク。ほかの章は #doc:<章>、それ以外はリポジトリに向ける。
type linker struct{}

func (linker) Image(string) string { return "" }

func (linker) Link(p string) (string, bool) {
	for _, c := range Chapters {
		if c.File == p {
			return "#doc:" + c.ID, false
		}
	}
	return SourceURL + p, true
}

// ChapterPage は章 id の教材を HTML にして返す。
func ChapterPage(id string) (*Page, error) {
	c, ok := findChapter(id)
	if !ok {
		return nil, fmt.Errorf("%s: %w", id, ErrChapterNotFound)
	}
	src, err := docsFS.ReadFile(c.File)
	if err != nil {
		return nil, err
	}
	out, err := handson.RenderWith(src, c.File, linker{})
	if err != nil {
		return nil, err
	}
	return &Page{Chapter: *c, HTML: out, Source: SourceURL + c.File}, nil
}
