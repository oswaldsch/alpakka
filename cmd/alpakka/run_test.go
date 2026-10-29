package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ollama/ollama/api"

	"github.com/oswaldsch/alpakka/internal/translate"
)

func TestResolveThinking(t *testing.T) {
	cases := []struct {
		flag, want string
		hide, tty  bool
		err        bool
	}{
		{"", "collapsed", false, true, false},
		{"", "stream", false, false, false},
		{"", "hide", true, true, false},
		{"stream", "stream", true, true, false}, // -thinking wins over -hide-thinking
		{"hide", "hide", false, false, false},
		{"collapsed", "collapsed", false, false, false},
		{"nope", "", false, true, true},
	}
	for _, c := range cases {
		got, err := resolveThinking(c.flag, c.hide, c.tty)
		if c.err != (err != nil) || got != c.want {
			t.Errorf("resolveThinking(%q, %t, %t) = %q, %v; want %q", c.flag, c.hide, c.tty, got, err, c.want)
		}
	}
}

func TestSpinnerDrawsAndSettlesOnce(t *testing.T) {
	var buf bytes.Buffer
	sp := newSpinner(&buf)
	sp.interval = time.Hour // the test drives draw by hand
	sp.start("thinking…")
	sp.draw(0, 12*time.Second)
	sp.draw(1, 12*time.Second)
	want := "\r\x1b[2K⠋ thinking… · 12s" + "\r\x1b[2K⠙ thinking… · 12s"
	if buf.String() != want {
		t.Errorf("frames = %q, want %q", buf.String(), want)
	}
	sp.settle()
	want += "\r\x1b[2K"
	sp.settle()
	sp.draw(2, time.Second) // quiet after settle
	if buf.String() != want {
		t.Errorf("after settle = %q, want %q", buf.String(), want)
	}
}

func TestSpinnerSettlesSilentlyWhenUndrawn(t *testing.T) {
	var buf bytes.Buffer
	sp := newSpinner(&buf)
	sp.interval = time.Hour
	sp.start("loading m")
	sp.settle()
	if buf.String() != "" {
		t.Errorf("settled spinner wrote %q", buf.String())
	}
}

func TestChatTurnCollapsesThinking(t *testing.T) {
	host := fakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ps" {
			w.Write([]byte(`{"models":[{"name":"m:1"}]}`))
			return
		}
		enc := json.NewEncoder(w)
		enc.Encode(api.ChatResponse{Message: api.Message{Thinking: "let me think"}})
		enc.Encode(api.ChatResponse{Message: api.Message{Content: "hi"}})
		enc.Encode(api.ChatResponse{Done: true})
	})
	var out, meta bytes.Buffer
	c := &chatSession{
		host:       host,
		model:      "m",
		out:        &out,
		meta:       &meta,
		thinkMode:  "collapsed",
		fancy:      true,
		thoughtDir: t.TempDir(),
	}
	if err := c.turn(t.Context(), "hi"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "hi\n" {
		t.Errorf("stdout = %q, want only the answer", out.String())
	}
	// The reasoning is not streamed; it is one dimmed summary line with a link to the full text.
	if !strings.Contains(meta.String(), "\x1b[2m· thinking · ") || !strings.Contains(meta.String(), "read") {
		t.Errorf("meta = %q", meta.String())
	}
	uri, ok := linkIn(meta.String())
	if !ok {
		t.Fatalf("no OSC 8 link in %q", meta.String())
	}
	u, err := url.Parse(uri)
	if err != nil {
		t.Fatalf("uri %q: %v", uri, err)
	}
	got, err := os.ReadFile(u.Path)
	if err != nil {
		t.Fatalf("the linked file %q: %v", u.Path, err)
	}
	if string(got) != "let me think" {
		t.Errorf("file = %q", string(got))
	}
	if c.lastThought != "let me think" {
		t.Errorf("lastThought = %q", c.lastThought)
	}
}

// linkIn pulls the URI out of an OSC 8 link in s.
func linkIn(s string) (string, bool) {
	i := strings.Index(s, "\x1b]8;;")
	if i < 0 {
		return "", false
	}
	j := strings.Index(s[i:], "\x1b\\")
	return s[i+7 : i+j], true
}

