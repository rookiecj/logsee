package tui

import "strings"

func helpContentLines() []string {
	return []string{
		"Movement: j/k, Up/Down, PageUp/PageDown, Ctrl+F/Ctrl+B, Home/End",
		"Follow: G last line + follow on; k/Up/PgUp, n/p search stop follow",
		"Search match: n/p or Ctrl+N/Ctrl+P next/previous match line",
		"Filter: : open; Enter apply; Esc cancel; ↓ history; examples below",
		"Search: / open; Enter apply; Esc cancel; ↓ history; ↑ to filter",
		"Bookmarks: m toggle line; 1-9 jump to visible bookmark slot",
		"Wrap: w toggle; wrap off: arrows by cell, Tab/Shift+Tab by field (20 max)",
		"Selection: Shift+Up/Down/Home/End extend range; Space pick line; c copy",
		"Signal: s open; f freeze on/off; Esc leave; selection and copy need freeze",
		"Signal start: --signal-mode prop,client_id",
		"Signal highlight: field changed in the last 2s (fades), even if changed back",
		"Signal fields (s): name watches, -name excludes",
		"  --signal-mode prop --fields -time_ns,-cookie  all but these two",
		"  --signal-mode prop --fields status            status only",
		"  --signal-mode prop --fields status,-status    nothing: group by key only",
		"  --signal-mode prop --fields status,-cookie    status only; -cookie is inert",
		"Modes: Esc pops search/selection stack; help open Esc closes help only",
		"Help: F1 from any focus; ? from log list; Esc/F1/? close help",
		"Quit: q on log list; Ctrl+C anywhere",
		"Filter examples (: then Enter). Show matching lines only.",
		"  timeout retry            both words (AND)",
		"  timeout -retry           timeout without retry",
		"  error | timeout          either word (OR)",
		`  "connection failed"      match the phrase`,
		"  service:prod             match service=prod or service:prod",
		"  level:ERROR level:WARN   either level (ADB/kernel)",
		"Search examples (/ then Enter). Highlight matches in view.",
		"  error timeout               either word",
		`  "connection failed"         match the phrase`,
		"  error#red timeout#green      a color for each term",
		`  "connection failed"#yellow  a colored phrase`,
		"  n/p: next/previous match within the filtered list",
		"  Apply empty input to clear the filter or search.",
	}
}

func HelpContentHeight(viewportHeight int) int {
	if viewportHeight <= 2 {
		return 1
	}
	return viewportHeight - 2
}

func HelpMaxScrollOffset(viewportHeight int) int {
	contentHeight := HelpContentHeight(viewportHeight)
	lines := helpContentLines()
	if contentHeight <= 0 || len(lines) <= contentHeight {
		return 0
	}
	return len(lines) - contentHeight
}

func HelpViewportLines(scrollOffset, viewportHeight, width int) []string {
	if viewportHeight <= 0 {
		return nil
	}
	contentHeight := HelpContentHeight(viewportHeight)
	maxOffset := HelpMaxScrollOffset(viewportHeight)
	if scrollOffset < 0 {
		scrollOffset = 0
	}
	if scrollOffset > maxOffset {
		scrollOffset = maxOffset
	}

	lines := helpContentLines()
	visible := make([]string, 0, viewportHeight)
	visible = append(visible, helpOverlayTitleLine(width))
	for index := 0; index < contentHeight; index++ {
		line := ""
		sourceIndex := scrollOffset + index
		if sourceIndex < len(lines) {
			line = lines[sourceIndex]
		}
		visible = append(visible, truncateRunes(line, width))
	}
	for len(visible) < viewportHeight-1 {
		visible = append(visible, strings.Repeat(" ", width))
	}
	visible = append(visible, helpOverlayScrollStatusLine(scrollOffset, maxOffset, width))
	return visible
}

func helpOverlayTitleLine(width int) string {
	title := " Help "
	if width < len(title) {
		return truncateRunes(title, width)
	}
	fill := width - len(title)
	if fill < 0 {
		fill = 0
	}
	return "─" + title + strings.Repeat("─", fill)
}

func helpOverlayScrollStatusLine(scrollOffset, maxOffset, width int) string {
	status := "j/k scroll"
	if maxOffset > 0 {
		status += " " + scrollPositionLabel(scrollOffset, maxOffset)
	}
	status += " · Esc/F1/? close"
	return truncateRunes(status, width)
}

func scrollPositionLabel(scrollOffset, maxOffset int) string {
	if maxOffset <= 0 {
		return ""
	}
	return itoa(scrollOffset+1) + "/" + itoa(maxOffset+1)
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
