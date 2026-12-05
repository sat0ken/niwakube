package kthw

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
)

func TestChapterPages(t *testing.T) {
	if len(Chapters) != 14 {
		t.Fatalf("chapters: %d", len(Chapters))
	}
	// 訳文のファイルはすべて章になっている
	files, err := fs.Glob(docsFS, "docs/ja/docs/*.md")
	if err != nil || len(files) != 13 {
		t.Fatalf("translated files: %v %v", files, err)
	}
	for _, f := range files {
		if _, ok := chapterByFile(strings.TrimPrefix(f, "docs/ja/")); !ok {
			t.Errorf("%s is not a chapter", f)
		}
	}
	for _, c := range Chapters {
		p, err := ChapterPage(c.ID)
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		if !strings.Contains(p.HTML, "<h1") || !strings.HasPrefix(p.Source, RepoURL+"/blob/"+Commit+"/") {
			t.Errorf("%s: unexpected page (source %s)", c.ID, p.Source)
		}
		if strings.Contains(p.HTML, "<script") || strings.Contains(p.HTML, "<img") {
			t.Errorf("%s: unsafe tags left", c.ID)
		}
		// 最後の章以外は「次へ」で次の章にこの画面で進める
		if c.ID != "00" && c.ID != "13" {
			next := Chapters[indexOf(c.ID)+1].ID
			if !strings.Contains(p.HTML, `href="#doc:`+next+`"`) {
				t.Errorf("%s: no link to the next chapter %s", c.ID, next)
			}
		}
	}

	p, _ := ChapterPage("00")
	if !strings.Contains(p.HTML, `href="#doc:01"`) || !strings.Contains(p.HTML, "creativecommons.org/licenses/by-nc-sa/4.0") {
		t.Errorf("README: chapter links or the license are missing")
	}
	p, _ = ChapterPage("02")
	if !strings.Contains(p.HTML, "git clone --depth 1") || !strings.Contains(p.HTML, `class="language-bash"`) {
		t.Errorf("02: commands are missing")
	}
	if _, err := ChapterPage("99"); !errors.Is(err, ErrChapterNotFound) {
		t.Errorf("unknown chapter: %v", err)
	}
	if _, err := ChapterPage("../x"); !errors.Is(err, ErrChapterNotFound) {
		t.Errorf("bad id: %v", err)
	}
	if got, ext := (linker{}).Link("configs/kubelet-config.yaml"); got != RepoURL+"/blob/"+Commit+"/configs/kubelet-config.yaml" || !ext {
		t.Errorf("link to a config: %s %v", got, ext)
	}
	if _, err := docsFS.ReadFile("docs/ja/NOTICE.md"); err != nil {
		t.Errorf("NOTICE.md must be embedded: %v", err)
	}
}

func indexOf(id string) int {
	for i, c := range Chapters {
		if c.ID == id {
			return i
		}
	}
	return -1
}
