package api

import (
	"errors"
	"net/http"

	"github.com/sat0ken/niwakube/internal/metrics"
)

// metricsHistory はホストとノードのリソースの使用量の履歴を返す。
// ?range=1h|6h|24h|7d (既定 1h)、?cluster=<名前> でそのクラスタのノードだけにする。
func (s *Server) metricsHistory(w http.ResponseWriter, r *http.Request) {
	if s.opts.Metrics == nil {
		writeJSON(w, http.StatusNotImplemented, errorBody{Error: "metrics are not enabled"})
		return
	}
	rng := r.URL.Query().Get("range")
	if rng == "" {
		rng = "1h"
	}
	h, err := s.opts.Metrics.History(rng, r.URL.Query().Get("cluster"))
	if errors.Is(err, metrics.ErrBadRange) {
		writeJSON(w, http.StatusBadRequest, errorBody{Error: err.Error()})
		return
	}
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}
