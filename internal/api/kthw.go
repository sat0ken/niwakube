package api

import (
	"net/http"
	"net/netip"

	"github.com/sat0ken/niwakube/internal/kthw"
	"github.com/sat0ken/niwakube/internal/terminal"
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

// kthwChapters は資料の章の一覧 (niwakube と Debian 13 での読み替えつき)。
func (s *Server) kthwChapters(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, kthw.Chapters)
}

// kthwChapter は章の日本語訳を HTML にして返す。
func (s *Server) kthwChapter(w http.ResponseWriter, r *http.Request) {
	p, err := kthw.ChapterPage(r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// kthwTerminal は WebSocket で、jumpbox に root で入ったシェルにつなぐ (ミニPC の一時ユーザーから ssh する)。
func (s *Server) kthwTerminal(w http.ResponseWriter, r *http.Request) {
	if !s.kthwEnabled(w) {
		return
	}
	if s.opts.Terminal == nil {
		writeJSON(w, http.StatusNotImplemented, errorBody{Error: "terminal is not enabled"})
		return
	}
	key, ips, err := s.opts.KTHW.Access(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	x := &terminal.SSH{User: "root", Key: []byte(key)}
	for _, name := range []string{"jumpbox", "server", "node-0", "node-1"} {
		ip, err := netip.ParseAddr(ips[name])
		if err != nil {
			continue
		}
		x.Hosts = append(x.Hosts, terminal.SSHHost{Names: []string{name}, IP: ip})
	}
	s.opts.Terminal.Serve(w, r, terminal.Files{Cluster: "kthw", SSH: x, Login: "jumpbox"})
}

// kthwSnapshots は章の終わりのスナップショットの一覧 (章の順)。
func (s *Server) kthwSnapshots(w http.ResponseWriter, r *http.Request) {
	if !s.kthwEnabled(w) {
		return
	}
	list, err := s.opts.KTHW.Snapshots(r.Context())
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

type kthwSnapshotRequest struct {
	Chapter string `json:"chapter"`
}

// takeKTHWSnapshot は章の終わりのスナップショットを取り始める (4 台を止めて複製し、また起動する)。
// 裏で進むので 202 を返す。進み具合は GET /api/kthw の env.operation に出る。
func (s *Server) takeKTHWSnapshot(w http.ResponseWriter, r *http.Request) {
	if !s.kthwEnabled(w) {
		return
	}
	var req kthwSnapshotRequest
	if !decode(w, r, &req) {
		return
	}
	env, err := s.opts.KTHW.TakeSnapshot(r.Context(), req.Chapter)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, env)
}

// restoreKTHWSnapshot は 4 台を章の終わりのスナップショットに戻し始める。
func (s *Server) restoreKTHWSnapshot(w http.ResponseWriter, r *http.Request) {
	if !s.kthwEnabled(w) {
		return
	}
	env, err := s.opts.KTHW.RestoreSnapshot(r.Context(), r.PathValue("chapter"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, env)
}

func (s *Server) deleteKTHWSnapshot(w http.ResponseWriter, r *http.Request) {
	if !s.kthwEnabled(w) {
		return
	}
	if err := s.opts.KTHW.DeleteSnapshot(r.Context(), r.PathValue("chapter")); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
