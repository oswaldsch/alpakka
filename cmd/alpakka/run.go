package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/ollama/ollama/api"

	"github.com/oswaldsch/alpakka/internal/translate"
)

const runUsage = `alpakka run [flags] <model> [prompt...]

With a prompt, or one piped on stdin, answers it and exits; given both, the
piped text follows the prompt. Otherwise starts a chat: /clear forgets the
conversation, /verbose toggles the stats, /last prints the last reasoning,
/bye or Ctrl-D leaves, and Ctrl-C stops an answer without leaving.

On a terminal, the wait for the first token shows as a spinner and the
model's reasoning is collapsed into one summary line. Click its "read" link
to open the full text. -thinking=stream prints the reasoning as it is
generated, and -plain drops the spinner and dim text.

Flags go before the model.
`

func runModel(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	host := hostFlags(fs)
	opts := optionFlags{}
	fs.Var(opts, "o", "an option as key=value, repeatable: -o reasoning_effort=low -o num_ctx=65536")
	var (
		system       = fs.String("system", "", "system prompt")
		keepAlive    = fs.String("keepalive", "", "how long the model stays loaded afterwards, e.g. 30m, or 0 to unload")
		verbose      = fs.Bool("verbose", false, "print token counts and rates after each answer")
		hideThinking = fs.Bool("hide-thinking", false, "leave the model's reasoning out")
		think        = fs.String("thinking", "", "the model's reasoning: collapsed, the default on a terminal, stream, or hide")
		plain        = fs.Bool("plain", false, "no spinner, dim text or links, even on a terminal")
	)
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), runUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		fs.Usage()
		return fmt.Errorf("run needs a model")
	}
	addr, err := host()
	if err != nil {
		return err
	}
	mode, err := resolveThinking(*think, *hideThinking, stderrOnTerminal())
	if err != nil {
		return err
	}

	c := &chatSession{
		host:      addr,
		model:     fs.Arg(0),
		options:   opts,
		out:       os.Stdout,
		meta:      os.Stderr,
		verbose:   *verbose,
		thinkMode: mode,
		fancy:     !*plain && stderrOnTerminal(),
	}
	if mode == "stream" {
		c.thinking = os.Stderr
	}
	if *keepAlive != "" {
		d, err := time.ParseDuration(*keepAlive)
		if err != nil {
			return fmt.Errorf("-keepalive: %w", err)
		}
		c.keepAlive = &api.Duration{Duration: d}
	}
	if *system != "" {
		c.history = []api.Message{{Role: "system", Content: *system}}
	}

	prompt := strings.Join(fs.Args()[1:], " ")
	if !onTerminal() {
		in, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		prompt = joinPrompt(prompt, string(in))
		if prompt == "" {
			return fmt.Errorf("no prompt given and nothing on stdin")
		}
	}
	if prompt != "" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return c.turn(ctx, prompt)
	}
	return c.repl(os.Stdin)
}

func resolveThinking(flag string, hide, tty bool) (string, error) {
	mode := flag
	if mode == "" {
		switch {
		case hide:
			mode = "hide"
		case tty:
			mode = "collapsed"
		default:
			mode = "stream"
		}
	}
	switch mode {
	case "collapsed", "stream", "hide":
		return mode, nil
	default:
		return "", fmt.Errorf("-thinking %q: expected collapsed, stream or hide", mode)
	}
}

func joinPrompt(arg, stdin string) string {
	stdin = strings.TrimSpace(stdin)
	switch {
	case arg == "":
		return stdin
	case stdin == "":
		return arg
	default:
		return arg + "\n\n" + stdin
	}
}

type chatSession struct {
	host      string
	model     string
	options   map[string]any
	keepAlive *api.Duration
	history   []api.Message

	out      io.Writer
	thinking io.Writer
	meta     io.Writer
	verbose  bool

	thinkMode   string
	fancy       bool
	lastThought string
	thoughtDir  string
}

