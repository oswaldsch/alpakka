package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ollama/ollama/api"

	"github.com/oswaldsch/alpakka/internal/config"
	"github.com/oswaldsch/alpakka/internal/translate"
)

func (s *Server) handleOpenAI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, 256<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "reading request body: "+err.Error())
		return
	}

	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	name := rawString(body["model"])
	if name == "" {
		writeError(w, http.StatusBadRequest, "model is required")
		return
	}

	inst, profile, _, err := s.resolve(r.Context(), name, optionsFrom(body), keepAliveFrom(body),
		r.URL.Path == "/v1/embeddings", r.URL.Path == "/v1/messages/count_tokens")
	if err != nil {
		writeOpenAIResolveError(w, name, err)
		return
	}
	defer inst.Release()

	body["model"] = toRaw(inst.Runtime().Model)
	applyProfileToOpenAI(body, profile, r.URL.Path)
	if strings.HasPrefix(r.URL.Path, "/v1/messages") {
		relabelLateSystemMessages(body)
	}
	delete(body, "keep_alive")

	patched, err := json.Marshal(body)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		inst.BaseURL()+r.URL.Path, bytes.NewReader(patched))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if accept := r.Header.Get("Accept"); accept != "" {
		req.Header.Set("Accept", accept)
	}

	resp, err := upstream.Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()

	for k, vs := range resp.Header {
		// browsers reject a duplicated Access-Control-Allow-Origin, so drop llama-server's CORS headers
		if strings.HasPrefix(strings.ToLower(k), "access-control-") {
			continue
		}
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	streamCopy(w, resp.Body)
}

func streamCopy(w http.ResponseWriter, r io.Reader) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		_, _ = io.Copy(w, r)
		return
	}
	buf := make([]byte, 16*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			flusher.Flush()
		}
		if err != nil {
			return
		}
	}
}

func applyProfileToOpenAI(body map[string]json.RawMessage, p config.Profile, path string) {
	if p.ReasoningEffort != nil {
		var kwargs map[string]any
		_ = json.Unmarshal(body["chat_template_kwargs"], &kwargs)
		if kwargs == nil {
			kwargs = map[string]any{}
		}
		_, hasEffort := kwargs["reasoning_effort"]
		_, hasThinking := kwargs["enable_thinking"]
		if !hasEffort && !hasThinking {
			translate.SetReasoningEffort(kwargs, *p.ReasoningEffort)
		}
		body["chat_template_kwargs"] = toRaw(kwargs)
	}
	setIfAbsent(body, "temperature", p.Temperature)
	setIfAbsent(body, "top_p", p.TopP)
	setIfAbsent(body, "top_k", p.TopK)
	setIfAbsent(body, "min_p", p.MinP)
	setIfAbsent(body, "seed", p.Seed)

	if rawBool(body["stream"]) && !strings.HasPrefix(path, "/v1/messages") {
		if _, ok := body["stream_options"]; !ok {
			body["stream_options"] = toRaw(map[string]any{"include_usage": true})
		}
	}
}

// qwen templates raise on a system message after the first turn, so late ones are relabelled
func relabelLateSystemMessages(body map[string]json.RawMessage) {
	var msgs []map[string]json.RawMessage
	if err := json.Unmarshal(body["messages"], &msgs); err != nil {
		return
	}
	changed, leading := false, true
	for _, m := range msgs {
		role := rawString(m["role"])
		if role != "system" && role != "developer" {
			leading = false
			continue
		}
		if !leading {
			m["role"] = toRaw("user")
			changed = true
		}
	}
	if changed {
		body["messages"] = toRaw(msgs)
	}
}

func setIfAbsent[T any](body map[string]json.RawMessage, key string, v *T) {
	if v == nil {
		return
	}
	if _, ok := body[key]; ok {
		return
	}
	body[key] = toRaw(*v)
}

func optionsFrom(body map[string]json.RawMessage) map[string]any {
	raw, ok := body["options"]
	if !ok {
		return nil
	}
	var opts map[string]any
	if err := json.Unmarshal(raw, &opts); err != nil || opts == nil {
		return nil
	}
	delete(body, "options")
	return opts
}

func keepAliveFrom(body map[string]json.RawMessage) *api.Duration {
	var v any
	if err := json.Unmarshal(body["keep_alive"], &v); err != nil {
		return nil
	}
	switch v := v.(type) {
	case string:
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil
		}
		return &api.Duration{Duration: d}
	case float64:
		return &api.Duration{Duration: time.Duration(v) * time.Second}
	}
	return nil
}

func rawString(v json.RawMessage) string {
	var s string
	_ = json.Unmarshal(v, &s)
	return s
}

func rawBool(v json.RawMessage) bool {
	var b bool
	_ = json.Unmarshal(v, &b)
	return b
}

func toRaw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func writeOpenAIResolveError(w http.ResponseWriter, name string, err error) {
	var nf errModelNotFound
	var bad errBadRequest
	status, msg := http.StatusInternalServerError, err.Error()
	switch {
	case errors.As(err, &nf):
		status, msg = http.StatusNotFound, "model '"+name+"' not found"
	case errors.As(err, &bad):
		status = http.StatusBadRequest
	}
	writeJSON(w, status, map[string]any{
		"error": map[string]any{"message": msg, "type": "invalid_request_error"},
	})
}

func (s *Server) handleOpenAIModels(w http.ResponseWriter, r *http.Request) {
	models, err := s.Store.List()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	data := make([]map[string]any, 0, len(models))
	for _, m := range models {
		data = append(data, map[string]any{
			"id":       m.Name,
			"object":   "model",
			"created":  m.ModifiedAt.Unix(),
			"owned_by": "alpakka",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}
