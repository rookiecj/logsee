package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"logsee/internal/adapter/cli"
	"logsee/internal/adapter/config"
	"logsee/internal/adapter/tui"
	"logsee/internal/usecase"
)

func TestInteractiveLoopRendersUntilQuit(t *testing.T) {
	logPath := writeLoopLog(t, "one\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("q"), &stdout, RunOptions{
		Width:       160,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	output := stdout.String()
	if count := strings.Count(output, "filter:\n"); count != 1 {
		t.Fatalf("render count = %d, want exactly initial render before quit; output %q", count, output)
	}
	if !strings.Contains(output, "1   one\n") {
		t.Fatalf("output %q does not contain initial log line", output)
	}
}

func TestInteractiveLoopNavigationRedrawsCursorStatus(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\nthree\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("jGq"), &stdout, RunOptions{
		Width:       180,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	output := stdout.String()
	for _, want := range []string{
		"lines:1/3",
		"lines:2/3",
		"lines:3/3",
		"follow:on",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("output %q does not contain %q", output, want)
		}
	}
}

func TestInteractiveLoopBookmarksAndJump(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\nthree\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("jmj1q"), &stdout, RunOptions{
		Width:       180,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	output := stdout.String()
	for _, want := range []string{
		"2 1 two\n",
		"bm:1",
		"lines:3/3",
		"lines:2/3",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("output %q does not contain %q", output, want)
		}
	}
}

func TestInteractiveLoopNamedNavigationKeys(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\nthree\nfour\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("G<Home><End>q"), &stdout, RunOptions{
		Width:       180,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	output := stdout.String()
	for _, want := range []string{
		"lines:4/4",
		"lines:1/4",
		"follow:on",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("output %q does not contain %q", output, want)
		}
	}
}

func TestInteractiveLoopNavigatesBeyondDefaultOutputCacheCapacity(t *testing.T) {
	const lineCount = usecase.DefaultOutputLogCacheCapacity + 5
	logPath := writeLoopLog(t, numberedLogLines(lineCount))

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("Gq"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"10005   line-10005\n",
		"lines:10005/10005",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
}

func TestLoopStateStdioUsesViewportWindowForLargeUnfilteredSource(t *testing.T) {
	// given
	const lineCount = usecase.DefaultOutputLogCacheCapacity + 5
	logPath := writeLoopLog(t, numberedLogLines(lineCount))
	session := usecase.InputSession{
		Mode:    usecase.InputModeStdio,
		SOTPath: logPath,
	}

	// when
	state, err := newLoopState(context.Background(), session, logPath, usecase.LogTypePlain, 220, 6, unboundedRecordLimit, "")

	// then
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}
	if state.lineIndex == nil {
		t.Fatalf("line index = nil, want indexed STDIO window")
	}
	if got, want := state.totalRawLines, lineCount; got != want {
		t.Fatalf("total raw lines = %d, want %d", got, want)
	}
	if got, want := len(state.rawLogs), state.listHeight; got != want {
		t.Fatalf("raw logs retained = %d, want viewport window %d", got, want)
	}
}

func TestLoopStateUsesViewportWindowForLargeUnfilteredFile(t *testing.T) {
	const lineCount = usecase.DefaultOutputLogCacheCapacity + 5
	logPath := writeLoopLog(t, numberedLogLines(lineCount))
	session := usecase.InputSession{
		Mode:    usecase.InputModeFile,
		SOTPath: logPath,
	}

	state, err := newLoopState(context.Background(), session, logPath, usecase.LogTypePlain, 220, 6, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}

	if got, want := state.totalRawLines, lineCount; got != want {
		t.Fatalf("total raw lines = %d, want %d", got, want)
	}
	if got, want := len(state.rawLogs), state.listHeight; got != want {
		t.Fatalf("raw logs retained = %d, want viewport window %d", got, want)
	}
	if got := state.rawLogs[len(state.rawLogs)-1].RawLineNumber; got != state.listHeight {
		t.Fatalf("initial window last raw line = %d, want %d", got, state.listHeight)
	}
	if len(state.records) != len(state.rawLogs) {
		t.Fatalf("records retained = %d, want same as raw window %d", len(state.records), len(state.rawLogs))
	}
}

func TestLoopStateReloadsWindowAtTailWithoutRetainingAllRows(t *testing.T) {
	const lineCount = usecase.DefaultOutputLogCacheCapacity + 5
	logPath := writeLoopLog(t, numberedLogLines(lineCount))
	session := usecase.InputSession{
		Mode:    usecase.InputModeFile,
		SOTPath: logPath,
	}

	state, err := newLoopState(context.Background(), session, logPath, usecase.LogTypePlain, 220, 6, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}

	state.handleInput(context.Background(), eventLoopInput(loopEventLast))
	if _, err := state.refreshFromSOT(context.Background()); err != nil {
		t.Fatalf("refresh after G: %v", err)
	}

	if got, want := len(state.rawLogs), state.listHeight; got != want {
		t.Fatalf("raw logs retained after G = %d, want viewport window %d", got, want)
	}
	if got, want := state.rawLogs[0].RawLineNumber, lineCount-state.listHeight+1; got != want {
		t.Fatalf("tail window first raw line = %d, want %d", got, want)
	}
	if got, want := state.cursorRawLine(), lineCount; got != want {
		t.Fatalf("cursor raw line after G = %d, want %d", got, want)
	}
	frame := tui.FrameText(state.renderFrame())
	if !strings.Contains(frame, "10005   line-10005\n") {
		t.Fatalf("tail frame %q does not contain final line", frame)
	}
}

func TestLoopStateAppliesLargeFileFilterWithBoundedOutputCache(t *testing.T) {
	const lineCount = usecase.DefaultOutputLogCacheCapacity + 25
	logPath := writeLoopLog(t, matchingLogLines(lineCount, "match"))
	session := usecase.InputSession{
		Mode:    usecase.InputModeFile,
		SOTPath: logPath,
	}

	state, err := newLoopState(context.Background(), session, logPath, usecase.LogTypePlain, 220, 6, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}

	applyLoopInputs(t, state, ":match\n")

	if got, want := state.totalRawLines, lineCount; got != want {
		t.Fatalf("total raw lines = %d, want %d", got, want)
	}
	if got := len(state.rawLogs); got != 0 {
		t.Fatalf("raw logs retained with active filter = %d, want 0", got)
	}
	if got, max := len(state.records), usecase.DefaultOutputLogCacheCapacity; got != max {
		t.Fatalf("filtered records retained = %d, want bounded cache %d", got, max)
	}
	if got := state.windowStartOutputIndex; got != 0 {
		t.Fatalf("filtered window start = %d, want 0", got)
	}
	logs := state.visibleLogLines()
	if len(logs) == 0 {
		t.Fatal("visible logs = none, want first filtered records")
	}
	if got, want := logs[0].RawLineNumber, 1; got != want {
		t.Fatalf("first visible filtered raw line = %d, want %d", got, want)
	}
}

func TestLoopStateReloadsBoundedFilteredWindowAtTail(t *testing.T) {
	const lineCount = usecase.DefaultOutputLogCacheCapacity + 25
	logPath := writeLoopLog(t, matchingLogLines(lineCount, "match"))
	session := usecase.InputSession{
		Mode:    usecase.InputModeFile,
		SOTPath: logPath,
	}

	state, err := newLoopState(context.Background(), session, logPath, usecase.LogTypePlain, 220, 6, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}

	applyLoopInputs(t, state, ":match\n")
	state.handleInput(context.Background(), eventLoopInput(loopEventLast))
	if _, err := state.refreshFromSOT(context.Background()); err != nil {
		t.Fatalf("refresh after filtered G: %v", err)
	}

	if got := len(state.rawLogs); got != 0 {
		t.Fatalf("raw logs retained after filtered G = %d, want 0", got)
	}
	if got, max := len(state.records), usecase.DefaultOutputLogCacheCapacity; got > max {
		t.Fatalf("filtered records retained after G = %d, want <= %d", got, max)
	}
	if got, want := state.cursorRawLine(), lineCount; got != want {
		t.Fatalf("cursor raw line after filtered G = %d, want %d", got, want)
	}
	frame := tui.FrameText(state.renderFrame())
	if !strings.Contains(frame, "10025   match line-10025\n") {
		t.Fatalf("filtered tail frame %q does not contain final matching line", frame)
	}
	if !strings.Contains(frame, "lines:10025/10025") {
		t.Fatalf("filtered tail frame %q does not show final raw line status", frame)
	}
}

func TestLoopStateSkipsFilteredSOTRescanWhenViewportIsCached(t *testing.T) {
	const lineCount = usecase.DefaultOutputLogCacheCapacity + 25
	logPath := writeLoopLog(t, matchingLogLines(lineCount, "match"))
	session := usecase.InputSession{
		Mode:    usecase.InputModeFile,
		SOTPath: logPath,
	}

	state, err := newLoopState(context.Background(), session, logPath, usecase.LogTypePlain, 220, 6, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}

	applyLoopInputs(t, state, ":match\n")
	state.handleInput(context.Background(), eventLoopInput(loopEventDown))

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := state.refreshFromSOT(canceled); err != nil {
		t.Fatalf("cached filtered refresh should not rescan SOT with canceled context: %v", err)
	}
	if got, want := state.cursorRawLine(), 2; got != want {
		t.Fatalf("cursor raw line after cached filtered movement = %d, want %d", got, want)
	}
}

func TestLoopStateClearingFilterReturnsToUnfilteredFileWindow(t *testing.T) {
	const lineCount = usecase.DefaultOutputLogCacheCapacity + 25
	logPath := writeLoopLog(t, matchingLogLines(lineCount, "match"))
	session := usecase.InputSession{
		Mode:    usecase.InputModeFile,
		SOTPath: logPath,
	}

	state, err := newLoopState(context.Background(), session, logPath, usecase.LogTypePlain, 220, 6, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}

	applyLoopInputs(t, state, ":match\n:"+strings.Repeat("\x7f", len("match"))+"\n")
	if _, err := state.refreshFromSOT(context.Background()); err != nil {
		t.Fatalf("refresh after clearing filter: %v", err)
	}

	if got := state.filterText; got != "" {
		t.Fatalf("filter text = %q, want empty", got)
	}
	if got, want := len(state.rawLogs), state.listHeight; got != want {
		t.Fatalf("raw logs retained after clearing filter = %d, want viewport window %d", got, want)
	}
	if got, want := len(state.records), state.listHeight; got != want {
		t.Fatalf("records retained after clearing filter = %d, want viewport window %d", got, want)
	}
	if got := state.windowStartOutputIndex; got != 0 {
		t.Fatalf("unfiltered window start after clearing filter = %d, want 0", got)
	}
}

func TestInteractiveLoopNoVisibleLogsKeepsStatusbarAtBottom(t *testing.T) {
	logPath := writeLoopLog(t, "alpha\nbeta\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":nomatch\n"), &stdout, RunOptions{
		Width:       120,
		Height:      8,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	lines := strings.Split(strings.TrimSuffix(frame, "\n"), "\n")
	if got, want := len(lines), 8; got != want {
		t.Fatalf("final frame lines = %#v, count = %d, want %d", lines, got, want)
	}
	if got, want := lines[0], "filter:nomatch"; got != want {
		t.Fatalf("filter row = %q, want %q", got, want)
	}
	if got, want := lines[1], "search:"; got != want {
		t.Fatalf("search row = %q, want %q", got, want)
	}
	for row := 2; row <= 6; row++ {
		if lines[row] != "" {
			t.Fatalf("empty log viewport row %d = %q, want blank row", row, lines[row])
		}
	}
	if !strings.HasPrefix(lines[7], "lines:") {
		t.Fatalf("bottom row = %q, want statusbar", lines[7])
	}
}

func TestInteractiveLoopHelpOpensAndClosesWithoutMovingCursor(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("<F1><Esc>q"), &stdout, RunOptions{
		Width:       160,
		Height:      12,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	output := stdout.String()
	if !containsHelpOverlay(output) {
		t.Fatalf("output %q does not contain help overlay", output)
	}
	if strings.Count(output, "lines:1/2") < 3 {
		t.Fatalf("cursor status should remain on line 1 across help open/close; output %q", output)
	}
}

func TestInteractiveLoopHelpScrollsInOverlayViewport(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("<F1>jjj<Esc>q"), &stdout, RunOptions{
		Width:       80,
		Height:      8,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	output := stdout.String()
	if !strings.Contains(output, "j/k scroll") {
		t.Fatalf("output %q does not contain help scroll status", output)
	}
	if strings.Count(output, "lines:1/2") < 2 {
		t.Fatalf("cursor status should remain stable while scrolling help; output %q", output)
	}
}

func TestInteractiveLoopQuestionMarkOpensHelpFromLogList(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("?<End><PageUp><PageUp><Esc>q"), &stdout, RunOptions{
		Width:       160,
		Height:      12,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	output := stdout.String()
	if !containsHelpOverlay(output) {
		t.Fatalf("output %q does not contain help overlay", output)
	}
	for _, want := range []string{"? from log list", "error#red timeout#green", "level:ERROR level:WARN"} {
		if !strings.Contains(output, want) {
			t.Fatalf("output %q does not contain help text %q", output, want)
		}
	}
	if strings.Count(output, "lines:1/2") < 2 {
		t.Fatalf("cursor status should remain on line 1 across help open/close; output %q", output)
	}
}

func TestInteractiveLoopFilterInputQuestionMarkIsTextAndF1OpensPopup(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":?<F1><Esc>"), &stdout, RunOptions{
		Width:       160,
		Height:      12,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	output := stdout.String()
	if !containsHelpOverlay(output) {
		t.Fatalf("output %q does not contain help overlay", output)
	}
	frame := lastRenderedFrame(output)
	if !strings.Contains(frame, "filter:> ?_\n") {
		t.Fatalf("final frame %q does not retain question mark in filter input", frame)
	}
	if containsHelpOverlay(frame) {
		t.Fatalf("final frame %q still contains help overlay", frame)
	}
}

func TestInteractiveLoopSearchInputQuestionMarkIsTextAndF1OpensPopup(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("/?<F1><Esc>"), &stdout, RunOptions{
		Width:       160,
		Height:      12,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	output := stdout.String()
	if !containsHelpOverlay(output) {
		t.Fatalf("output %q does not contain help overlay", output)
	}
	frame := lastRenderedFrame(output)
	if !strings.Contains(frame, "search:> ?_\n") {
		t.Fatalf("final frame %q does not retain question mark in search input", frame)
	}
	if containsHelpOverlay(frame) {
		t.Fatalf("final frame %q still contains help overlay", frame)
	}
}

func containsHelpOverlay(s string) bool {
	return strings.Contains(s, "─ Help ─") || strings.Contains(s, "Movement:")
}

func TestInteractiveLoopRuntimeFilterAppliesOnEnter(t *testing.T) {
	logPath := writeLoopLog(t, "info ready\nerror database\ndebug done\nerror timeout\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":error\nq"), &stdout, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"filter:error\n",
		"2   error database\n",
		"4   error timeout\n",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	for _, unwanted := range []string{
		"1   info ready\n",
		"3   debug done\n",
		"filter:on",
	} {
		if strings.Contains(frame, unwanted) {
			t.Fatalf("final frame %q contains filtered-out line %q", frame, unwanted)
		}
	}
}

func TestInteractiveLoopInvalidFilterPreservesPreviousFilterAndShowsError(t *testing.T) {
	logPath := writeLoopLog(t, "info ready\nerror database\ndebug done\nerror timeout\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":error\n:"+strings.Repeat("\x7f", len("error"))+"broken \"quote\n"), &stdout, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"filter:> broken \"quote_ ! unterminated quoted filter token\n",
		"2   error database\n",
		"4   error timeout\n",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	for _, unwanted := range []string{
		"1   info ready\n",
		"3   debug done\n",
		"msg:unterminated quoted filter token",
		"filter:on",
	} {
		if strings.Contains(frame, unwanted) {
			t.Fatalf("final frame %q contains %q", frame, unwanted)
		}
	}
}

func TestInteractiveLoopFilterEscCancelsEditingAndPreservesAppliedFilter(t *testing.T) {
	logPath := writeLoopLog(t, "info ready\nerror database\ndebug done\nerror timeout\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":error\n:debug<Esc>q"), &stdout, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"filter:error\n",
		"2   error database\n",
		"4   error timeout\n",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "3   debug done\n") {
		t.Fatalf("final frame %q applied canceled filter edit", frame)
	}
}

func TestInteractiveLoopFilterFocusRetainsAppliedValueWithCursorAtEnd(t *testing.T) {
	logPath := writeLoopLog(t, "info ready\nerror database\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":error\n:"), &stdout, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	if !strings.Contains(frame, "filter:> error_\n") {
		t.Fatalf("final frame %q does not retain applied filter with cursor at end", frame)
	}
}

func TestInteractiveLoopSearchFocusRetainsAppliedValueWithCursorAtEnd(t *testing.T) {
	logPath := writeLoopLog(t, "idle ready\ntimeout database\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("/timeout\n/"), &stdout, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	if !strings.Contains(frame, "search:> timeout_\n") {
		t.Fatalf("final frame %q does not retain applied search with cursor at end", frame)
	}
}

func TestInteractiveLoopFilterDownOpensHistoryPicker(t *testing.T) {
	logPath := writeLoopLog(t, "idle ready\ntimeout database\n")
	home := t.TempDir()

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":timeout\n:<Down>"), &stdout, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     home,
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	if !strings.Contains(frame, "Filter history") {
		t.Fatalf("final frame %q does not show filter history overlay", frame)
	}
	if !strings.Contains(frame, "> timeout") {
		t.Fatalf("final frame %q does not highlight newest history entry", frame)
	}
}

func TestInteractiveLoopHistoryPickerSelectFillsFilterInput(t *testing.T) {
	logPath := writeLoopLog(t, "idle ready\ntimeout database\n")
	home := t.TempDir()

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":timeout\n:<Down><Enter>"), &stdout, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     home,
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	if !strings.Contains(frame, "filter:> timeout_\n") {
		t.Fatalf("final frame %q does not fill filter input from history selection", frame)
	}
}

func TestInteractiveLoopSearchDownOpensHistoryPicker(t *testing.T) {
	logPath := writeLoopLog(t, "idle ready\ntimeout database\n")
	home := t.TempDir()

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("/ready\n/<Down>"), &stdout, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     home,
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	if !strings.Contains(frame, "Search history") {
		t.Fatalf("final frame %q does not show search history overlay", frame)
	}
	if !strings.Contains(frame, "> ready") {
		t.Fatalf("final frame %q does not highlight newest search history entry", frame)
	}
}

func TestInteractiveLoopPersistsHistoryAcrossRuns(t *testing.T) {
	logPath := writeLoopLog(t, "idle ready\ntimeout database\n")
	home := t.TempDir()

	var first bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":timeout\nq"), &first, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     home,
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("first run: %v", err)
	}

	var second bytes.Buffer
	err = Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("q"), &second, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     home,
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("second run: %v", err)
	}

	frame := lastRenderedFrame(second.String())
	if !strings.Contains(frame, "filter:timeout\n") {
		t.Fatalf("second run frame %q does not restore last filter on startup", frame)
	}
}

func TestInteractiveLoopPersistsSearchHistoryAcrossRuns(t *testing.T) {
	logPath := writeLoopLog(t, "idle ready\ntimeout database\n")
	home := t.TempDir()

	var first bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("/ready\nq"), &first, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     home,
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("first run: %v", err)
	}

	var second bytes.Buffer
	err = Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("q"), &second, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     home,
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("second run: %v", err)
	}

	frame := lastRenderedFrame(second.String())
	if !strings.Contains(frame, "search:ready\n") {
		t.Fatalf("second run frame %q does not restore last search on startup", frame)
	}
}

