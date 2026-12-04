package api

import (
	"net/http"
)

func (s *Server) catalogEnabled(w http.ResponseWriter) bool {
	if s.opts.Catalog == nil {
		writeJSON(w, http.StatusNotImplemented, errorBody{Error: "the addon catalog is not enabled"})
		return false
	}
	return true
}

// listAddons はアドオンのカタログに、クラスタでの状態 (入っているか、バージョン、画面の URL) を付けて返す。
func (s *Server) listAddons(w http.ResponseWriter, r *http.Request) {
	if !s.catalogEnabled(w) {
		return
	}
	if _, err := s.clusters.Get(r.Context(), r.PathValue("name")); err != nil {
		s.writeError(w, err)
		return
	}
	sts, err := s.opts.Catalog.List(r.Context(), r.PathValue("name"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sts)
}

// installAddon はアドオンを入れる (入っていれば最新の chart に上げる)。裏で動かすので 202 を返す。
func (s *Server) installAddon(w http.ResponseWriter, r *http.Request) {
	if !s.catalogEnabled(w) {
		return
	}
	if err := s.opts.Catalog.Install(r.Context(), r.PathValue("name"), r.PathValue("id")); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// uninstallAddon はアドオンを外す。裏で動かすので 202 を返す。
func (s *Server) uninstallAddon(w http.ResponseWriter, r *http.Request) {
	if !s.catalogEnabled(w) {
		return
	}
	if err := s.opts.Catalog.Uninstall(r.Context(), r.PathValue("name"), r.PathValue("id")); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}