// A model that reasons and answers nothing still gets its summary line.
func TestChatTurnCollapsesThinkingOnlyAnswer(t *testing.T) {
	host := fakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ps" {
			w.Write([]byte(`{"models":[]}`))
			return
		}
		enc := json.NewEncoder(w)
		enc.Encode(api.ChatResponse{Message: api.Message{Thinking: "pondering"}})
		enc.Encode(api.ChatResponse{Done: true})
	})
	var out, meta bytes.Buffer
	c := &chatSession{
		host:      host,
		model:     "m",
		out:       &out,
		meta:      &meta,
		thinkMode: "collapsed",
		fancy:     true,
	}
	if err := c.turn(t.Context(), "hi"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "\n" {
		t.Errorf("stdout = %q", out.String())
	}
	if !strings.Contains(meta.String(), "· thinking · ") {
		t.Errorf("meta = %q", meta.String())
	}
	if c.lastThought != "pondering" {
		t.Errorf("lastThought = %q", c.lastThought)
	}
}

func TestIsLoaded(t *testing.T) {
	resp := psResponse{Models: []psEntry{
		{ProcessModelResponse: api.ProcessModelResponse{Name: "qwen3.8-27b:q3-k-xl"}},
	}}
	for model, want := range map[string]bool{
		"qwen3.8-27b:q3-k-xl": true,
		"qwen3.8-27b":         true,
		"qwen3.8":             false,
		"other":               false,
	} {
		if got := isLoaded(resp, model); got != want {
			t.Errorf("isLoaded(%q) = %t, want %t", model, got, want)
		}
	}
}

func TestOsc8AndFileURI(t *testing.T) {
	if got, want := osc8("file:///tmp/a.txt", "read"), "\x1b]8;;file:///tmp/a.txt\x1b\\read\x1b]8;;\x1b\\"; got != want {
		t.Errorf("osc8 = %q, want %q", got, want)
	}
	if got, want := fileURI("/tmp/a b.txt"), "file:///tmp/a%20b.txt"; got != want {
		t.Errorf("fileURI = %q, want %q", got, want)
	}
}

func TestStatsIncludeLoadAndTotal(t *testing.T) {
	m := api.Metrics{
		PromptEvalCount: 10, PromptEvalDuration: time.Second,
		EvalCount: 30, EvalDuration: time.Second,
		LoadDuration: 500 * time.Millisecond, TotalDuration: 5 * time.Second,
	}
	want := "prompt 10 tokens, 10.00 tokens/s · decode 30 tokens, 30.00 tokens/s · load 500ms · total 5s"
	if got := stats(m, translate.Draft{}); got != want {
		t.Errorf("stats = %q, want %q", got, want)
	}
	if got := stats(m, translate.Draft{DraftN: 30, DraftNAccepted: 26}); got != want+" · drafts 26/30 accepted" {
		t.Errorf("stats with drafts = %q", got)
	}
}

func TestDimWrapsOnlyWhenFancy(t *testing.T) {
	c := &chatSession{}
	if got := c.dim("x"); got != "x" {
		t.Errorf("dim without fancy = %q", got)
	}
	c.fancy = true
	if got, want := c.dim("x"), "\x1b[2mx\x1b[0m"; got != want {
		t.Errorf("dim = %q, want %q", got, want)
	}
}

func TestReplTogglesAndLastThought(t *testing.T) {
	var meta bytes.Buffer
	c := &chatSession{meta: &meta, fancy: true, lastThought: "pondering"}
	in := strings.NewReader("/last\n/verbose\n/verbose\n/bye\n")
	if err := c.repl(in); err != nil {
		t.Fatal(err)
	}
	want := ">>> " + c.dim("· reasoning") + "\n" + c.dim("pondering") + "\n>>> verbose: on\n>>> verbose: off\n>>> "
	if !strings.HasPrefix(meta.String(), want) {
		t.Errorf("meta = %q, want prefix %q", meta.String(), want)
	}
}

func TestReplLastWithoutThinking(t *testing.T) {
	var meta bytes.Buffer
	c := &chatSession{meta: &meta}
	in := strings.NewReader("/last\n/bye\n")
	if err := c.repl(in); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(meta.String(), "the model has not reasoned yet") {
		t.Errorf("meta = %q", meta.String())
	}
}