func TestNewLoopStateRestoresLastFilterAndSearch(t *testing.T) {
	logPath := writeLoopLog(t, "idle ready\ntimeout database\n")
	home := t.TempDir()
	path := config.ResolveInputHistoryPath(home)
	snapshot := usecase.InputHistorySnapshot{
		Filter: usecase.InputChannelHistory{
			Last:    "timeout",
			History: []string{"timeout"},
		},
		Search: usecase.InputChannelHistory{
			Last:    "ready",
			History: []string{"ready"},
		},
	}
	if err := config.SaveInputHistory(path, snapshot); err != nil {
		t.Fatalf("save history: %v", err)
	}

	session := usecase.InputSession{Mode: usecase.InputModeFile, SOTPath: logPath}
	state, err := newLoopState(context.Background(), session, logPath, usecase.LogTypePlain, 220, 8, unboundedRecordLimit, home)
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}

	if state.filterText != "timeout" {
		t.Fatalf("filter text = %q, want timeout", state.filterText)
	}
	if state.searchText != "ready" {
		t.Fatalf("search text = %q, want ready", state.searchText)
	}
}

func TestInteractiveLoopSearchUpSeedsFilterInputFromAppliedValue(t *testing.T) {
	logPath := writeLoopLog(t, "info ready\nerror database\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":error\n/<Up>"), &stdout, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	if !strings.Contains(frame, "filter:> error_\n") {
		t.Fatalf("final frame %q does not seed filter input from applied value after Up", frame)
	}
}

