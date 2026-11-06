package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestPullBarDrawsAndEndsTheLine(t *testing.T) {
	var buf bytes.Buffer
	bar := newPullBar(&buf, func() int { return 80 })("model.gguf.part", 4<<30)
	bar.Set(1 << 30)
	bar.Set(4 << 30)
	bar.Close()

	out := buf.String()
	last := out[strings.LastIndex(out, "\r\x1b[2K")+len("\r\x1b[2K"):]
	if !strings.HasPrefix(last, "model.gguf [") || !strings.Contains(last, "100%  4.0 GiB / 4.0 GiB") {
		t.Errorf("final line %q", last)
	}
	if strings.Contains(last, "░") {
		t.Errorf("finished bar not full: %q", last)
	}
	if !strings.HasSuffix(out, "\n") {
		t.Errorf("close left the line open: %q", out)
	}
	if n := len([]rune(strings.TrimSuffix(last, "\n"))); n > 80 {
		t.Errorf("line is %d runes wide", n)
	}
}

func TestPullBarNarrowTerminalDropsName(t *testing.T) {
	var buf bytes.Buffer
	bar := newPullBar(&buf, func() int { return 50 })("a-very-long-model-name-UD-Q4_K_XL.gguf.part", 4<<30)
	bar.Set(2 << 30)
	if out := buf.String(); strings.Contains(out, "a-very-long") || !strings.Contains(out, " 50%") {
		t.Errorf("narrow line %q", out)
	}
}
