package api

import (
	"errors"
	"net/http"

	"github.com/sat0ken/niwakube/internal/selfupdate"
)

func (s *Server) updateEnabled(w http.ResponseWriter) bool {
	if s.opts.Update == nil {
		writeJSON(w, http.StatusNotImplemented, errorBody{Error: "self-update is not enabled"})
		return false
	}
	return true
}

func (s *Server) writeUpdateError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, selfupdate.ErrBusy), errors.Is(err, selfupdate.ErrNoUpdate):
		writeJSON(w, http.StatusConflict, errorBody{Error: err.Error()})
	case errors.Is(err, selfupdate.ErrNoPrevious):
		writeJSON(w, http.StatusNotFound, errorBody{Error: err.Error()})
	case errors.Is(err, selfupdate.ErrDisabled):
		writeJSON(w, http.StatusNotImplemented, errorBody{Error: err.Error()})
	default:
		s.writeError(w, err)
	}
}

// updateStatus は今のバージョン、最新のリリース、更新の進み具合を返す。
func (s *Server) updateStatus(w http.ResponseWriter, r *http.Request) {
	if !s.updateEnabled(w) {
		return
	}
	writeJSON(w, http.StatusOK, s.opts.Update.Status(r.Context()))
}

// checkUpdate は GitHub で最新のリリースを調べ直す。
func (s *Server) checkUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.updateEnabled(w) {
		return
	}
	if err := s.opts.Update.Check(r.Context()); err != nil {
		writeJSON(w, http.StatusBadGateway, errorBody{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.opts.Update.Status(r.Context()))
}

// applyUpdate は最新のリリースに更新して niwakubed を再起動する。裏で動かすので 202。
func (s *Server) applyUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.updateEnabled(w) {
		return
	}
	if err := s.opts.Update.Update(r.Context()); err != nil {
		s.writeUpdateError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, s.opts.Update.Status(r.Context()))
}

// rollbackUpdate は前のバージョンに戻して niwakubed を再起動する。裏で動かすので 202。
func (s *Server) rollbackUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.updateEnabled(w) {
		return
	}
	if err := s.opts.Update.Rollback(r.Context()); err != nil {
		s.writeUpdateError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, s.opts.Update.Status(r.Context()))
}