func TestInteractiveLoopRuntimeSearchAppliesOnEnter(t *testing.T) {
	logPath := writeLoopLog(t, "idle ready\ntimeout database\nstill visible\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("/timeout\nq"), &stdout, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"search:timeout\n",
		"1   idle ready\n",
		"2   timeout database\n",
		"3   still visible\n",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
}

func TestInteractiveLoopCopyCurrentLineWritesClipboardAndStatus(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\nthree\n")
	clipboard := &fakeLoopClipboard{}

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("jcq"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
		Clipboard:   clipboard,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	if got, want := clipboard.text, "two"; got != want {
		t.Fatalf("clipboard text = %q, want %q", got, want)
	}
	frame := lastRenderedFrame(stdout.String())
	if !strings.Contains(frame, "msg:1 line copied") {
		t.Fatalf("final frame %q does not contain copy status", frame)
	}
}

func TestInteractiveLoopSpacePickCopiesPickedLines(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\nthree\n")
	clipboard := &fakeLoopClipboard{}

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(" jj cq"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
		Clipboard:   clipboard,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	if got, want := clipboard.text, "one\nthree"; got != want {
		t.Fatalf("clipboard text = %q, want picked raw-line order %q", got, want)
	}
	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"1   one\n",
		"3   three\n",
		"sel:2",
		"msg:2 lines copied",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "picked:") {
		t.Fatalf("final frame %q must combine picked status into sel", frame)
	}
	if strings.Contains(frame, "[picked]") {
		t.Fatalf("final frame %q must not include picked text prefix", frame)
	}
}

func TestInteractiveLoopShiftDownSelectsRangeAndCopiesSelectedLines(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\nthree\n")
	clipboard := &fakeLoopClipboard{}

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("j<ShiftDown>c"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
		Clipboard:   clipboard,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	if got, want := clipboard.text, "two\nthree"; got != want {
		t.Fatalf("clipboard text = %q, want selected range %q", got, want)
	}
	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"2   two\n",
		"3   three\n",
		"sel:2",
		"msg:2 lines copied",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "picked:") {
		t.Fatalf("final frame %q must not contain picked status field", frame)
	}
	if strings.Contains(frame, "[sel]") {
		t.Fatalf("final frame %q must not include range selection text prefix", frame)
	}
}

func TestInteractiveLoopShiftSelectionPersistsAfterNormalMovementAndCopiesSelectedLines(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\nthree\nfour\n")
	clipboard := &fakeLoopClipboard{}

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("j<ShiftDown>jc"), &stdout, RunOptions{
		Width:       220,
		Height:      7,
		HomeDir:     t.TempDir(),
		Interactive: true,
		Clipboard:   clipboard,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	if got, want := clipboard.text, "two\nthree"; got != want {
		t.Fatalf("clipboard text = %q, want persisted Shift selection %q", got, want)
	}
	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"2   two\n",
		"3   three\n",
		"sel:2",
		"msg:2 lines copied",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "picked:") {
		t.Fatalf("final frame %q must combine persisted Shift selection status into sel", frame)
	}
}

func TestInteractiveLoopSpaceReselectsShiftSelectedLineToDeselect(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\nthree\n")
	clipboard := &fakeLoopClipboard{}

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("j<ShiftDown>k c"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
		Clipboard:   clipboard,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	if got, want := clipboard.text, "three"; got != want {
		t.Fatalf("clipboard text = %q, want only the still-selected Shift line %q", got, want)
	}
	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"2   two\n",
		"3   three\n",
		"sel:1",
		"msg:1 line copied",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "picked:") {
		t.Fatalf("final frame %q must combine Space re-selection status into sel", frame)
	}
}

func TestInteractiveLoopCopyKeyInFilterInputEditsTextAndDoesNotWriteClipboard(t *testing.T) {
	logPath := writeLoopLog(t, "copy me\nother\n")
	clipboard := &fakeLoopClipboard{}

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":c\nq"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
		Clipboard:   clipboard,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	if clipboard.text != "" {
		t.Fatalf("clipboard text = %q, want no write from filter input", clipboard.text)
	}
	frame := lastRenderedFrame(stdout.String())
	if !strings.Contains(frame, "filter:c\n") {
		t.Fatalf("final frame %q does not preserve c as filter input", frame)
	}
	if strings.Contains(frame, "copied") {
		t.Fatalf("final frame %q contains unexpected copy status", frame)
	}
}

func TestInteractiveLoopRuntimeSearchAddsHighlightMetadataOverFilteredRecords(t *testing.T) {
	logPath := writeLoopLog(t, "drop timeout\nkeep idle\nkeep timeout\n")
	session := usecase.InputSession{
		Mode:    usecase.InputModeFile,
		SOTPath: logPath,
	}
	state, err := newLoopState(context.Background(), session, logPath, usecase.LogTypePlain, 220, 8, 100, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}

	applyLoopInputs(t, state, ":keep\n/timeout\n")

	logs := state.visibleLogLines()
	if len(logs) != 2 {
		t.Fatalf("visible logs = %#v, want 2 filtered records", logs)
	}
	if got, want := logs[0].RawLineNumber, 2; got != want {
		t.Fatalf("first filtered raw line = %d, want %d", got, want)
	}
	if len(logs[0].Highlights) != 0 {
		t.Fatalf("first filtered log highlights = %#v, want none", logs[0].Highlights)
	}
	wantHighlights := []usecase.HighlightRange{{Start: 5, End: 12}}
	if !reflect.DeepEqual(logs[1].Highlights, wantHighlights) {
		t.Fatalf("second filtered log highlights = %#v, want %#v", logs[1].Highlights, wantHighlights)
	}
}

func TestInteractiveLoopSearchEscCancelsEditingAndPreservesAppliedSearch(t *testing.T) {
	logPath := writeLoopLog(t, "idle ready\ntimeout database\nstill visible\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("/timeout\n/nope<Esc>q"), &stdout, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	if !strings.Contains(frame, "search:timeout\n") {
		t.Fatalf("final frame %q does not preserve applied search input", frame)
	}
	if strings.Contains(frame, "search:on") {
		t.Fatalf("final frame %q must not contain removed search:on status", frame)
	}
}

func TestInteractiveLoopModeStackEscPopsSelectionThenSearch(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\nthree\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("/two\nj<ShiftDown><Esc><Esc>q"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	if !strings.Contains(frame, "search:\n") {
		t.Fatalf("final frame %q did not clear search after second Esc", frame)
	}
	for _, unwanted := range []string{"search:two\n", "sel:"} {
		if strings.Contains(frame, unwanted) {
			t.Fatalf("final frame %q contains popped mode state %q", frame, unwanted)
		}
	}
}

func TestInteractiveLoopSearchEntryClearsSelection(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\nthree\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("j<ShiftDown>/two\n<Esc>q"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"search:\n",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "search:two\n") {
		t.Fatalf("final frame %q did not clear search after top search mode pop", frame)
	}
}

func TestInteractiveLoopModeStackSecondEscClearsRemainingSelection(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\nthree\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("j<ShiftDown>/two\n<Esc><Esc>q"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	if !strings.Contains(frame, "search:\n") {
		t.Fatalf("final frame %q did not clear search", frame)
	}
	for _, unwanted := range []string{"search:two\n", "sel:"} {
		if strings.Contains(frame, unwanted) {
			t.Fatalf("final frame %q contains popped mode state %q", frame, unwanted)
		}
	}
}

func TestInteractiveLoopSearchNavigationMovesThroughFilteredMatchesWithoutWrapping(t *testing.T) {
	logPath := writeLoopLog(t, "timeout first\nidle\nmatch timeout second\nidle\nmatch timeout third\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("/timeout\nnnpppq"), &stdout, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	output := stdout.String()
	for _, want := range []string{
		"lines:3/5",
		"lines:5/5",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("output %q does not contain %q", output, want)
		}
	}

	frame := lastRenderedFrame(output)
	if !strings.Contains(frame, "lines:1/5") {
		t.Fatalf("final frame %q should remain at first match after previous search boundary", frame)
	}
	if !strings.Contains(frame, "1   timeout first\n") {
		t.Fatalf("final frame %q should show first matching line after p navigation", frame)
	}
}

func TestInteractiveLoopSearchNavigationShowsNoMatchAtBoundary(t *testing.T) {
	logPath := writeLoopLog(t, "timeout first\nidle\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("/timeout\nn"), &stdout, RunOptions{
		Width:       220,
		Height:      8,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	if !strings.Contains(frame, "msg:no match") {
		t.Fatalf("final frame %q does not show no match status message", frame)
	}
}

func TestInteractiveLoopFileSearchFindsNextMatchOutsideVisibleWindow(t *testing.T) {
	logPath := writeLoopLog(t, strings.Join([]string{
		"line one",
		"line two",
		"line three",
		"line four",
		"line five",
		"target line six",
		"line seven",
		"",
	}, "\n"))

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("/target\nnq"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"6   target line six\n",
		"lines:6/7",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "msg:no match") {
		t.Fatalf("final frame %q reported no match despite off-screen file match", frame)
	}
}

func TestInteractiveLoopFileSearchFindsPreviousMatchOutsideVisibleWindow(t *testing.T) {
	logPath := writeLoopLog(t, strings.Join([]string{
		"line one",
		"target line two",
		"line three",
		"line four",
		"line five",
		"line six",
		"line seven",
		"",
	}, "\n"))

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("G/target\npq"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"2   target line two\n",
		"lines:2/7",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "msg:no match") {
		t.Fatalf("final frame %q reported no match despite previous off-screen file match", frame)
	}
}

func TestInteractiveLoopFilteredFileSearchFindsNextMatchOutsideCachedWindow(t *testing.T) {
	const lineCount = usecase.DefaultOutputLogCacheCapacity + 5
	logPath := writeLoopLog(t, matchingLogLinesWithTarget(lineCount, "keep", lineCount))

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":keep\n/target\nnq"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"10005   keep target line-10005\n",
		"lines:10005/10005",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "msg:no match") {
		t.Fatalf("final frame %q reported no match despite off-cache filtered file match", frame)
	}
}

func TestInteractiveLoopFilteredFileSearchFindsPreviousMatchOutsideCachedWindow(t *testing.T) {
	const lineCount = usecase.DefaultOutputLogCacheCapacity + 5
	logPath := writeLoopLog(t, matchingLogLinesWithTarget(lineCount, "keep", 2))

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":keep\nG/target\npq"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"2   keep target line-00002\n",
		"lines:2/10005",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "msg:no match") {
		t.Fatalf("final frame %q reported no match despite previous off-cache filtered file match", frame)
	}
}

func TestInteractiveLoopWrapToggleRendersWrappedRowsAndStatus(t *testing.T) {
	longLine := strings.Repeat("a", 80)
	logPath := writeLoopLog(t, longLine+"\nsecond\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("wq"), &stdout, RunOptions{
		Width:       80,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"1   " + strings.Repeat("a", 76) + "\n",
		"    aaaa\n",
		"2   second\n",
		"wrap:on",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
}

func TestInteractiveLoopHorizontalScrollRightAndLeftWhenWrapOff(t *testing.T) {
	logPath := writeLoopLog(t, "abcdefghij\nsecond\nxy\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("llhq"), &stdout, RunOptions{
		Width:       10,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"1   bcdefg\n",
		"2   econd\n",
		"3   y\n",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "1   abcdef\n") || strings.Contains(frame, "1   cdefgh\n") {
		t.Fatalf("final frame %q did not settle at horizontal offset 1 after llh", frame)
	}
}

func TestInteractiveLoopHorizontalScrollIgnoredWhenWrapOn(t *testing.T) {
	logPath := writeLoopLog(t, "abcdefghij\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("wlq"), &stdout, RunOptions{
		Width:       10,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"1   abcdef\n",
		"    ghij\n",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "1   bcdefg\n") {
		t.Fatalf("final frame %q horizontally scrolled while wrap was on", frame)
	}
}

func TestLoopStateFilterInputArrowKeysMoveCursor(t *testing.T) {
	logPath := writeLoopLog(t, "info ready\nerror database\n")
	session := usecase.InputSession{Mode: usecase.InputModeFile, SOTPath: logPath}
	state, err := newLoopState(context.Background(), session, logPath, usecase.LogTypePlain, 220, 8, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}

	ctx := context.Background()
	state.handleInput(ctx, byteLoopInput(':'))
	for _, ch := range "error" {
		state.handleInput(ctx, byteLoopInput(byte(ch)))
	}
	state.handleInput(ctx, eventLoopInput(loopEventEnter))
	state.handleInput(ctx, byteLoopInput(':'))
	state.handleInput(ctx, eventLoopInput(loopEventHorizontalLeft))
	state.handleInput(ctx, eventLoopInput(loopEventHorizontalLeft))
	state.handleInput(ctx, byteLoopInput('z'))

	frame := tui.FrameText(state.renderFrame())
	if !strings.Contains(frame, "filter:> errz_or\n") {
		t.Fatalf("frame %q does not show mid-string cursor after arrow keys", frame)
	}
}

func TestLoopStateSearchInputArrowKeysMoveCursor(t *testing.T) {
	logPath := writeLoopLog(t, "idle ready\ntimeout database\n")
	session := usecase.InputSession{Mode: usecase.InputModeFile, SOTPath: logPath}
	state, err := newLoopState(context.Background(), session, logPath, usecase.LogTypePlain, 220, 8, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}

	ctx := context.Background()
	state.handleInput(ctx, byteLoopInput('/'))
	for _, ch := range "timeout" {
		state.handleInput(ctx, byteLoopInput(byte(ch)))
	}
	state.handleInput(ctx, eventLoopInput(loopEventEnter))
	state.handleInput(ctx, byteLoopInput('/'))
	state.handleInput(ctx, eventLoopInput(loopEventHorizontalLeft))
	state.handleInput(ctx, eventLoopInput(loopEventHorizontalLeft))
	state.handleInput(ctx, byteLoopInput('z'))

	frame := tui.FrameText(state.renderFrame())
	if !strings.Contains(frame, "search:> timeoz_ut\n") {
		t.Fatalf("frame %q does not show mid-string cursor after arrow keys", frame)
	}
}

func TestInteractiveLoopHorizontalScrollKeysInFilterAndSearchInputEditText(t *testing.T) {
	logPath := writeLoopLog(t, "hl value\nother\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":hl\n/hl\nq"), &stdout, RunOptions{
		Width:       40,
		Height:      8,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"filter:hl\n",
		"search:hl\n",
		"1   hl value\n",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
}

func TestInteractiveLoopWrapKeyInFilterInputEditsTextInsteadOfToggling(t *testing.T) {
	logPath := writeLoopLog(t, "w value\nother\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader(":w\nq"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"filter:w\n",
		"1   w value\n",
		"wrap:off",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "wrap:on") {
		t.Fatalf("final frame %q toggled wrap while filter input had focus", frame)
	}
}

func TestInteractiveLoopWrapKeyInSearchInputEditsTextInsteadOfToggling(t *testing.T) {
	logPath := writeLoopLog(t, "w value\nother\n")

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, strings.NewReader("/w\nq"), &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"search:w\n",
		"wrap:off",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	if strings.Contains(frame, "wrap:on") {
		t.Fatalf("final frame %q toggled wrap while search input had focus", frame)
	}
}

func TestRunInteractiveSTDIOStreamsNewLinesThroughSOTBeforeRedraw(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "session.log")
	stdin := newControlledReader()
	var stdout frameSignalWriter
	stdout.ready = make(chan struct{})
	keyInput := &scriptedReader{
		data: []byte("q"),
		before: map[int]func() error{
			0: func() error {
				stdin.WriteString("alpha\nbeta\n")
				stdin.Close()
				select {
				case <-stdout.ready:
					return nil
				case <-time.After(time.Second):
					return fmt.Errorf("stream frame not rendered")
				}
			},
		},
	}

	err := Run(context.Background(), cli.Options{
		InputPath: "-",
		OutPath:   outPath,
		LogType:   "plain",
	}, stdin, &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		WorkDir:     dir,
		Interactive: true,
		KeyInput:    keyInput,
	})
	if err != nil {
		t.Fatalf("run interactive stdio: %v", err)
	}

	persisted, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read SOT: %v", err)
	}
	if got, want := string(persisted), "alpha\nbeta\n"; got != want {
		t.Fatalf("persisted SOT = %q, want %q", got, want)
	}

	frames := renderedFrames(stdout.String())
	if len(frames) == 0 {
		t.Fatalf("rendered frames = none; output %q", stdout.String())
	}
	if strings.Contains(frames[0], "alpha") || strings.Contains(frames[0], "beta") {
		t.Fatalf("initial frame %q showed STDIO before incremental SOT append", frames[0])
	}
	if !strings.Contains(stdout.String(), "1   alpha\n") || !strings.Contains(stdout.String(), "2   beta\n") {
		t.Fatalf("output %q does not show streamed SOT-backed lines", stdout.String())
	}
}

func TestRunInteractiveSTDIOWithDefaultKeyInputWaitsForStreamEOFAndFinalRefresh(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "session.log")
	stdin := newControlledReader()
	defer stdin.Close()

	var stdout bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- Run(context.Background(), cli.Options{
			InputPath: "-",
			OutPath:   outPath,
			LogType:   "plain",
		}, stdin, &stdout, RunOptions{
			Width:       220,
			Height:      6,
			HomeDir:     t.TempDir(),
			WorkDir:     dir,
			Interactive: true,
		})
	}()

	assertRunStillActive(t, done, 100*time.Millisecond)

	stdin.WriteString("alpha\nbeta\n")
	stdin.Close()
	if err := waitRunDone(done, 2*time.Second); err != nil {
		t.Fatalf("run interactive stdio: %v", err)
	}

	persisted, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read SOT: %v", err)
	}
	if got, want := string(persisted), "alpha\nbeta\n"; got != want {
		t.Fatalf("persisted SOT = %q, want %q", got, want)
	}

	output := stdout.String()
	for _, want := range []string{
		"1   alpha\n",
		"2   beta\n",
		"in:stdio:eof",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("output %q does not contain %q", output, want)
		}
	}
}

