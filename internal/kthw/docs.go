package kthw

import (
	"embed"
	"errors"
	"fmt"
	"path"
	"regexp"

	"github.com/sat0ken/niwakube/internal/handson"
)

// 資料の日本語訳 (docs/ja)。原文は Commit の kelseyhightower/kubernetes-the-hard-way で、
// ライセンスは原文と同じ CC BY-NC-SA 4.0 (docs/ja/NOTICE.md)。niwakube のほかの部分 (MIT) とは別
//
//go:embed docs/ja/README.md docs/ja/NOTICE.md docs/ja/docs/*.md
var docsFS embed.FS

// Commit は訳した原文のコミット。
const Commit = "52eb26dad1a3e9e8083a899bc854421eb4842a73"

// ErrChapterNotFound は無い章。
var ErrChapterNotFound = errors.New("chapter not found")

// Chapter は資料の章。
type Chapter struct {
	ID    string   `json:"id"`    // 00 (README) 〜 13
	Title string   `json:"title"` // 日本語訳の見出し
	File  string   `json:"file"`  // リポジトリの中のパス (例: docs/02-jumpbox.md)
	Notes []string `json:"notes,omitempty"`
}

// Chapters は章の一覧 (資料の順)。Notes は niwakube と Debian 13 での読み替え。
var Chapters = []Chapter{
	{ID: "00", Title: "はじめに", File: "README.md", Notes: []string{
		"この画面の資料は、原文 (commit 52eb26d) を niwakube のために日本語に訳したものです。コマンドは原文のままで、訳文のライセンスは原文と同じ CC BY-NC-SA 4.0 です。",
		"読み替えや Debian 13 での注意は、資料の上のこの枠に章ごとに出します。",
	}},
	{ID: "01", Title: "前提条件", File: "docs/01-prerequisites.md", Notes: []string{
		"4 台は niwakube が用意済みです。資料の Debian 12 ではなく Debian 13 (trixie) なので、/etc/os-release は VERSION_ID=\"13\"、VERSION_CODENAME=trixie と出ます。",
		"大きさは資料より少し余裕を持たせています (jumpbox 1 vCPU · 1 GiB、ほかは 2 vCPU · 2 GiB)。",
	}},
	{ID: "02", Title: "jumpbox のセットアップ", File: "docs/02-jumpbox.md", Notes: []string{
		"右のターミナルは、jumpbox に root で入った状態から始まります (資料の ssh root@jumpbox は済んでいます)。jumpbox から抜けたら ssh jumpbox で戻れます。",
		"ダウンロードは 500MB ほどあります。",
	}},
	{ID: "03", Title: "コンピューティングリソースの用意", File: "docs/03-compute-resources.md", Notes: []string{
		"machines.txt は niwakube が jumpbox の ~/machines.txt に置いています。kubernetes-the-hard-way のディレクトリで cp ~/machines.txt . を実行します。",
		"「root の SSH アクセスを有効にする」と「SSH 鍵の生成と配布」は飛ばします。jumpbox の root の鍵は配布済みで、3 台に root で入れます (ssh-copy-id はパスワードが無いので通りません)。",
		"「ホスト名」は済んでいますが、そのまま実行しても同じ結果になります。「ホストの名前解決テーブル」からは資料どおりに進めます。",
	}},
	{ID: "04", Title: "CA の用意と TLS 証明書の発行", File: "docs/04-certificate-authority.md"},
	{ID: "05", Title: "認証のための Kubernetes 設定ファイルの生成", File: "docs/05-kubernetes-configuration-files.md"},
	{ID: "06", Title: "データ暗号化の設定と鍵の生成", File: "docs/06-data-encryption-keys.md"},
	{ID: "07", Title: "etcd クラスターのブートストラップ", File: "docs/07-bootstrapping-etcd.md", Notes: []string{
		"server で作業したあとは exit で jumpbox に戻ります。次の章のコマンドは jumpbox で実行します。",
	}},
	{ID: "08", Title: "Kubernetes コントロールプレーンのブートストラップ", File: "docs/08-bootstrapping-kubernetes-controllers.md", Notes: []string{
		"systemctl status と journalctl はページャーで止まります。q で抜けます。",
	}},
	{ID: "09", Title: "Kubernetes ワーカーノードのブートストラップ", File: "docs/09-bootstrapping-kubernetes-workers.md", Notes: []string{
		"cni-plugins を送る scp は、送り先の ~/cni-plugins/ が無いと失敗します。先に for HOST in node-0 node-1; do ssh root@${HOST} mkdir -p cni-plugins; done を実行します。",
		"起動した直後の systemctl is-active kubelet は activating と出ることがあります (containerd を待つ kubelet が一度落ちて再起動するため)。数秒待ってもう一度実行し、active になれば大丈夫です。",
	}},
	{ID: "10", Title: "リモートアクセス用の kubectl の設定", File: "docs/10-configuring-kubectl.md"},
	{ID: "11", Title: "Pod のネットワークルートの設定", File: "docs/11-pod-network-routes.md", Notes: []string{
		"ip route add で足したルートは再起動で消えます。niwakube で 4 台を止めて起動し直したとき (章の終わりの保存・復元も 4 台を再起動します) は、この章をもう一度実行します。",
	}},
	{ID: "12", Title: "スモークテスト", File: "docs/12-smoke-test.md", Notes: []string{
		"kubectl port-forward は止まらないので、ターミナルが 1 つなら末尾に & を付けて裏で動かし、curl のあとで kill %1 で止めます。",
	}},
	{ID: "13", Title: "後片付け", File: "docs/13-cleanup.md", Notes: []string{
		"4 台は niwakube の「Hard Way」の画面の「削除」で消します。",
	}},
}

func findChapter(id string) (*Chapter, bool) {
	for i := range Chapters {
		if Chapters[i].ID == id {
			return &Chapters[i], true
		}
	}
	return nil, false
}

func chapterByFile(p string) (*Chapter, bool) {
	for i := range Chapters {
		if Chapters[i].File == p {
			return &Chapters[i], true
		}
	}
	return nil, false
}

// Page は 1 章の資料。
type Page struct {
	Chapter Chapter `json:"chapter"`
	HTML    string  `json:"html"`
	// Source は原文 (英語) を GitHub で見る URL
	Source string `json:"source"`
}

// linker は訳文の中のリンク。ほかの章は #doc:<章>、ほかのファイル (configs/ など) は原文のリポジトリに向ける。
type linker struct{}

func (linker) Image(string) string { return "" }

func (linker) Link(p string) (string, bool) {
	if c, ok := chapterByFile(p); ok {
		return "#doc:" + c.ID, false
	}
	return RepoURL + "/blob/" + Commit + "/" + p, true
}

var chapterIDRe = regexp.MustCompile(`^[0-9]{2}$`)

// ChapterPage は章 id の日本語訳を HTML にして返す。
func ChapterPage(id string) (*Page, error) {
	c, ok := findChapter(id)
	if !ok || !chapterIDRe.MatchString(id) {
		return nil, fmt.Errorf("%s: %w", id, ErrChapterNotFound)
	}
	src, err := docsFS.ReadFile(path.Join("docs/ja", c.File))
	if err != nil {
		return nil, err
	}
	out, err := handson.RenderWith(src, c.File, linker{})
	if err != nil {
		return nil, err
	}
	return &Page{Chapter: *c, HTML: out, Source: RepoURL + "/blob/" + Commit + "/" + c.File}, nil
}
