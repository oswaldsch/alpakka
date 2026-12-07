package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ollama/ollama/api"

	"github.com/oswaldsch/alpakka/internal/config"
	"github.com/oswaldsch/alpakka/internal/store"
	"github.com/oswaldsch/alpakka/internal/supervisor"
)

const Version = "0.32.0"

type Server struct {
	Store  *store.Store
	Config config.Config
	Super  *supervisor.Supervisor
	Logger *log.Logger

	loadMu sync.Mutex
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/", s.handleRoot)
	mux.HandleFunc("GET /api/version", s.handleVersion)
	mux.HandleFunc("GET /api/tags", s.handleTags)
	mux.HandleFunc("POST /api/show", s.handleShow)
	mux.HandleFunc("GET /api/ps", s.handlePS)
	mux.HandleFunc("POST /api/chat", s.handleChat)
	mux.HandleFunc("POST /api/generate", s.handleGenerate)
	mux.HandleFunc("POST /api/embed", s.handleEmbed)
	mux.HandleFunc("POST /api/embeddings", s.handleEmbeddings)

	mux.HandleFunc("/v1/chat/completions", s.handleOpenAI)
	mux.HandleFunc("/v1/completions", s.handleOpenAI)
	mux.HandleFunc("/v1/embeddings", s.handleOpenAI)
	mux.HandleFunc("/v1/messages", s.handleOpenAI)
	mux.HandleFunc("/v1/messages/count_tokens", s.handleOpenAI)
	mux.HandleFunc("GET /v1/models", s.handleOpenAIModels)

	mux.HandleFunc("POST /alpakka/bench", s.handleBench)
	mux.HandleFunc("POST /alpakka/unload", s.handleUnload)
	mux.HandleFunc("GET /alpakka/logs", s.handleLogs)

	for _, p := range []string{"/api/pull", "/api/create", "/api/push", "/api/copy", "/api/delete"} {
		mux.HandleFunc(p, s.handleUnsupported)
	}

	return s.logRequests(s.withCORS(mux))
}

var localHosts = []string{"localhost", "127.0.0.1", "0.0.0.0", "::1"}

var appSchemes = []string{"app", "file", "tauri", "vscode-webview",
	"vscode-file", "moz-extension", "chrome-extension", "safari-web-extension"}

func (s *Server) originAllowed(origin string) bool {
	if origin == "" {
		return false
	}
	if configured := s.Config.Server.Origins; len(configured) > 0 {
		for _, o := range configured {
			if o == "*" || strings.EqualFold(o, origin) {
				return true
			}
		}
		return false
	}

	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	for _, scheme := range appSchemes {
		if strings.EqualFold(u.Scheme, scheme) {
			return true
		}
	}
	host := u.Hostname()
	for _, h := range localHosts {
		if strings.EqualFold(host, h) {
			return true
		}
	}
	return false
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// vary must be set even for disallowed origins, or a cache can serve one origin's answer to another
		h.Add("Vary", "Origin")

		if origin := r.Header.Get("Origin"); s.originAllowed(origin) {
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Allow-Methods", "GET, POST, HEAD, OPTIONS")
			h.Set("Access-Control-Allow-Headers",
				"Content-Type, Authorization, Accept, User-Agent, X-Requested-With, X-Stainless-Lang, "+
					"anthropic-version, anthropic-beta, x-api-key, anthropic-dangerous-direct-browser-access")
			h.Set("Access-Control-Max-Age", "86400")
		}

		// the mux answers an OPTIONS preflight with 405, so OPTIONS must be answered here
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) logf(format string, args ...any) {
	if s.Logger != nil {
		s.Logger.Printf(format, args...)
	}
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		if r.URL.Path != "/api/ps" && r.URL.Path != "/api/tags" {
			s.logf("%s %s (%s)", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
		}
	})
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		writeError(w, http.StatusNotFound, "not found: "+r.URL.Path)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(w, "Ollama is running")
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"version": Version})
}

func (s *Server) handleUnsupported(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotImplemented, fmt.Sprintf(
		"alpakka does not implement %s: its model store is read-only over HTTP. "+
			"Use `alpakka pull` or `ollama pull` to add a model, then request it here",
		r.URL.Path))
}