func TestInteractiveLoopRefreshWithFollowOnPinsToNewestOutputLine(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\nthree\n")
	keyInput := &scriptedReader{
		data: []byte("GGq"),
		before: map[int]func() error{
			1: func() error {
				return appendToLoopLog(logPath, "four\nfive\n")
			},
		},
	}

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, keyInput, &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	output := stdout.String()
	for _, want := range []string{
		"3   three\n",
		"5   five\n",
		"lines:5/5",
		"follow:on",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("output %q does not contain %q", output, want)
		}
	}
}

func TestInteractiveLoopRefreshWithFollowOffPreservesViewportAndCursor(t *testing.T) {
	logPath := writeLoopLog(t, "one\ntwo\nthree\nfour\nfive\n")
	keyInput := &scriptedReader{
		data: []byte("Gkq"),
		before: map[int]func() error{
			1: func() error {
				return appendToLoopLog(logPath, "six\nseven\n")
			},
		},
	}

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, keyInput, &stdout, RunOptions{
		Width:       220,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err != nil {
		t.Fatalf("run interactive: %v", err)
	}

	frame := lastRenderedFrame(stdout.String())
	for _, want := range []string{
		"3   three\n",
		"4   four\n",
		"5   five\n",
		"lines:4/7",
		"follow:off",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame %q does not contain %q", frame, want)
		}
	}
	for _, unwanted := range []string{
		"6   six\n",
		"7   seven\n",
		"lines:7/7",
	} {
		if strings.Contains(frame, unwanted) {
			t.Fatalf("final frame %q unexpectedly contains %q", frame, unwanted)
		}
	}
}

func TestInteractiveLoopRefreshReadErrorIsReportedAndStops(t *testing.T) {
	logPath := writeLoopLog(t, "one\n")
	keyInput := &scriptedReader{
		data: []byte("?"),
		before: map[int]func() error{
			0: func() error {
				return os.Remove(logPath)
			},
		},
	}

	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath}, keyInput, &stdout, RunOptions{
		Width:       1000,
		Height:      6,
		HomeDir:     t.TempDir(),
		Interactive: true,
	})
	if err == nil {
		t.Fatal("run interactive error = nil, want runtime read error")
	}
	for _, want := range []string{"refresh SOT", "rendered SOT"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err.Error(), want)
		}
	}
	for _, want := range []string{"msg:refresh SOT", "rendered SOT"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("output %q does not contain visible runtime error %q", stdout.String(), want)
		}
	}
}

func writeLoopLog(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "loop.log")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write loop log: %v", err)
	}
	return path
}

func numberedLogLines(count int) string {
	var builder strings.Builder
	for i := 1; i <= count; i++ {
		fmt.Fprintf(&builder, "line-%05d\n", i)
	}
	return builder.String()
}

func matchingLogLines(count int, prefix string) string {
	var builder strings.Builder
	for i := 1; i <= count; i++ {
		fmt.Fprintf(&builder, "%s line-%05d\n", prefix, i)
	}
	return builder.String()
}

func matchingLogLinesWithTarget(count int, prefix string, targetLine int) string {
	var builder strings.Builder
	for i := 1; i <= count; i++ {
		if i == targetLine {
			fmt.Fprintf(&builder, "%s target line-%05d\n", prefix, i)
			continue
		}
		fmt.Fprintf(&builder, "%s line-%05d\n", prefix, i)
	}
	return builder.String()
}

func appendToLoopLog(path string, content string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open loop log for append: %w", err)
	}
	defer file.Close()
	if _, err := file.WriteString(content); err != nil {
		return fmt.Errorf("append loop log: %w", err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync loop log: %w", err)
	}
	return nil
}

func applyLoopInputs(t *testing.T, state *loopState, input string) {
	t.Helper()

	reader := newLoopEventReader(strings.NewReader(input))
	for {
		next, err := reader.Next()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("read loop input: %v", err)
		}
		_, quit := state.handleInput(context.Background(), next)
		if quit {
			t.Fatal("loop input unexpectedly requested quit")
		}
	}
}

