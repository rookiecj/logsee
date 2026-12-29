package tui

import (
	"strings"
	"testing"
)

// The overlay cuts each row to the width, so it has a budget of its own.
func TestRenderSignalNoticeOverlayIsWholeAt80Columns(t *testing.T) {
	at80 := RenderSignalNoticeOverlay(80, 6)
	uncut := RenderSignalNoticeOverlay(200, 6)
	if len(at80) != 6 {
		t.Fatalf("len = %d, want 6", len(at80))
	}
	for i := 1; i < len(uncut); i++ {
		if strings.TrimRight(at80[i], " ") != strings.TrimRight(uncut[i], " ") {
			t.Fatalf("row %d is cut at 80 columns: %q, whole text %q", i, at80[i], uncut[i])
		}
	}
	if !strings.Contains(strings.Join(at80, "\n"), "--signal-mode") {
		t.Fatalf("overlay = %q, want the flag name", at80)
	}
	if got := RenderSignalNoticeOverlay(80, 0); len(got) != 0 {
		t.Fatalf("height 0 overlay = %q, want no rows", got)
	}
}

// A short list cuts rows from the end. The title goes first: alone it names the
// mode without saying that it is off.
func TestRenderSignalNoticeOverlayDropsTheTitleBeforeAnyNoticeLine(t *testing.T) {
	cases := []struct {
		height int
		want   []string // in row order, each a part of its row
	}{
		{1, []string{"off: key fields come from --signal-mode"}},
		{2, []string{"--signal-mode", "Restart with"}},
		{3, []string{"--signal-mode", "Restart with", "Esc closes"}},
		{4, []string{"SIGNAL MODE", "--signal-mode", "Restart with", "Esc closes"}},
	}
	for _, tt := range cases {
		got := RenderSignalNoticeOverlay(80, tt.height)
		if len(got) != tt.height {
			t.Fatalf("height %d: len = %d", tt.height, len(got))
		}
		for i, want := range tt.want {
			if !strings.Contains(got[i], want) {
				t.Fatalf("height %d: row %d = %q, want %q", tt.height, i, got[i], want)
			}
		}
	}
}
