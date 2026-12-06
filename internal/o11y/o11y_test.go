package o11y

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
)

func TestChapterPages(t *testing.T) {
	files, err := fs.Glob(docsFS, "docs/*.md")
	if err != nil || len(files) != len(Chapters) {
		t.Fatalf("files: %v %v", files, err)
	}
	for i, c := range Chapters {
		if files[i] != c.File {
			t.Errorf("chapter %s: file %s, want %s", c.ID, c.File, files[i])
		}
		p, err := ChapterPage(c.ID)
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		if !strings.Contains(p.HTML, "<h1") || p.Source != SourceURL+c.File {
			t.Errorf("%s: unexpected page (source %s)", c.ID, p.Source)
		}
		if strings.Contains(p.HTML, "<script") || strings.Contains(p.HTML, "<img") {
			t.Errorf("%s: unsafe tags left", c.ID)
		}
	}
	if _, err := ChapterPage("99"); !errors.Is(err, ErrChapterNotFound) {
		t.Errorf("unknown chapter: %v", err)
	}
	if got, ext := (linker{}).Link("docs/03-app-metrics.md"); got != "#doc:03" || ext {
		t.Errorf("link to a chapter: %s %v", got, ext)
	}
	if got, ext := (linker{}).Link("o11y.go"); got != SourceURL+"o11y.go" || !ext {
		t.Errorf("link to a file: %s %v", got, ext)
	}
}

func TestCommands(t *testing.T) {
	// 00 は説明だけ。ほかの章はコマンドがある
	for _, c := range Chapters {
		cmds, err := commands(c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if (c.ID == "00") != (len(cmds) == 0) {
			t.Errorf("%s: %d commands", c.ID, len(cmds))
		}
		for _, cmd := range cmds {
			// 教材の中のヒアドキュメントは YAML / SCRIPT で閉じる (E2E で章ごとにまとめて流すときに EOF とぶつからないように)
			if strings.Contains(cmd, "<<'EOF'") || strings.Contains(cmd, "<<EOF") {
				t.Errorf("%s: heredoc with EOF: %q", c.ID, cmd)
			}
		}
	}
	cmds, _ := commands("07")
	if len(cmds) != 2 || !strings.HasPrefix(cmds[0], "kubectl delete namespace o11y") {
		t.Errorf("07: %q", cmds)
	}
	if _, err := commands("99"); !errors.Is(err, ErrChapterNotFound) {
		t.Errorf("unknown chapter: %v", err)
	}
}

// commands は章の ```bash のコードブロックを順に返す (scripts/o11y-run.sh の awk と同じ切り出し方)。
func commands(id string) ([]string, error) {
	c, ok := findChapter(id)
	if !ok {
		return nil, fmt.Errorf("%s: %w", id, ErrChapterNotFound)
	}
	src, err := docsFS.ReadFile(c.File)
	if err != nil {
		return nil, err
	}
	var out []string
	var cur []string
	in := false
	for _, line := range strings.Split(string(src), "\n") {
		switch {
		case !in && line == "```bash":
			in, cur = true, nil
		case in && line == "```":
			in = false
			out = append(out, strings.Join(cur, "\n")+"\n")
		case in:
			cur = append(cur, line)
		}
	}
	return out, nil
}