type scriptedReader struct {
	data   []byte
	before map[int]func() error
	index  int
}

func (r *scriptedReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.index >= len(r.data) {
		return 0, io.EOF
	}
	if action := r.before[r.index]; action != nil {
		if err := action(); err != nil {
			return 0, err
		}
	}
	p[0] = r.data[r.index]
	r.index++
	return 1, nil
}

type controlledReader struct {
	chunks    chan []byte
	buffer    []byte
	closeOnce sync.Once
}

type fakeLoopClipboard struct {
	text string
}

func (w *fakeLoopClipboard) WriteText(_ context.Context, text string) error {
	w.text = text
	return nil
}

func newControlledReader() *controlledReader {
	return &controlledReader{chunks: make(chan []byte, 16)}
}

func (r *controlledReader) WriteString(text string) {
	r.chunks <- []byte(text)
}

func (r *controlledReader) Close() {
	r.closeOnce.Do(func() {
		close(r.chunks)
	})
}

func (r *controlledReader) Read(p []byte) (int, error) {
	for len(r.buffer) == 0 {
		chunk, ok := <-r.chunks
		if !ok {
			return 0, io.EOF
		}
		r.buffer = chunk
	}
	n := copy(p, r.buffer)
	r.buffer = r.buffer[n:]
	return n, nil
}

func assertRunStillActive(t *testing.T, done <-chan error, duration time.Duration) {
	t.Helper()

	select {
	case err := <-done:
		t.Fatalf("run returned before STDIO EOF with error %v", err)
	case <-time.After(duration):
	}
}

func waitRunDone(done <-chan error, duration time.Duration) error {
	select {
	case err := <-done:
		return err
	case <-time.After(duration):
		return fmt.Errorf("timed out waiting for run to finish")
	}
}

func waitForFileContent(path string, want string) error {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		content, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(content), want) {
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %q in %s", want, path)
}

func renderedFrames(output string) []string {
	prefixed := "\n" + output
	var frames []string
	for {
		start := strings.Index(prefixed, "\nfilter:")
		if start < 0 {
			return frames
		}
		prefixed = prefixed[start+1:]
		next := strings.Index(prefixed[1:], "\nfilter:")
		if next < 0 {
			frames = append(frames, prefixed)
			return frames
		}
		frames = append(frames, prefixed[:next+1])
		prefixed = prefixed[next+1:]
	}
}

func lastRenderedFrame(output string) string {
	prefixed := "\n" + output
	index := strings.LastIndex(prefixed, "\nfilter:")
	if index < 0 {
		return output
	}
	return prefixed[index+1:]
}

type frameSignalWriter struct {
	needle string
	bytes.Buffer
	ready    chan struct{}
	signaled bool
}

func (w *frameSignalWriter) Write(p []byte) (int, error) {
	n, e := w.Buffer.Write(p)
	needle := w.needle
	if needle == "" {
		needle = "2   beta\n"
	}
	if !w.signaled && strings.Contains(w.Buffer.String(), needle) {
		w.signaled = true
		close(w.ready)
	}
	return n, e
}
func (w *frameSignalWriter) WriteString(text string) (int, error) { return w.Write([]byte(text)) }

func TestSignalStatusbarListsKeyFieldsWithoutExclusions(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA client_id=7 time_ns=1 cookie=2"}, "prop,client_id -time_ns,-cookie")

	text := tui.FrameText(state.renderFrame())

	if want := "signal:prop,client_id | keys:1"; !strings.Contains(text, want) {
		t.Fatalf("frame %q must contain %q", text, want)
	}
}

func newSignalLoopState(t *testing.T, lines []string, spec string) *loopState {
	t.Helper()
	state := newPlainLoopState(t, lines)
	keys, fields, _ := strings.Cut(spec, " ")
	if err := state.applySignalSpec(keys, fields); err != nil {
		t.Fatalf("apply signal spec %q: %v", spec, err)
	}
	state.flushSignal()
	return state
}

func newPlainLoopState(t *testing.T, lines []string) *loopState {
	t.Helper()
	logPath := writeLoopLog(t, strings.Join(lines, "\n")+"\n")
	state, err := newLoopState(context.Background(),
		usecase.InputSession{Mode: usecase.InputModeFile, SOTPath: logPath},
		logPath, usecase.LogTypePlain, 200, 10, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}
	return state
}

func mustStartSignal(t *testing.T, state *loopState, signal signalStartup) {
	t.Helper()
	if err := state.startSignalMode(signal); err != nil {
		t.Fatalf("start signal mode %+v: %v", signal, err)
	}
}

func highlightedTexts(log tui.LogLineModel, color string) []string {
	var texts []string
	for _, highlight := range log.Highlights {
		if highlight.Color == color {
			texts = append(texts, log.Text[highlight.Start:highlight.End])
		}
	}
	return texts
}

func rawLines(logs []tui.LogLineModel) []int {
	var numbers []int
	for _, log := range logs {
		numbers = append(numbers, log.RawLineNumber)
	}
	return numbers
}

func TestLoopSignalModeCollapsesRecordsIntoKeyRows(t *testing.T) {
	state := newSignalLoopState(t, []string{
		"prop=0xA status=0",
		"prop=0xB status=0",
		"prop=0xA status=1",
	}, "prop")

	if got, want := rawLines(state.visibleLogLines()), []int{3, 2}; !reflect.DeepEqual(got, want) {
		t.Fatalf("visible raw lines = %v, want %v (latest record per key, first arrival order)", got, want)
	}
}

func TestLoopSignalModeDisablesFollow(t *testing.T) {
	state := newPlainLoopState(t, []string{"prop=0xA status=0", "prop=0xB status=0"})
	state.navigation.Move(usecase.NavigationMoveLastAndFollow)
	if !state.navigation.Follow() {
		t.Fatal("precondition: follow must be on before entering signal mode")
	}
	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}

	if state.navigation.Follow() {
		t.Fatal("entering signal mode must turn follow off")
	}
	state.navigation.Move(usecase.NavigationMoveLastAndFollow)
	if state.navigation.Follow() {
		t.Fatal("G must not re-enable follow while signal mode is on")
	}
	if got := state.navigation.CursorOutputIndex(); got != 1 {
		t.Fatalf("cursor after G = %d, want last row 1", got)
	}
	state.navigation.Move(usecase.NavigationMoveUp)
	state.navigation.Move(usecase.NavigationMoveDown)
	if state.navigation.Follow() {
		t.Fatal("moving down to the last row must not enable follow")
	}
}

func TestLoopSignalFlushIsSkippedWhileFrozen(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA status=0"}, "prop")
	state.toggleSignalFreeze()

	state.signalTable.Apply(usecase.OutputLogRecord{RawLineNumber: 9, Text: "prop=0xA status=1"})
	state.flushSignal()
	if got := state.visibleLogLines()[0].RawLineNumber; got != 1 {
		t.Fatalf("raw line = %d, want 1 while frozen", got)
	}

	state.toggleSignalFreeze()
	state.flushSignal()
	if got := state.visibleLogLines()[0].RawLineNumber; got != 9 {
		t.Fatalf("raw line = %d, want 9 after unfreeze", got)
	}
	if got := highlightedTexts(state.visibleLogLines()[0], usecase.SignalDiffColor); !reflect.DeepEqual(got, []string{"1"}) {
		t.Fatalf("diff highlights = %q, want the change missed while frozen", got)
	}
}

func TestLoopSearchHighlightWinsOverSignalDiffOnOverlap(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA status=0"}, "prop")
	state.signalTable.Apply(usecase.OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=1"})
	state.flushSignal()
	if got := highlightedTexts(state.visibleLogLines()[0], usecase.SignalDiffColor); !reflect.DeepEqual(got, []string{"1"}) {
		t.Fatalf("precondition: diff highlights = %q, want the changed value", got)
	}

	state.searchText = "1"

	row := state.visibleLogLines()[0]
	if got := highlightedTexts(row, usecase.SignalDiffColor); len(got) != 0 {
		t.Fatalf("overlapping span kept diff color on %q, want the search color", got)
	}
	if got := highlightedTexts(row, ""); !reflect.DeepEqual(got, []string{"1"}) {
		t.Fatalf("search highlights = %q, want the overlapping value", got)
	}
}

func TestLoopClampsCursorAfterFilterChangeShrinksSignalRows(t *testing.T) {
	state := newSignalLoopState(t, []string{
		"prop=0xA keep=1", "prop=0xB keep=0", "prop=0xC keep=0",
	}, "prop")
	state.navigation.Move(usecase.NavigationMoveEnd)

	state.filterEditingText = "keep:1"
	if !state.applyFilterEditingText() {
		t.Fatalf("apply filter failed: %s", state.filterError)
	}
	state.flushSignal()

	rows := state.visibleLogLines()
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1 after filter", len(rows))
	}
	if got := state.navigation.CursorOutputIndex(); got != 0 {
		t.Fatalf("cursor index = %d, want clamped to 0", got)
	}
}

func TestLoopSignalRowsRebuildAfterFilterIsCleared(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA keep=1", "prop=0xB keep=0"}, "prop")
	for _, filter := range []string{"keep:1", ""} {
		state.filterEditingText = filter
		state.applyFilterEditingText()
		if _, err := state.refreshFromSOT(context.Background()); err != nil {
			t.Fatalf("refresh: %v", err)
		}
	}
	if got, want := rawLines(state.visibleLogLines()), []int{1, 2}; !reflect.DeepEqual(got, want) {
		t.Fatalf("visible raw lines = %v, want %v", got, want)
	}
}

func TestLoopStartupSignalTurnsModeOn(t *testing.T) {
	state := newPlainLoopState(t, []string{"prop=0xA status=0", "prop=0xA status=1"})

	mustStartSignal(t, state, signalStartup{keys: "prop"})

	if !state.signalActive() {
		t.Fatal("--signal must turn signal mode on at startup")
	}
	if got, want := rawLines(state.visibleLogLines()), []int{2}; !reflect.DeepEqual(got, want) {
		t.Fatalf("visible raw lines = %v, want %v", got, want)
	}
}

// Both halves of each pair are in one assertion: highlighting nothing would
// satisfy the negative half alone.
func TestLoopStartupFieldsLimitTheHighlights(t *testing.T) {
	cases := []struct {
		fields string
		want   []string
	}{
		{"status,userId", []string{"1", "7"}},
		{"status,userId,-userId", []string{"1"}},
		{"-status", []string{"7", "8"}},
		{"status,-cookie", []string{"1"}},
	}
	for _, tt := range cases {
		state := newPlainLoopState(t, []string{
			"prop=0xA status=0 userId=0 cookie=0",
			"prop=0xA status=1 userId=7 cookie=8",
		})
		mustStartSignal(t, state, signalStartup{keys: "prop", fields: tt.fields})
		rows := state.visibleLogLines()
		if len(rows) != 1 {
			t.Fatalf("fields %q: rows = %d, want 1", tt.fields, len(rows))
		}
		if got := highlightedTexts(rows[0], usecase.SignalDiffColor); !reflect.DeepEqual(got, tt.want) {
			t.Fatalf("fields %q: highlighted %q, want %q", tt.fields, got, tt.want)
		}
	}
}

