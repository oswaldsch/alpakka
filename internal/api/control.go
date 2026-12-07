package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/oswaldsch/alpakka/internal/supervisor"
)

type unloadRequest struct {
	Model string `json:"model"`
	Force bool   `json:"force"`
}

type unloadResponse struct {
	Model string `json:"model"`
}

func (s *Server) handleUnload(w http.ResponseWriter, r *http.Request) {
	var req unloadRequest
	if r.ContentLength != 0 && !decode(w, r, &req) {
		return
	}
	name := req.Model
	if name != "" {
		if m, err := s.Store.Get(name); err == nil {
			name = m.Name
		}
	}

	s.loadMu.Lock()
	defer s.loadMu.Unlock()

	unloaded, err := s.Super.Unload(r.Context(), name, req.Force)
	switch {
	case errors.Is(err, supervisor.ErrNotLoaded):
		writeError(w, http.StatusNotFound, "model '"+req.Model+"' is not loaded")
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		writeJSON(w, http.StatusOK, unloadResponse{Model: unloaded})
	}
}

const (
	logsDefaultLines = 100
	logsMaxLines     = 400
)

type logsResponse struct {
	Model     string    `json:"model,omitempty"`
	Running   bool      `json:"running"`
	StartedAt time.Time `json:"started_at,omitzero"`
	Lines     []string  `json:"lines"`
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	n := logsDefaultLines
	if v := r.URL.Query().Get("n"); v != "" {
		parsed, err := strconv.Atoi(v)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "n must be a positive number of lines")
			return
		}
		n = min(parsed, logsMaxLines)
	}

	if r.URL.Query().Get("follow") != "" {
		s.streamLogs(w, r, n)
		return
	}

	resp := logsResponse{Lines: []string{}}
	if inst := s.Super.Last(); inst != nil {
		resp.Model = inst.Runtime().Model
		resp.Running = inst.Running()
		resp.StartedAt = inst.StartedAt()
		if tail := inst.Log(n); tail != "" {
			resp.Lines = strings.Split(tail, "\n")
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) streamLogs(w http.ResponseWriter, r *http.Request, n int) {
	flusher, streaming := w.(http.Flusher)

	inst := s.Super.Last()
	if inst == nil {
		inst = s.Super.WaitLast(r.Context())
		if inst == nil {
			return
		}
	}

	tail, lines, unsubscribe := inst.Subscribe(n)
	defer unsubscribe()

	resp := logsResponse{
		Model:     inst.Runtime().Model,
		Running:   inst.Running(),
		StartedAt: inst.StartedAt(),
		Lines:     tail,
	}
	enc := json.NewEncoder(w)
	_ = enc.Encode(resp)
	if streaming {
		flusher.Flush()
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case line, ok := <-lines:
			if !ok {
				return
			}
			_ = enc.Encode(logsResponse{Lines: []string{line}})
			if streaming {
				flusher.Flush()
			}
		}
	}
}
