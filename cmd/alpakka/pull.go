package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/oswaldsch/alpakka/internal/config"
	"github.com/oswaldsch/alpakka/internal/hub"
	"github.com/oswaldsch/alpakka/internal/store"
)

const pullUsage = `alpakka pull <ref>

  https://huggingface.co/unsloth/Qwen3.8-27B-GGUF/blob/main/Qwen3.8-27B-UD-IQ3_XXS.gguf
  https://huggingface.co/unsloth/Qwen3.8-27B-GGUF/resolve/main/Qwen3.8-27B-UD-IQ3_XXS.gguf
  hf.co/unsloth/Qwen3.8-27B-GGUF/UD-IQ3_XXS
  unsloth/Qwen3.8-27B-GGUF:UD-IQ3_XXS
`

func pull(args []string) error {
	fs := flag.NewFlagSet("pull", flag.ExitOnError)
	var (
		configPath = fs.String("config", config.DefaultPath(), "path to config.toml")
		root       = fs.String("root", "", "write into this root instead of the configured one")
		force      = fs.Bool("f", false, "replace an existing tag")
		mmproj     = fs.String("mmproj", "auto", "pull the repo's projector: yes, no or auto")
		alias      bool
	)
	fs.BoolVar(&alias, "alias", false, "ask for a name to store the model under")
	fs.BoolVar(&alias, "bullshitname", false, "same as -alias")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), pullUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return fmt.Errorf("pull takes exactly one model reference")
	}

	ref, err := hub.ParseRef(fs.Arg(0))
	if err != nil {
		return err
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	dest, err := writableRoot(cfg, *root)
	if err != nil {
		return err
	}

	logger := log.New(os.Stderr, "", log.LstdFlags)
	client := hub.NewClient(logger.Printf)
	if stderrOnTerminal() {
		client.Bar = newPullBar(os.Stderr, stderrWidth)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	plan, err := client.Resolve(ctx, ref)
	if err != nil {
		return err
	}

	withProjector := false
	if plan.Projector != nil {
		withProjector, err = wantProjector(*mmproj, plan, logger)
		if err != nil {
			return err
		}
	}
	if alias {
		if plan.Name, err = askName(plan.Name); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	return client.Pull(ctx, plan, dest, withProjector, *force)
}

// An unattended pull leaves the projector out so it does not double its size.
func wantProjector(mode string, plan *hub.Plan, logger *log.Logger) (bool, error) {
	switch strings.ToLower(mode) {
	case "yes", "true":
		return true, nil
	case "no", "false":
		return false, nil
	case "auto":
	default:
		return false, fmt.Errorf("-mmproj %q: expected yes, no or auto", mode)
	}

	if !onTerminal() {
		logger.Printf("pull %s: repo has a projector (%s), pass -mmproj=yes to take it",
			plan.Repo, plan.Projector.Path)
		return false, nil
	}
	fmt.Fprintf(os.Stderr, "%s has a vision projector (%s). Pull it too? [y/N] ",
		plan.Repo, plan.Projector.Path)
	answer, err := stdin.ReadString('\n')
	if err != nil {
		return false, nil
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes", nil
}

// /dev/null is a character device, so a script would print an unseen prompt and read EOF.
func onTerminal() bool {
	return isTerminal(os.Stdin)
}

// stderrOnTerminal decides the terminal effects: they must not leak into a log file.
func stderrOnTerminal() bool {
	return isTerminal(os.Stderr)
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	target, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd())))
	return err == nil &&
		(strings.HasPrefix(target, "/dev/pts/") || strings.HasPrefix(target, "/dev/tty"))
}

var stdin = bufio.NewReader(os.Stdin)

func askName(derived string) (string, error) {
	if !onTerminal() {
		return "", fmt.Errorf("-alias needs a terminal to ask for the name")
	}
	for {
		fmt.Fprintf(os.Stderr, "Name [%s]: ", derived)
		answer, err := stdin.ReadString('\n')
		answer = strings.TrimSpace(answer)
		if answer == "" {
			if err != nil {
				return "", fmt.Errorf("no name given")
			}
			return derived, nil
		}
		if bad := checkModelName(answer); bad == nil {
			return answer, nil
		} else if err != nil {
			return "", bad
		} else {
			fmt.Fprintln(os.Stderr, bad)
		}
	}
}

func checkModelName(name string) error {
	if strings.Contains(name, ":") {
		return fmt.Errorf("%q: a colon would split off a tag", name)
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, `\`) {
			return fmt.Errorf("%q: not a usable model path", name)
		}
	}
	return nil
}

func writableRoot(cfg config.Config, override string) (string, error) {
	if override != "" {
		return override, nil
	}
	roots := cfg.Store.Roots
	if len(roots) == 0 {
		roots = store.DefaultRoots()
	}
	if len(roots) == 0 {
		return "", fmt.Errorf("no model root configured")
	}
	return roots[0], nil
}