// An empty comparison set is a key grouping view. The criterion is the row set:
// "no highlights" is also what a highlight defect looks like.
func TestLoopEmptyComparisonSetGroupsByKey(t *testing.T) {
	state := newPlainLoopState(t, []string{
		"prop=0xA status=0",
		"prop=0xB status=0",
		"prop=0xA status=1",
		"prop=0xB status=2",
		"prop=0xA status=3",
	})
	mustStartSignal(t, state, signalStartup{keys: "prop", fields: "status,-status"})

	if !state.signalActive() {
		t.Fatalf("signal mode off, message %q", state.runtimeMessage)
	}
	var texts []string
	for _, row := range state.visibleLogLines() {
		texts = append(texts, row.Text)
	}
	if want := []string{"prop=0xA status=3", "prop=0xB status=2"}; !reflect.DeepEqual(texts, want) {
		t.Fatalf("rows = %q, want %q", texts, want)
	}
	if state.runtimeMessage != "" {
		t.Fatalf("message = %q, want no warning", state.runtimeMessage)
	}
}

func TestLoopSignalKeyAppliesFieldsAndKeepsKeyFields(t *testing.T) {
	state := newPlainLoopState(t, []string{
		"prop=0xA id=1 status=0 aux=0",
		"prop=0xA id=1 status=1 aux=2",
	})
	mustStartSignal(t, state, signalStartup{keys: "prop,id", fields: "status"})

	state.handleLogListInput(context.Background(), loopInput{event: loopEventSignalInput, text: "s"})
	if state.focus != loopFocusSignalInput || state.signalEditingText != "status" {
		t.Fatalf("focus = %v, text = %q, want the input holding the field list", state.focus, state.signalEditingText)
	}
	state.signalEditingText = "aux"
	state.handleSignalInput(loopInput{event: loopEventEnter})

	if state.signalError != "" || state.focus != loopFocusLogList {
		t.Fatalf("error = %q, focus = %v", state.signalError, state.focus)
	}
	if got, want := state.signalSpec.KeyFields(), []string{"prop", "id"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("key fields = %q, want %q", got, want)
	}
	rows := state.visibleLogLines()
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if got, want := highlightedTexts(rows[0], usecase.SignalDiffColor), []string{"2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %q, want %q", got, want)
	}
	if got := state.inputHistory.Signal.Last; got != "aux" {
		t.Fatalf("history last = %q, want the field list", got)
	}
}

// The state that hid this notice in the statusbar: adb, live stdin, following,
// a five digit line number, 80 columns.
func TestLoopSignalKeyWithModeOffOpensANoticeOverlay(t *testing.T) {
	lines := make([]string, 10000)
	for i := range lines {
		lines[i] = "03-17 16:13:38.811  1702  2395 D vhal: prop=0xAA status=0"
	}
	logPath := writeLoopLog(t, strings.Join(lines, "\n")+"\n")
	state, err := newLoopState(context.Background(),
		usecase.InputSession{Mode: usecase.InputModeStdio, SOTPath: logPath},
		logPath, usecase.LogTypeADB, 80, 10, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}
	state.readState = tui.ReadStateRead
	typeLoopKeys(state, "G")
	if _, err := state.refreshFromSOT(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}

	before := state.renderFrame()
	// Without log rows here, the comparison after Esc would prove nothing.
	if got := zoneLines(t, before, tui.ZoneLogList); !strings.Contains(got, "vhal") {
		t.Fatalf("precondition: log zone = %q, want log rows", got)
	}
	status := zoneLines(t, before, tui.ZoneStatusbar)
	for _, want := range []string{"lines:10000/10000", "in:stdio:read", "type:adb", "follow:on"} {
		if !strings.Contains(status, want) {
			t.Fatalf("precondition: statusbar %q lacks %q", status, want)
		}
	}

	typeLoopKeys(state, "s")

	frame := state.renderFrame()
	if got := zoneLines(t, frame, tui.ZoneLogList); !strings.Contains(got, "--signal-mode") {
		t.Fatalf("log zone = %q, want the notice naming --signal-mode", got)
	}
	// One event, one channel.
	if got := zoneLines(t, frame, tui.ZoneStatusbar); got != status {
		t.Fatalf("statusbar = %q, want it unchanged from %q", got, status)
	}
	// The bar alone cannot show a second channel here: in this state it drops
	// the message it is given, which is how the notice came to be hidden.
	if state.runtimeMessage != "" {
		t.Fatalf("message = %q, want none for this event", state.runtimeMessage)
	}
	if state.signalActive() {
		t.Fatal("s must leave signal mode off")
	}

	// Nothing is typed into the notice.
	typeLoopKeys(state, "prop\n")
	if state.signalActive() || state.signalEditingText != "" {
		t.Fatalf("active = %v, text = %q, want the notice to take no input", state.signalActive(), state.signalEditingText)
	}

	state.handleInput(context.Background(), eventLoopInput(loopEventEsc))
	if got, want := zoneLines(t, state.renderFrame(), tui.ZoneLogList), zoneLines(t, before, tui.ZoneLogList); got != want {
		t.Fatalf("log zone after Esc = %q, want %q", got, want)
	}
}

// At terminal height 4 the log list holds one row. It must still say what s did.
func TestLoopSignalNoticeFitsAOneRowLogList(t *testing.T) {
	logPath := writeLoopLog(t, "prop=0xA status=0\n")
	state, err := newLoopState(context.Background(),
		usecase.InputSession{Mode: usecase.InputModeFile, SOTPath: logPath},
		logPath, usecase.LogTypePlain, 80, 4, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}

	typeLoopKeys(state, "s")

	got := zoneLines(t, state.renderFrame(), tui.ZoneLogList)
	if !strings.Contains(got, "off") || !strings.Contains(got, "--signal-mode") {
		t.Fatalf("log zone = %q, want one row saying the mode is off and naming --signal-mode", got)
	}
}

func zoneLines(t *testing.T, frame tui.Frame, name tui.ZoneName) string {
	t.Helper()
	for _, zone := range frame.Zones {
		if zone.Name == name {
			return strings.Join(zone.Lines, "\n")
		}
	}
	t.Fatalf("frame has no zone %q", name)
	return ""
}

func TestSignalFlushIntervalIs250ms(t *testing.T) {
	if signalFlushInterval != 250*time.Millisecond {
		t.Fatalf("signalFlushInterval = %v, want 250ms", signalFlushInterval)
	}
}

func TestTeaLoopSignalFlushTickFlushesAndRearms(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA status=0"}, "prop")
	state.signalTable.Apply(usecase.OutputLogRecord{RawLineNumber: 9, Text: "prop=0xA status=1"})
	model := teaLoopModel{ctx: context.Background(), state: state}

	_, cmd := model.Update(signalFlushMsg{})

	if got := state.visibleLogLines()[0].RawLineNumber; got != 9 {
		t.Fatalf("raw line = %d, want 9 after the tick", got)
	}
	if cmd == nil {
		t.Fatal("the flush tick must schedule the next tick")
	}
}

func TestLoopClearSignalModeKeepsAppliedSearch(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA status=0", "prop=0xA status=1"}, "prop")
	state.searchText = "status"

	state.clearSignalMode()

	if state.signalActive() {
		t.Fatal("signalActive() = true after clearSignalMode()")
	}
	if state.searchText != "status" {
		t.Fatalf("searchText = %q, want the applied search preserved", state.searchText)
	}
	if got, want := rawLines(state.visibleLogLines()), []int{1, 2}; !reflect.DeepEqual(got, want) {
		t.Fatalf("visible raw lines = %v, want the log list %v", got, want)
	}
}

func TestLoopEscPopsSignalModeAsOneStackEntry(t *testing.T) {
	state := newPlainLoopState(t, []string{"prop=0xA status=0"})
	state.searchEditingText = "status"
	state.applySearchEditingText()
	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}

	state.handleInput(context.Background(), eventLoopInput(loopEventEsc))

	if state.signalActive() || state.searchText != "status" {
		t.Fatalf("signalActive = %v, searchText = %q after first Esc, want only signal mode popped", state.signalActive(), state.searchText)
	}
	state.handleInput(context.Background(), eventLoopInput(loopEventEsc))
	if state.searchText != "" {
		t.Fatalf("searchText = %q after second Esc, want cleared", state.searchText)
	}
}

func typeLoopKeys(state *loopState, keys string) {
	for _, key := range []byte(keys) {
		state.handleInput(context.Background(), byteLoopInput(key))
	}
}

func TestLoopSignalKeysOpenApplyAndFreeze(t *testing.T) {
	state := newPlainLoopState(t, []string{"prop=0xA status=0", "prop=0xA status=1"})

	mustStartSignal(t, state, signalStartup{keys: "prop"})

	typeLoopKeys(state, "s")
	frame := tui.FrameText(state.renderFrame())
	if !strings.Contains(frame, "SIGNAL INPUT") {
		t.Fatalf("frame after s = %q, want the signal overlay", frame)
	}
	typeLoopKeys(state, "a,\n")
	if state.signalSpec.Fields() != "" || !strings.Contains(tui.FrameText(state.renderFrame()), "err: empty field name") {
		t.Fatalf("a bad spec must keep the overlay open with its error: %q", tui.FrameText(state.renderFrame()))
	}
	state.handleInput(context.Background(), eventLoopInput(loopEventBackspace))
	state.handleInput(context.Background(), eventLoopInput(loopEventBackspace))
	typeLoopKeys(state, "-x\n")

	frame = tui.FrameText(state.renderFrame())
	for _, want := range []string{"follow:- | wrap:off | signal:prop | keys:1 | freeze:off", "status=1"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("frame = %q, want %q", frame, want)
		}
	}
	if strings.Contains(frame, "SIGNAL INPUT") || strings.Contains(frame, "status=0") {
		t.Fatalf("frame = %q, want the overlay closed and one row per key", frame)
	}

	typeLoopKeys(state, "f")
	if frame = tui.FrameText(state.renderFrame()); !strings.Contains(frame, "freeze:on") {
		t.Fatalf("frame after f = %q, want freeze:on", frame)
	}
}

func TestLoopSignalInputEscKeepsAppliedSpec(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA status=0"}, "prop")

	typeLoopKeys(state, "sx")
	state.handleInput(context.Background(), eventLoopInput(loopEventEsc))

	if !state.signalActive() || strings.Join(state.signalSpec.KeyFields(), ",") != "prop" || state.focus != loopFocusLogList {
		t.Fatalf("active = %v, spec = %q, focus = %v; want the applied spec kept", state.signalActive(), strings.Join(state.signalSpec.KeyFields(), ","), state.focus)
	}
}