func (c *chatSession) repl(in io.Reader) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for {
		fmt.Fprint(c.meta, ">>> ")
		if !scanner.Scan() {
			fmt.Fprintln(c.meta)
			return scanner.Err()
		}
		line := strings.TrimSpace(scanner.Text())
		switch line {
		case "":
			continue
		case "/bye", "/exit":
			return nil
		case "/clear":
			c.history = systemOnly(c.history)
			fmt.Fprintln(c.meta, "cleared the conversation")
			continue
		case "/verbose":
			c.verbose = !c.verbose
			fmt.Fprintln(c.meta, "verbose:", onOrOff(c.verbose))
			continue
		case "/last":
			if c.lastThought == "" {
				fmt.Fprintln(c.meta, "the model has not reasoned yet")
				continue
			}
			fmt.Fprintln(c.meta, c.dim("· reasoning"))
			fmt.Fprintln(c.meta, c.dim(c.lastThought))
			continue
		case "/?", "/help":
			fmt.Fprintln(c.meta, "/clear forgets the conversation, /verbose toggles the stats, /last prints the last reasoning, /bye leaves")
			continue
		}

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		err := c.turn(ctx, line)
		stop()
		switch {
		case errors.Is(err, context.Canceled):
			fmt.Fprintln(c.meta, "\n(stopped)")
		case err != nil:
			fmt.Fprintln(c.meta, "error:", err)
		}
	}
}

func onOrOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func systemOnly(history []api.Message) []api.Message {
	if len(history) > 0 && history[0].Role == "system" {
		return history[:1]
	}
	return nil
}

func (c *chatSession) dim(s string) string {
	if !c.fancy {
		return s
	}
	return "\x1b[2m" + s + "\x1b[0m"
}

func (c *chatSession) turn(ctx context.Context, prompt string) error {
	messages := append(c.history[:len(c.history):len(c.history)], api.Message{Role: "user", Content: prompt})
	stream := true
	req := &api.ChatRequest{
		Model:     c.model,
		Messages:  messages,
		Stream:    &stream,
		Options:   c.options,
		KeepAlive: c.keepAlive,
	}

	sp := newSpinner(c.meta)
	if c.fancy {
		sp.start(c.spinnerLabel())
	}
	turnStart := time.Now()

	var answer, thought strings.Builder
	var final translate.ChatResponse
	sawThinking, thoughtOpen, thoughtShown := false, false, false
	err := c.chat(ctx, req, func(r translate.ChatResponse) error {
		if r.Message.Thinking != "" {
			sawThinking = true
			thought.WriteString(r.Message.Thinking)
			if c.thinkMode == "stream" && c.thinking != nil {
				sp.settle()
				if !thoughtOpen {
					fmt.Fprintln(c.thinking, c.dim("· reasoning"))
					thoughtOpen = true
				}
				fmt.Fprint(c.thinking, r.Message.Thinking)
			} else {
				sp.setLabel("thinking…")
			}
		}
		if r.Message.Content != "" {
			sp.settle()
			if c.thinkMode == "stream" && thoughtOpen {
				fmt.Fprint(c.thinking, "\n\n")
				thoughtOpen = false
			}
			if c.thinkMode == "collapsed" && sawThinking && !thoughtShown {
				thoughtShown = true
				c.printThoughtSummary(thought.String(), time.Since(turnStart))
			}
			fmt.Fprint(c.out, r.Message.Content)
			answer.WriteString(r.Message.Content)
		}
		if r.Done {
			final = r
		}
		return nil
	})
	sp.settle()
	if c.thinkMode == "collapsed" && sawThinking && !thoughtShown {
		c.printThoughtSummary(thought.String(), time.Since(turnStart))
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(c.out)
	if !final.Done {
		return fmt.Errorf("the response was cut off before it finished")
	}
	if c.verbose {
		fmt.Fprintln(c.meta, stats(final.Metrics, final.Draft))
	}
	c.lastThought = thought.String()
	c.history = append(messages, api.Message{Role: "assistant", Content: answer.String()})
	return nil
}

// ollama's api.Client decodes into its own type and drops the draft counts
func (c *chatSession) chat(ctx context.Context, req *api.ChatRequest, fn func(translate.ChatResponse) error) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+c.host+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return decodeResponse(resp, "/api/chat", nil)
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var r struct {
			translate.ChatResponse
			Error string `json:"error"`
		}
		switch err := dec.Decode(&r); {
		case err == io.EOF:
			return nil
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			return err
		case r.Error != "":
			return errors.New(r.Error)
		}
		if err := fn(r.ChatResponse); err != nil {
			return err
		}
	}
}

