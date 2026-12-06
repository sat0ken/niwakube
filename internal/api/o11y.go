package api

import (
	"net/http"

	"github.com/sat0ken/niwakube/internal/o11y"
)

// o11yChapters は可観測性のハンズオンの章の一覧と、使うアドオンを返す。
func (s *Server) o11yChapters(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"chapters": o11y.Chapters, "addons": o11y.Addons})
}

// o11yChapter は章の教材を HTML にして返す。
func (s *Server) o11yChapter(w http.ResponseWriter, r *http.Request) {
	p, err := o11y.ChapterPage(r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}
