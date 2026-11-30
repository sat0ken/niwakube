package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/sat0ken/niwakube/internal/handson"
)

func (s *Server) handsonEnabled(w http.ResponseWriter) bool {
	if s.opts.Handson == nil {
		writeJSON(w, http.StatusNotImplemented, errorBody{Error: "the hands-on docs are not enabled"})
		return false
	}
	return true
}

// listHandson はハンズオンの章の一覧 (読み替えの注意つき) を返す。
func (s *Server) listHandson(w http.ResponseWriter, _ *http.Request) {
	if !s.handsonEnabled(w) {
		return
	}
	writeJSON(w, http.StatusOK, handson.Chapters)
}

// handsonPage は章の資料を HTML にして返す (?doc=README_CI.md で章の中のほかのファイル)。
func (s *Server) handsonPage(w http.ResponseWriter, r *http.Request) {
	if !s.handsonEnabled(w) {
		return
	}
	p, err := s.opts.Handson.Page(r.Context(), r.PathValue("id"), r.URL.Query().Get("doc"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// handsonFile は資料の画像を返す。SVG もあるので、ページとしては何も動かないようにする。
func (s *Server) handsonFile(w http.ResponseWriter, r *http.Request) {
	if !s.handsonEnabled(w) {
		return
	}
	data, ct, err := s.opts.Handson.File(r.Context(), strings.TrimPrefix(r.PathValue("path"), "/"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(data)
}

// progressBody はハンズオンの進み具合 (終えた章 → 時刻、章の数)。
type progressBody struct {
	Done  map[string]time.Time `json:"done"`
	Total int                  `json:"total"`
}

func (s *Server) progressKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	if !s.handsonEnabled(w) {
		return "", false
	}
	if s.opts.Handson.Progress == nil {
		writeJSON(w, http.StatusNotImplemented, errorBody{Error: "hands-on progress is not enabled"})
		return "", false
	}
	key, err := s.clusters.ClusterKey(r.Context(), r.PathValue("name"))
	if err != nil {
		s.writeError(w, err)
		return "", false
	}
	return key, true
}

// handsonProgress はクラスタのハンズオンの進み具合を返す。
func (s *Server) handsonProgress(w http.ResponseWriter, r *http.Request) {
	key, ok := s.progressKey(w, r)
	if !ok {
		return
	}
	m, err := s.opts.Handson.Progress.Get(key)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, progressBody{Done: m, Total: len(handson.Chapters)})
}

// setHandsonProgress は章を終えた ({"done":true}) か、取り消すか ({"done":false}) を覚える。
func (s *Server) setHandsonProgress(w http.ResponseWriter, r *http.Request) {
	key, ok := s.progressKey(w, r)
	if !ok {
		return
	}
	var req struct {
		Done bool `json:"done"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "body must be {\"done\": true|false}"})
		return
	}
	m, err := s.opts.Handson.Progress.Set(key, r.PathValue("chapter"), req.Done)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, progressBody{Done: m, Total: len(handson.Chapters)})
}

// pruneClusterData は、消したクラスタのターミナルのホームとハンズオンの進み具合を消す。
func (s *Server) pruneClusterData(r *http.Request) {
	if s.opts.Terminal != nil {
		if homes, err := s.clusters.TerminalHomes(r.Context()); err == nil {
			s.opts.Terminal.PruneHomes(homes)
		}
	}
	if s.opts.Handson != nil && s.opts.Handson.Progress != nil {
		if keys, err := s.clusters.ClusterKeys(r.Context()); err == nil {
			s.opts.Handson.Progress.Prune(keys)
		}
	}
}
