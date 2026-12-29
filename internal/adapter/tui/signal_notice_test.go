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