func (c *chatSession) printThoughtSummary(thought string, d time.Duration) {
	line := fmt.Sprintf("· thinking · %s · %d words", d.Round(time.Second), len(strings.Fields(thought)))
	if c.fancy {
		if path, err := c.thoughtFile(thought); err == nil {
			line += " · " + osc8(fileURI(path), "read")
		}
	}
	fmt.Fprintln(c.meta, c.dim(line))
}

func (c *chatSession) thoughtFile(thought string) (string, error) {
	dir := c.thoughtDir
	if dir == "" {
		dir = os.TempDir()
	}
	f, err := os.CreateTemp(dir, "alpakka-thinking-*.txt")
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(thought); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), f.Close()
}

func (c *chatSession) spinnerLabel() string {
	client := http.Client{Timeout: 500 * time.Millisecond}
	resp, err := client.Get("http://" + c.host + "/api/ps")
	if err != nil {
		return "loading " + c.model
	}
	defer resp.Body.Close()
	var ps psResponse
	if decodeResponse(resp, "/api/ps", &ps) != nil || !isLoaded(ps, c.model) {
		return "loading " + c.model
	}
	return "thinking…"
}

func isLoaded(resp psResponse, model string) bool {
	for _, m := range resp.Models {
		if m.Name == model || strings.HasPrefix(m.Name, model+":") {
			return true
		}
	}
	return false
}

func osc8(uri, text string) string {
	return "\x1b]8;;" + uri + "\x1b\\" + text + "\x1b]8;;\x1b\\"
}

func fileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: path}).String()
}

var spinFrames = [10]string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

type spinner struct {
	w        io.Writer
	interval time.Duration
	mu       sync.Mutex
	label    string
	active   bool
	drew     bool
	stop     chan struct{}
}

func newSpinner(w io.Writer) *spinner {
	return &spinner{w: w, interval: 100 * time.Millisecond, stop: make(chan struct{})}
}

func (s *spinner) start(label string) {
	s.mu.Lock()
	s.label = label
	s.active = true
	s.mu.Unlock()
	go func() {
		t := time.NewTicker(s.interval)
		defer t.Stop()
		start := time.Now()
		for i := 0; ; i = (i + 1) % len(spinFrames) {
			select {
			case <-s.stop:
				return
			case now := <-t.C:
				s.draw(i, now.Sub(start))
			}
		}
	}()
}

func (s *spinner) setLabel(l string) {
	s.mu.Lock()
	s.label = l
	s.mu.Unlock()
}

func (s *spinner) draw(i int, elapsed time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active {
		return
	}
	fmt.Fprintf(s.w, "\r\x1b[2K%s %s · %s", spinFrames[i%len(spinFrames)], s.label, elapsed.Round(time.Second))
	s.drew = true
}

func (s *spinner) settle() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active {
		s.active = false
		close(s.stop)
	}
	if s.drew {
		fmt.Fprint(s.w, "\r\x1b[2K")
		s.drew = false
	}
}

func stats(m api.Metrics, d translate.Draft) string {
	s := fmt.Sprintf("prompt %d tokens, %s · decode %d tokens, %s",
		m.PromptEvalCount, perSecond(m.PromptEvalCount, m.PromptEvalDuration),
		m.EvalCount, perSecond(m.EvalCount, m.EvalDuration))
	if m.LoadDuration > 0 {
		s += " · load " + m.LoadDuration.Round(time.Millisecond).String()
	}
	if m.TotalDuration > 0 {
		s += " · total " + m.TotalDuration.Round(time.Millisecond).String()
	}
	if d.DraftN > 0 {
		s += fmt.Sprintf(" · drafts %d/%d accepted", d.DraftNAccepted, d.DraftN)
	}
	return s
}

func perSecond(n int, d time.Duration) string {
	if d <= 0 {
		return "- tokens/s"
	}
	return fmt.Sprintf("%.2f tokens/s", float64(n)/d.Seconds())
}

type optionFlags map[string]any

func (o optionFlags) String() string {
	b, _ := json.Marshal(map[string]any(o))
	return string(b)
}

func (o optionFlags) Set(s string) error {
	k, v, ok := strings.Cut(s, "=")
	if !ok || k == "" {
		return fmt.Errorf("%q: want key=value", s)
	}
	var parsed any
	if err := json.Unmarshal([]byte(v), &parsed); err != nil {
		parsed = v
	}
	o[k] = parsed
	return nil
}