func TestLoopSignalModeSearchAndBookmarkFollowRowOrder(t *testing.T) {
	// "hit" 는 row 0 이고 records index 2 다. 로그 목록 경로를 타면 다른 곳에 선다.
	state := newSignalLoopState(t, []string{"prop=0xA v=old", "prop=0xB v=x", "prop=0xA v=hit"}, "prop")
	state.bookmarks.ToggleRawLine(3)
	state.searchText = "hit"

	state.handleInput(context.Background(), eventLoopInput(loopEventEnd))
	typeLoopKeys(state, "p")
	if got := state.cursorRawLine(); got != 3 {
		t.Fatalf("cursor raw line after p = %d, want 3", got)
	}
	state.handleInput(context.Background(), eventLoopInput(loopEventEnd))
	typeLoopKeys(state, "1")
	if got := state.cursorRawLine(); got != 3 {
		t.Fatalf("cursor raw line after bookmark jump = %d, want 3", got)
	}
}

func TestLoopSignalModeIgnoresSelectionKeys(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA v=1", "prop=0xB v=1"}, "prop")
	clipboard := &fakeSignalClipboard{}
	state.clipboard = clipboard

	typeLoopKeys(state, " c")
	state.handleInput(context.Background(), eventLoopInput(loopEventShiftDown))

	if state.selection.HasSelection() || clipboard.writes != 0 {
		t.Fatalf("selection = %v, clipboard writes = %d; want selection and copy off in signal mode", state.selection.HasSelection(), clipboard.writes)
	}
}

type fakeSignalClipboard struct{ writes int }

func (c *fakeSignalClipboard) WriteText(context.Context, string) error {
	c.writes++
	return nil
}

func TestLoopSignalKeyCapMessageFiresOnceUntilReset(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA v=1"}, "prop")
	state.signalTable = usecase.NewSignalTable(usecase.SignalTableOptions{Spec: state.signalSpec, MaxKeys: 1})
	apply := func(text string) {
		state.signalTable.Apply(usecase.OutputLogRecord{RawLineNumber: 2, Text: text})
		state.flushSignal()
	}

	apply("prop=0xA v=1")
	if state.runtimeMessage != "" {
		t.Fatalf("message = %q before any rejection", state.runtimeMessage)
	}
	apply("prop=0xB v=1")
	if state.runtimeMessage != signalKeyCapMessage {
		t.Fatalf("message = %q, want %q", state.runtimeMessage, signalKeyCapMessage)
	}
	id := state.runtimeMessageID
	apply("prop=0xC v=1")
	if state.runtimeMessage != signalKeyCapMessage || state.runtimeMessageID != id {
		t.Fatalf("a later rejection must leave the message untouched: %q id %d -> %d", state.runtimeMessage, id, state.runtimeMessageID)
	}

	// 다른 일시 메시지가 사라지면 상한 알림이 돌아온다.
	state.setTransientRuntimeMessage("no match")
	state.clearTransientRuntimeMessage(state.runtimeMessageID)
	if state.runtimeMessage != signalKeyCapMessage {
		t.Fatalf("message = %q after a transient expired, want the cap notice back", state.runtimeMessage)
	}

	state.clearSignalMode()
	if state.runtimeMessage != "" {
		t.Fatalf("message = %q after leaving signal mode, want cleared", state.runtimeMessage)
	}
}

func TestLoopSignalHistoryRecordsRestoresAndPicks(t *testing.T) {
	home := t.TempDir()
	logPath := writeLoopLog(t, "prop=0xA\n")
	open := func() *loopState {
		state, err := newLoopState(context.Background(),
			usecase.InputSession{Mode: usecase.InputModeFile, SOTPath: logPath},
			logPath, usecase.LogTypePlain, 200, 12, unboundedRecordLimit, home)
		if err != nil {
			t.Fatalf("new loop state: %v", err)
		}
		return state
	}
	first := open()
	mustStartSignal(t, first, signalStartup{keys: "prop"})
	typeLoopKeys(first, "sstatus\n")

	state := open()
	if state.signalActive() {
		t.Fatal("restoring the last field list must not turn signal mode on")
	}
	mustStartSignal(t, state, signalStartup{keys: "prop"})
	typeLoopKeys(state, "s")
	if got := state.signalEditingText; got != "status" {
		t.Fatalf("restored signal input = %q, want status", got)
	}
	state.handleInput(context.Background(), eventLoopInput(loopEventBackspace))
	state.handleInput(context.Background(), eventLoopInput(loopEventDown))
	if frame := tui.FrameText(state.renderFrame()); !strings.Contains(frame, "Signal history") {
		t.Fatalf("frame after Down = %q, want the signal history picker", frame)
	}
	state.handleInput(context.Background(), eventLoopInput(loopEventEnter))
	if got := state.signalEditingText; got != "status" {
		t.Fatalf("picked signal input = %q, want status", got)
	}
}

// History written before the flag split holds key specs. The input must not
// prefill one as a field list.
func TestLoopSignalInputSkipsAnOldKeySpecInHistory(t *testing.T) {
	for _, old := range []string{"prop,client_id -time_ns", "prop"} {
		state := newPlainLoopState(t, []string{"prop=0xA status=0"})
		state.inputHistory.Signal.Last = old
		mustStartSignal(t, state, signalStartup{keys: "prop"})
		typeLoopKeys(state, "s")
		if state.signalEditingText != "" {
			t.Fatalf("history %q: input = %q, want empty", old, state.signalEditingText)
		}
	}
}

func TestTeaLoopStartupSignalSurvivesAsyncSourceResults(t *testing.T) {
	logPath := writeLoopLog(t, "prop=0xA v=0\nprop=0xB v=0\nprop=0xA v=1\nprop=0xC v=0\n")
	session := usecase.InputSession{Mode: usecase.InputModeFile, SOTPath: logPath}
	state, err := newLoopState(context.Background(), session, logPath, usecase.LogTypePlain, 200, 10, asyncRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}
	mustStartSignal(t, state, signalStartup{keys: "prop"})
	jobs := newSourceJobs(context.Background(), logPath)
	defer jobs.Close()
	model := teaLoopModel{ctx: context.Background(), state: state, jobs: jobs}
	// Run the scan here; this test drives only the source results.
	scanSignal(t, state)
	model.submitSource()
	settle := func() {
		updated, _ := model.Update(<-jobs.results)
		model = updated.(teaLoopModel)
	}
	settle()
	if got, want := rawLines(state.visibleLogLines()), []int{3, 2, 4}; !reflect.DeepEqual(got, want) {
		t.Fatalf("visible raw lines = %v, want %v", got, want)
	}

	state.navigation.Move(usecase.NavigationMoveEnd)
	model.submitSource()
	settle()
	if got := state.navigation.CursorOutputIndex(); got != 2 || state.navigation.Follow() {
		t.Fatalf("cursor = %d follow = %v after a source result, want the signal cursor kept", got, state.navigation.Follow())
	}

	// 필터가 바뀌면 scan이 표를 다시 만들고, 뒤의 소스 결과가 그 표를 유지한다.
	state.filterEditingText = "prop:0xB"
	state.applyFilterEditingText()
	scanSignal(t, state)
	model.submitSource()
	settle()
	if got, want := rawLines(state.visibleLogLines()), []int{2}; !reflect.DeepEqual(got, want) {
		t.Fatalf("visible raw lines after filter = %v, want %v", got, want)
	}
}

func TestRunWithSignalOptionRendersSignalRows(t *testing.T) {
	logPath := writeLoopLog(t, "prop=0xA v=0\nprop=0xA v=1\n")
	for _, interactive := range []bool{false, true} {
		var stdout bytes.Buffer
		err := Run(context.Background(), cli.Options{InputPath: logPath, SignalMode: "prop"}, strings.NewReader("q"), &stdout,
			RunOptions{Width: 200, Height: 8, HomeDir: t.TempDir(), Interactive: interactive})
		if err != nil {
			t.Fatalf("run interactive=%v: %v", interactive, err)
		}
		if output := stdout.String(); !strings.Contains(output, "signal:prop | keys:1") || strings.Contains(output, "v=0") {
			t.Fatalf("interactive=%v output %q, want one signal row", interactive, output)
		}
	}
}

func TestRunBubbleTeaWithSignalOptionStartsInSignalMode(t *testing.T) {
	logPath := writeLoopLog(t, "prop=0xA v=0\n")
	var stdout bytes.Buffer
	err := Run(context.Background(), cli.Options{InputPath: logPath, SignalMode: "prop"}, strings.NewReader(""), &stdout,
		RunOptions{Width: 200, Height: 8, HomeDir: t.TempDir(), Interactive: true, UseBubbleTea: true, KeyInput: strings.NewReader("q")})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	// 상태바의 signal 필드만 본다. 행은 비동기 소스 결과가 와야 채워진다.
	if output := stdout.String(); !strings.Contains(output, "signal:") {
		t.Fatalf("output %q, want the signal statusbar field", output)
	}
}

func TestLoopSignalEntryHighlightsSurviveIdleTicks(t *testing.T) {
	state := newPlainLoopState(t, []string{"prop=0xA status=0", "prop=0xA status=1"})
	mustStartSignal(t, state, signalStartup{keys: "prop"})

	state.flushSignal()
	state.flushSignal()

	if got := highlightedTexts(state.visibleLogLines()[0], usecase.SignalDiffColor); !reflect.DeepEqual(got, []string{"1"}) {
		t.Fatalf("diff highlights = %q after idle ticks, want the entry change", got)
	}
}

func TestLoopEscRestoresFollowFromBeforeSignalMode(t *testing.T) {
	state := newPlainLoopState(t, []string{"prop=0xA v=0", "prop=0xB v=0"})
	state.navigation.Move(usecase.NavigationMoveLastAndFollow)
	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}
	state.resize(200, 12)

	state.handleInput(context.Background(), eventLoopInput(loopEventEsc))

	if !state.navigation.Follow() {
		t.Fatal("follow was on before signal mode, so it must be on again after Esc")
	}
}

// Bubble Tea sends a WindowSizeMsg right after start, which rebuilds navigation.
func TestLoopSignalModeKeepsFollowOffAfterResize(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA v=0", "prop=0xB v=0"}, "prop")

	state.resize(200, 12)
	state.navigation.Move(usecase.NavigationMoveLastAndFollow)

	if state.navigation.Follow() {
		t.Fatal("G after a resize must not enable follow in signal mode")
	}
}

// syncFrameCounter counts frames written by a loop running in another goroutine.
type syncFrameCounter struct {
	mu     sync.Mutex
	frames int
}

func (c *syncFrameCounter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.frames += strings.Count(string(p), "signal:prop")
	return len(p), nil
}

func (c *syncFrameCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.frames
}

