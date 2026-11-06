package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/oswaldsch/alpakka/internal/hub"
)

const (
	barRedraw   = 100 * time.Millisecond
	barMinWidth = 10
)

type pullBar struct {
	w      io.Writer
	width  func() int
	name   string
	total  int64
	start  time.Time
	base   int64
	based  bool
	done   int64
	last   time.Time
	closed bool
}

func newPullBar(w io.Writer, width func() int) func(string, int64) hub.Bar {
	return func(name string, total int64) hub.Bar {
		return &pullBar{w: w, width: width, name: strings.TrimSuffix(name, ".part"), total: total, start: time.Now()}
	}
}

func (b *pullBar) Set(done int64) {
	if !b.based {
		b.base, b.based = done, true
	}
	b.done = done
	if now := time.Now(); now.Sub(b.last) >= barRedraw || (b.total > 0 && done >= b.total) {
		b.last = now
		b.draw()
	}
}

func (b *pullBar) Close() {
	if b.closed {
		return
	}
	b.closed = true
	b.draw()
	fmt.Fprint(b.w, "\n")
}

func (b *pullBar) draw() {
	elapsed := time.Since(b.start).Seconds()
	rate := 0.0
	if elapsed > 0 {
		rate = float64(b.done-b.base) / elapsed
	}

	var suffix string
	if b.total > 0 {
		suffix = fmt.Sprintf(" %3d%%  %s / %s  %s/s", b.done*100/b.total, size(b.done), size(b.total), size(int64(rate)))
		if rate > 0 && b.done < b.total {
			eta := time.Duration(float64(b.total-b.done) / rate * float64(time.Second))
			suffix += "  " + eta.Round(time.Second).String()
		}
	} else {
		suffix = fmt.Sprintf("  %s  %s/s", size(b.done), size(int64(rate)))
	}

	width := b.width()
	name := b.name
	line := name + suffix
	if b.total > 0 {
		cells := width - len([]rune(name)) - len(suffix) - 3
		if cells < barMinWidth {
			name = ""
			cells = width - len(suffix) - 2
		}
		if cells >= barMinWidth {
			filled := int(int64(cells) * b.done / b.total)
			line = "[" + strings.Repeat("█", filled) + strings.Repeat("░", cells-filled) + "]" + suffix
			if name != "" {
				line = name + " " + line
			}
		}
	}
	if r := []rune(line); len(r) > width {
		line = string(r[:width])
	}
	fmt.Fprint(b.w, "\r\x1b[2K"+line)
}

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func stderrWidth() int {
	ws, err := unix.IoctlGetWinsize(int(os.Stderr.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 {
		return 80
	}
	return int(ws.Col) - 1
}
