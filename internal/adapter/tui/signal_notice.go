package tui

import "strings"

// signalNoticeLines say why s opens no input with signal mode off, and what to
// do instead. The overlay cuts each row at the width, so each stays under 80.
var signalNoticeLines = []string{
	"Signal mode is off: key fields come from --signal-mode.",
	"Restart with: logsee --signal-mode <key[,key]...>",
	"Esc closes this notice.",
}

// RenderSignalNoticeOverlay returns exactly height rows that cover the log list:
// a title, the notice, then blank rows. The notice takes no input.
func RenderSignalNoticeOverlay(width, height int) []string {
	if height <= 0 {
		return nil
	}
	var lines []string
	// Rows are cut from the end, so the title is left out when it would cost a
	// notice line. Alone it names the mode without saying that it is off.
	if height > len(signalNoticeLines) {
		lines = append(lines, historyOverlayTitleLine("SIGNAL MODE", width))
	}
	lines = append(lines, signalNoticeLines...)
	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	lines = lines[:height]
	for index := range lines {
		lines[index] = truncateRunes(lines[index], width)
	}
	return lines
}