// The tick is visible from outside only through the frames it draws.
func TestInteractiveLoopSchedulesSignalFlushTick(t *testing.T) {
	logPath := writeLoopLog(t, "prop=0xA v=0\n")
	keys, keyWriter := io.Pipe()
	var frames syncFrameCounter
	done := make(chan error, 1)
	go func() {
		done <- Run(context.Background(), cli.Options{InputPath: logPath, SignalMode: "prop"}, keys, &frames,
			RunOptions{Width: 200, Height: 8, HomeDir: t.TempDir(), Interactive: true})
	}()

	deadline := time.Now().Add(3 * time.Second)
	for frames.count() < 3 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	got := frames.count()
	if _, err := keyWriter.Write([]byte("q")); err != nil {
		t.Fatalf("send q: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("run: %v", err)
	}
	if got < 3 {
		t.Fatalf("frames = %d without any key, want the flush tick to redraw", got)
	}
}

func TestLoopSignalModeIgnoresSelectionKeysWhileNotFrozen(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA status=0", "prop=0xB status=0"}, "prop")

	if state.toggleSignalSelection() {
		t.Fatal("toggleSignalSelection() = true while not frozen, want false")
	}

	if got := state.selection.PickedCount(); got != 0 {
		t.Fatalf("PickedCount() = %d, want 0 while not frozen", got)
	}
	// 요구는 "무시하고 알린다" 두 가지다. 선택이 안 됐는지만 보면 아무것도 안 하는
	// 구현이 통과한다. 문구는 고정하지 않는다 — 비어 있지 않기만 하면 된다.
	if state.runtimeMessage == "" {
		t.Fatal("ignoring a selection key while not frozen must tell the user why")
	}
}

func TestLoopSignalModeAllowsSelectionWhileFrozen(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA status=0", "prop=0xB status=0"}, "prop")
	state.toggleSignalFreeze()

	state.toggleSignalSelection()

	if got := state.selection.PickedCount(); got != 1 {
		t.Fatalf("PickedCount() = %d, want 1 while frozen", got)
	}
}

func TestLoopSignalModeCopiesRowsInRowOrderNotRawLineOrder(t *testing.T) {
	// 행 순서는 키의 첫 도착 순서다. raw line number 오름차순이 아니다.
	state := newSignalLoopState(t, []string{
		"prop=0xA status=0", // raw 1 -> row 0
		"prop=0xB status=0", // raw 2 -> row 1
		"prop=0xA status=1", // raw 3 -> row 0 의 최신
	}, "prop")
	state.toggleSignalFreeze()
	rows := state.signalRecords()
	state.selection.PickRowRange(rows, 0, 1)

	result := usecase.BuildRowCopyText(rows, state.selection, 0)

	if result.LineCount != 2 {
		t.Fatalf("LineCount = %d, want 2", result.LineCount)
	}
	wantFirst := "prop=0xA status=1" // row 0, raw 3
	if !strings.HasPrefix(result.Text, wantFirst) {
		t.Fatalf("copy began with %q, want row order starting %q", result.Text, wantFirst)
	}
}

func TestLoopSignalModeClearsSelectionWhenFreezeTurnsOff(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA status=0"}, "prop")
	state.toggleSignalFreeze()
	state.toggleSignalSelection()
	if !state.selection.HasSelection() {
		t.Fatal("precondition: a row must be selected before freeze turns off")
	}

	state.toggleSignalFreeze()

	if state.selection.HasSelection() {
		t.Fatal("turning freeze off must clear the selection")
	}
}

// Rows in row order carry raw lines 4, 2, 3, so an index range and a raw line
// range pick different rows.
func newFrozenSignalState(t *testing.T) (*loopState, *captureSignalClipboard) {
	t.Helper()
	state := newSignalLoopState(t, []string{"prop=0xA v=0", "prop=0xB v=0", "prop=0xC v=0", "prop=0xA v=1"}, "prop")
	clipboard := &captureSignalClipboard{}
	state.clipboard = clipboard
	typeLoopKeys(state, "f")
	return state, clipboard
}

type captureSignalClipboard struct{ text string }

func (c *captureSignalClipboard) WriteText(_ context.Context, text string) error {
	c.text = text
	return nil
}

func signalSelectionKinds(state *loopState) []tui.SelectionKind {
	var kinds []tui.SelectionKind
	for _, line := range state.visibleSignalLines() {
		kinds = append(kinds, line.Selected)
	}
	return kinds
}

func TestLoopSignalModeShiftSelectsRowsByIndexAndCopies(t *testing.T) {
	state, clipboard := newFrozenSignalState(t)

	state.handleInput(context.Background(), eventLoopInput(loopEventShiftDown))

	want := []tui.SelectionKind{tui.SelectionKindPicked, tui.SelectionKindPicked, tui.SelectionKindNone}
	if got := signalSelectionKinds(state); !slices.Equal(got, want) {
		t.Fatalf("selection kinds = %q, want %q", got, want)
	}
	typeLoopKeys(state, "c")
	if wantText := "prop=0xA v=1\nprop=0xB v=0"; clipboard.text != wantText {
		t.Fatalf("clipboard = %q, want %q", clipboard.text, wantText)
	}
	if state.runtimeMessage != "2 lines copied" {
		t.Fatalf("message = %q, want copy result", state.runtimeMessage)
	}
}

func TestLoopSignalModeShiftEndAndHomeSelectRowRanges(t *testing.T) {
	state, _ := newFrozenSignalState(t)
	state.handleInput(context.Background(), eventLoopInput(loopEventShiftEnd))
	if got := state.selection.PickedCount(); got != 3 {
		t.Fatalf("PickedCount() after Shift+End = %d, want 3", got)
	}

	state, _ = newFrozenSignalState(t)
	state.handleInput(context.Background(), eventLoopInput(loopEventEnd))
	state.handleInput(context.Background(), eventLoopInput(loopEventShiftHome))
	if got := state.selection.PickedCount(); got != 3 {
		t.Fatalf("PickedCount() after Shift+Home = %d, want 3", got)
	}
}

func TestLoopSignalModeShiftRangeAccumulatesUntilCleared(t *testing.T) {
	state, _ := newFrozenSignalState(t)
	ctx := context.Background()

	// Extending twice keeps the first rows.
	state.handleInput(ctx, eventLoopInput(loopEventShiftDown))
	state.handleInput(ctx, eventLoopInput(loopEventShiftDown))
	if got := state.selection.PickedCount(); got != 3 {
		t.Fatalf("PickedCount() = %d, want 3", got)
	}

	// After Esc clears the selection, the next range starts at the cursor.
	state, _ = newFrozenSignalState(t)
	state.handleInput(ctx, eventLoopInput(loopEventShiftDown))
	state.handleInput(ctx, eventLoopInput(loopEventEsc))
	state.handleInput(ctx, eventLoopInput(loopEventShiftDown))
	want := []tui.SelectionKind{tui.SelectionKindNone, tui.SelectionKindPicked, tui.SelectionKindPicked}
	if got := signalSelectionKinds(state); !slices.Equal(got, want) {
		t.Fatalf("selection kinds = %q, want %q", got, want)
	}
}

func TestLoopSignalModeCopyKeepsBackgroundSourceJobOut(t *testing.T) {
	state, clipboard := newFrozenSignalState(t)
	state.background = true

	typeLoopKeys(state, " c")
	state.handleInput(context.Background(), eventLoopInput(loopEventShiftDown))

	if clipboard.text != "prop=0xA v=1" {
		t.Fatalf("clipboard = %q, want the picked row", clipboard.text)
	}
	if state.pendingCopy || state.pendingSelect || len(state.pendingSelectionOps) != 0 {
		t.Fatal("signal selection must not queue work for the source job")
	}
}

func TestLoopSignalModeSelectionKeysReportWhileNotFrozen(t *testing.T) {
	for _, event := range []loopEvent{loopEventSpacePick, loopEventCopy, loopEventShiftUp, loopEventShiftDown, loopEventShiftHome, loopEventShiftEnd} {
		state := newSignalLoopState(t, []string{"prop=0xA v=1", "prop=0xB v=1"}, "prop")

		redraw, _ := state.handleInput(context.Background(), eventLoopInput(event))

		if !redraw || state.runtimeMessage == "" || !state.runtimeMessageTransient {
			t.Fatalf("event %d: redraw = %v, message = %q; want a visible transient notice", event, redraw, state.runtimeMessage)
		}
		if state.navigation.CursorOutputIndex() != 0 {
			t.Fatalf("event %d moved the cursor while not frozen", event)
		}
	}
}

func TestLoopSignalModeShiftSelectionAccumulatesAcrossDirectionChange(t *testing.T) {
	state := newSignalLoopState(t, []string{
		"prop=0xA v=1", "prop=0xB v=1", "prop=0xC v=1", "prop=0xD v=1",
	}, "prop")
	state.toggleSignalFreeze()

	state.extendSignalSelection(usecase.NavigationMoveDown)
	state.extendSignalSelection(usecase.NavigationMoveDown)
	state.extendSignalSelection(usecase.NavigationMoveUp)

	// 커서는 2행으로 돌아왔지만 3행은 선택에 남는다. 쌓이는 동작이고, 남은 행은
	// 화면에 선택 표시로 보인다. 줄어드는 구현으로 바꾸면 이 단언이 실패한다.
	if got := state.selection.PickedCount(); got != 3 {
		t.Fatalf("PickedCount() = %d, want 3 (picks accumulate, they do not shrink)", got)
	}
	if got := state.navigation.CursorOutputIndex(); got != 1 {
		t.Fatalf("CursorOutputIndex() = %d, want 1 (the last step moved back up)", got)
	}
}

// EPIC-035: each refresh tick ages the diff highlight, a freeze holds it, and
// search keeps its precedence while it fades.
func TestLoopSignalHighlightFadesByRefreshTicks(t *testing.T) {
	state := newPlainLoopState(t, []string{"prop=0xA status=0 aux=0", "prop=0xA status=1 aux=1"})
	mustStartSignal(t, state, signalStartup{keys: "prop"})
	state.searchText = "status=1"
	ages := func() []int {
		var got []int
		for _, h := range state.visibleLogLines()[0].Highlights {
			if h.Color == usecase.SignalDiffColor {
				got = append(got, h.Age)
			}
		}
		return got
	}

	for tick := 1; tick < usecase.SignalFadeSteps; tick++ {
		state.flushSignal()
		if got := ages(); !reflect.DeepEqual(got, []int{tick}) {
			t.Fatalf("tick %d: diff ages = %v, want only aux at %d", tick, got, tick)
		}
	}
	state.toggleSignalFreeze()
	state.flushSignal()
	if got := ages(); !reflect.DeepEqual(got, []int{usecase.SignalFadeSteps - 1}) {
		t.Fatalf("diff ages = %v while frozen, want them to stand still", got)
	}
	state.toggleSignalFreeze()
	state.flushSignal()
	if got := ages(); len(got) != 0 {
		t.Fatalf("diff ages = %v after %d ticks, want none", got, usecase.SignalFadeSteps)
	}
}
