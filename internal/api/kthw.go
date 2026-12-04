package api

import (
	"net/http"

	"github.com/sat0ken/niwakube/internal/kthw"
)

func (s *Server) kthwEnabled(w http.ResponseWriter) bool {
	if s.opts.KTHW == nil {
		writeJSON(w, http.StatusNotImplemented, errorBody{Error: "kubernetes the hard way is not enabled"})
		return false
	}
	return true
}

// kthwStatus は Kubernetes The Hard Way の環境を作れるかと、作った環境 (無ければ env: null) を返す。
func (s *Server) kthwStatus(w http.ResponseWriter, r *http.Request) {
	if !s.kthwEnabled(w) {
		return
	}
	st, err := s.opts.KTHW.Status(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// createKTHW は 4 台 (jumpbox / server / node-0 / node-1) を作って起動する。
func (s *Server) createKTHW(w http.ResponseWriter, r *http.Request) {
	if !s.kthwEnabled(w) {
		return
	}
	var req kthw.CreateRequest
	if r.ContentLength != 0 && !decode(w, r, &req) {
		return
	}
	env, err := s.opts.KTHW.Create(r.Context(), req)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, env)
}

func (s *Server) deleteKTHW(w http.ResponseWriter, r *http.Request) {
	if !s.kthwEnabled(w) {
		return
	}
	if err := s.opts.KTHW.Delete(r.Context()); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) startKTHW(w http.ResponseWriter, r *http.Request) {
	if !s.kthwEnabled(w) {
		return
	}
	env, err := s.opts.KTHW.Start(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, env)
}

func (s *Server) stopKTHW(w http.ResponseWriter, r *http.Request) {
	if !s.kthwEnabled(w) {
		return
	}
	env, err := s.opts.KTHW.Stop(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, env)
}