func (s *Server) handleTags(w http.ResponseWriter, r *http.Request) {
	models, err := s.Store.List()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp := api.ListResponse{Models: make([]api.ListModelResponse, 0, len(models))}
	for i := range models {
		resp.Models = append(resp.Models, models[i].ListResponse())
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleShow(w http.ResponseWriter, r *http.Request) {
	var req api.ShowRequest
	if !decode(w, r, &req) {
		return
	}
	name := req.Model
	if name == "" {
		name = req.Name
	}
	m, err := s.Store.Get(name)
	if err != nil {
		writeModelNotFound(w, name)
		return
	}

	resp := api.ShowResponse{
		Template:     m.Template,
		Details:      m.Details(),
		Capabilities: m.Capabilities(),
		ModifiedAt:   m.ModifiedAt,
		ModelInfo:    map[string]any{},
	}
	resp.Modelfile = modelfile(m)
	if f, err := m.GGUF(); err == nil {
		resp.ModelInfo = modelInfo(f)
	}
	writeJSON(w, http.StatusOK, resp)
}

type psModel struct {
	api.ProcessModelResponse
	Alpakka psDetail `json:"alpakka"`
}

type psDetail struct {
	Runtime   config.Runtime `json:"runtime"`
	Fit       benchFit       `json:"fit"`
	StartedAt time.Time      `json:"started_at"`
	UptimeMS  float64        `json:"uptime_ms"`
	Busy      bool           `json:"busy"`
	Status    psStatus       `json:"status"`
}

type psResponse struct {
	Models []psModel `json:"models"`
}

type psStatus struct {
	Phase     string  `json:"phase"`
	PromptTPS float64 `json:"prompt_tok_sec"`
	DecodeTPS float64 `json:"decode_tok_sec"`
}

func (s *Server) handlePS(w http.ResponseWriter, r *http.Request) {
	resp := psResponse{Models: []psModel{}}

	if inst := s.Super.Current(); inst != nil {
		rt := inst.Runtime()
		entry := api.ProcessModelResponse{
			Name:          rt.Model,
			Model:         rt.Model,
			ExpiresAt:     inst.ExpiresAt(),
			ContextLength: rt.NumCtx,
		}
		if m, err := s.Store.Get(rt.Model); err == nil {
			entry.Digest = m.Digest
			entry.Size = m.Size
			entry.Details = m.Details()
			// weights alone understate VRAM by GBs at 32k with q8_0 KV, so add the reported KV buffer
			entry.SizeVRAM = m.Size + int64(inst.Fit().KVBufferMiB*1024*1024)
		}
		resp.Models = append(resp.Models, psModel{
			ProcessModelResponse: entry,
			Alpakka: psDetail{
				Runtime:   rt,
				Fit:       fitOf(inst.Fit()),
				StartedAt: inst.StartedAt(),
				UptimeMS:  msOf(time.Since(inst.StartedAt())),
				Busy:      inst.Busy(),
				Status:    statusOf(inst.Status()),
			},
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) resolve(ctx context.Context, name string, opts map[string]any, keepAlive *api.Duration,
	forEmbedding, reuseResident bool) (*supervisor.Instance, config.Profile, time.Duration, error) {

	m, err := s.Store.Get(name)
	if err != nil {
		return nil, config.Profile{}, 0, errModelNotFound{name}
	}

	profile := s.Config.ForModel(m.Name)
	profile, err = config.Apply(profile, opts)
	if err != nil {
		return nil, profile, 0, errBadRequest{err}
	}
	if err := config.ValidateReasoningEffort(profile.ReasoningEffort, m.Architecture()); err != nil {
		return nil, profile, 0, errBadRequest{err}
	}

	// ollama embeds with any model, so a chat model asked to embed reloads as an embedding process
	rt := profile.Runtime(m.Name, m.ModelPath, m.ProjectorPath, forEmbedding || m.IsEmbedding())
	if rt.Embedding && rt.Pooling == "" && !m.DeclaresPooling() {
		// llama.cpp's OpenAI endpoint rejects pooling "none", which causal models default to, so use last
		rt.Pooling = "last"
	}
	if rt.Embedding {
		// llama.cpp refuses an embedding load with num_ctx above its trained context under --fit off
		if trained := m.TrainedContext(); trained > 0 && rt.NumCtx > trained {
			s.logf("%s: num_ctx %d exceeds the model's trained %d, using %d",
				m.Name, rt.NumCtx, trained, trained)
			rt.NumCtx = trained
		}
	}

	if reuseResident {
		if inst := s.Super.AcquireIfModel(ctx, rt.Model, rt.Embedding); inst != nil {
			return inst, profile, 0, nil
		}
	}

	s.loadMu.Lock()
	defer s.loadMu.Unlock()

	start := time.Now()
	inst, err := s.Super.Ensure(ctx, rt)
	if err != nil {
		return nil, profile, 0, err
	}
	load := time.Since(start)

	keep := profile.KeepAliveDuration()
	if keepAlive != nil {
		keep = keepAlive.Duration
	}
	inst.Touch(keep)

	return inst, profile, load, nil
}

type errModelNotFound struct{ name string }

func (e errModelNotFound) Error() string {
	return fmt.Sprintf("model %q not found", e.name)
}

type errBadRequest struct{ err error }

func (e errBadRequest) Error() string { return e.err.Error() }

func writeResolveError(w http.ResponseWriter, name string, err error) {
	var nf errModelNotFound
	var bad errBadRequest
	switch {
	case errors.As(err, &nf):
		writeModelNotFound(w, name)
	case errors.As(err, &bad):
		writeError(w, http.StatusBadRequest, bad.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func writeModelNotFound(w http.ResponseWriter, name string) {
	writeError(w, http.StatusNotFound, fmt.Sprintf("model '%s' not found", name))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	return true
}

func statusOf(st supervisor.Status) psStatus {
	ps := psStatus{Phase: st.Phase.String()}
	ps.PromptTPS = st.PromptTPS
	ps.DecodeTPS = st.DecodeTPS
	return ps
}

func metricsTPS(m api.Metrics) (prompt, decode float64) {
	prompt = rate(m.PromptEvalCount, m.PromptEvalDuration)
	decode = rate(m.EvalCount, m.EvalDuration)
	return
}
