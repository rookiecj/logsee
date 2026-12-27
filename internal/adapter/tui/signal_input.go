package tui

import "strings"

// RenderSignalInputOverlay returns exactly height rows that cover the log list:
// a title, the signal spec being typed, the parse error if any, then blank rows.
func RenderSignalInputOverlay(input TextInputModel, width, height int) []string {
	if height <= 0 {
		return nil
	}
	text := input.Text
	if input.Editing {
		text = formatEditingText(input.Text, input.CursorPos)
	}
	lines := []string{historyOverlayTitleLine("SIGNAL INPUT", width), "> " + text}
	if input.Error != "" {
		lines = append(lines, "err: "+input.Error)
	}
	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	lines = lines[:height]
	for index := range lines {
		lines[index] = truncateRunes(lines[index], width)
	}
	return lines
}
