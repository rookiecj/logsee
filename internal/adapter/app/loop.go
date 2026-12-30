package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"logsee/internal/adapter/cli"
	"logsee/internal/adapter/tui"
	"logsee/internal/port"
	"logsee/internal/usecase"
)

type loopEvent int

const (
	loopEventUnknown loopEvent = iota
	loopEventQuit
	loopEventCtrlC
	loopEventUp
	loopEventDown
	loopEventPageUp
	loopEventPageDown
	loopEventHome
	loopEventEnd
	loopEventLast
	loopEventBookmarkToggle
	loopEventHelpToggle
	loopEventEsc
	loopEventBookmark1
	loopEventBookmark2
	loopEventBookmark3
	loopEventBookmark4
	loopEventBookmark5
	loopEventBookmark6
	loopEventBookmark7
	loopEventBookmark8
	loopEventBookmark9
	loopEventEnter
	loopEventFilterInput
	loopEventSearchInput
	loopEventSearchNext
	loopEventSearchPrevious
	loopEventBackspace
	loopEventText
	loopEventWrapToggle
	loopEventSpacePick
	loopEventCopy
	loopEventShiftUp
	loopEventShiftDown
	loopEventShiftHome
	loopEventShiftEnd
	loopEventHorizontalLeft
	loopEventHorizontalRight
	loopEventTab
	loopEventShiftTab
	loopEventSignalInput
	loopEventSignalFreeze
)

type loopInput struct {
	event loopEvent
	text  string
}

func runInteractiveLoop(ctx context.Context, session usecase.InputSession, sourcePath string, logType usecase.LogType, width, height int, keyInput io.Reader, output io.Writer, stream *stdioStream, clipboardWriter port.ClipboardWriter, homeDir string, signal signalStartup) error {
	state, err := newLoopState(ctx, session, sourcePath, logType, width, height, unboundedRecordLimit, homeDir)
	if err != nil {
		return err
	}
	state.clipboard = clipboardWriter
	if stream != nil {
		state.readState = tui.ReadStateRead
		defer stream.cancel()
	}
	if err := state.startSignalMode(signal); err != nil {
		return err
	}
	if err := writeFrame(output, state.renderFrame()); err != nil {
		return err
	}

	var eventResults <-chan loopReadResult
	keyInputClosed := keyInput == nil
	if keyInput != nil {
		eventResults = startLoopEventReader(keyInput)
	}
	var refresh <-chan struct{}
	var streamDone <-chan error
	if stream != nil {
		refresh = stream.refresh
		streamDone = stream.done
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	signalTicker := time.NewTicker(signalFlushInterval)
	defer signalTicker.Stop()
	// Scan jobs run beside the loop and stop when it returns.
	scanCtx, stopScans := context.WithCancel(ctx)
	defer stopScans()
	signalResults := make(chan signalResult)
	for {
		if job := state.signalJob(scanCtx); job != nil {
			go func() {
				result := job()
				select {
				case signalResults <- result:
				case <-scanCtx.Done():
				}
			}()
		}
		select {
		case result := <-signalResults:
			state.applySignalResult(result)
			if err := writeFrame(output, state.renderFrame()); err != nil {
				return err
			}
		case <-signalTicker.C:
			if state.signalActive() && !state.signalFreeze {
				state.flushSignal()
				if err := writeFrame(output, state.renderFrame()); err != nil {
					return err
				}
			}
		case <-ticker.C:
			state.pollSignal()
			changed, err := state.refreshFromSOT(ctx)
			if err != nil {
				return err
			}
			if changed {
				if err := writeFrame(output, state.renderFrame()); err != nil {
					return err
				}
			}
		case <-ctx.Done():
			return ctx.Err()
		case _, ok := <-refresh:
			state.pollSignal()
			if !ok {
				refresh = nil
				continue
			}
			redraw, err := state.refreshFromSOT(ctx)
			if err != nil {
				return renderLoopRuntimeError(output, state, err)
			}
			if redraw {
				if err := writeFrame(output, state.renderFrame()); err != nil {
					return err
				}
			}
		case err, ok := <-streamDone:
			state.pollSignal()
			streamDone = nil
			refresh = nil
			state.readState = tui.ReadStateEOF
			if !ok {
				if keyInputClosed {
					return nil
				}
				continue
			}
			if err != nil {
				return renderLoopRuntimeError(output, state, fmt.Errorf("stream stdio: %w", err))
			}
			redraw, refreshErr := state.refreshFromSOT(ctx)
			if refreshErr != nil {
				return renderLoopRuntimeError(output, state, refreshErr)
			}
			if redraw || session.Mode == usecase.InputModeStdio {
				if err := writeFrame(output, state.renderFrame()); err != nil {
					return err
				}
			}
			if keyInputClosed {
				return nil
			}
		case result, ok := <-eventResults:
			if !ok {
				eventResults = nil
				keyInputClosed = true
				if streamDone == nil {
					return nil
				}
				continue
			}
			ack := func() {
				if result.ack != nil {
					close(result.ack)
					result.ack = nil
				}
			}
			if result.err == io.EOF {
				ack()
				eventResults = nil
				keyInputClosed = true
				if streamDone == nil {
					return nil
				}
				continue
			}
			if result.err != nil {
				ack()
				return result.err
			}
			inputRedraw, quit := state.handleInput(ctx, result.input)
			redraw, err := state.refreshFromSOT(ctx)
			ack()
			if err != nil {
				return renderLoopRuntimeError(output, state, err)
			}
			if quit {
				return nil
			}
			if inputRedraw {
				redraw = true
			}
			if redraw {
				if err := writeFrame(output, state.renderFrame()); err != nil {
					return err
				}
			}
		}
	}
}

type loopReadResult struct {
	input loopInput
	err   error
	ack   chan struct{}
}

func startLoopEventReader(input io.Reader) <-chan loopReadResult {
	results := make(chan loopReadResult, 1)
	go func() {
		defer close(results)
		reader := newLoopEventReader(input)
		for {
			next, err := reader.Next()
			var ack chan struct{}
			if err == nil {
				ack = make(chan struct{})
			}
			results <- loopReadResult{input: next, err: err, ack: ack}
			if err != nil {
				return
			}
			<-ack
		}
	}()
	return results
}

func (s *loopState) handleInput(ctx context.Context, input loopInput) (bool, bool) {
	if input.event == loopEventCtrlC {
		return false, true
	}
	if s.helpOpen {
		switch input.event {
		case loopEventHelpToggle, loopEventEsc:
			s.helpOpen = false
			return true, false
		case loopEventText:
			if input.text == "?" {
				s.helpOpen = false
				return true, false
			}
			return false, false
		default:
			if s.handleHelpScroll(input) {
				return true, false
			}
			return false, false
		}
	}
	if s.historyPickerOpen {
		if s.handleHistoryPicker(input) {
			return true, false
		}
		return false, false
	}

	switch s.focus {
	case loopFocusFilterInput:
		return s.handleFilterInput(input), false
	case loopFocusSearchInput:
		return s.handleSearchInput(input), false
	case loopFocusSignalInput:
		return s.handleSignalInput(input), false
	case loopFocusSignalNotice:
		return s.handleSignalNotice(input), false
	default:
		return s.handleLogListInput(ctx, input)
	}
}

func (s *loopState) handleFilterInput(input loopInput) bool {
	switch input.event {
	case loopEventEnter:
		return s.applyFilterEditingText()
	case loopEventQuit:
		s.filterEditingText, s.filterCursor = insertTextAtCursor(s.filterEditingText, s.filterCursor, input.text)
		s.filterError = ""
	case loopEventEsc:
		s.filterEditingText = s.filterText
		s.filterCursor = runeCount(s.filterEditingText)
		s.filterError = ""
		s.focus = loopFocusLogList
	case loopEventDown:
		if input.text != "" {
			s.filterEditingText += input.text
			s.filterCursor = runeCount(s.filterEditingText)
			s.filterError = ""
			return true
		}
		s.openFilterHistoryPicker()
	case loopEventHorizontalLeft:
		if input.text != "" {
			s.filterEditingText, s.filterCursor = insertTextAtCursor(s.filterEditingText, s.filterCursor, input.text)
			s.filterError = ""
			return true
		}
		s.filterCursor = moveTextCursorLeft(s.filterEditingText, s.filterCursor)
	case loopEventHorizontalRight:
		if input.text != "" {
			s.filterEditingText, s.filterCursor = insertTextAtCursor(s.filterEditingText, s.filterCursor, input.text)
			s.filterError = ""
			return true
		}
		s.filterCursor = moveTextCursorRight(s.filterEditingText, s.filterCursor)
	case loopEventHelpToggle:
		s.openHelp()
	case loopEventBackspace:
		s.filterEditingText, s.filterCursor = deleteRuneBeforeCursor(s.filterEditingText, s.filterCursor)
		s.filterError = ""
	default:
		if input.text == "" {
			return false
		}
		s.filterEditingText, s.filterCursor = insertTextAtCursor(s.filterEditingText, s.filterCursor, input.text)
		s.filterError = ""
	}
	return true
}

func (s *loopState) handleSearchInput(input loopInput) bool {
	switch input.event {
	case loopEventEnter:
		return s.applySearchEditingText()
	case loopEventQuit:
		s.searchEditingText, s.searchCursor = insertTextAtCursor(s.searchEditingText, s.searchCursor, input.text)
	case loopEventEsc:
		s.searchEditingText = s.searchText
		s.searchCursor = runeCount(s.searchEditingText)
		s.focus = loopFocusLogList
	case loopEventUp:
		if input.text != "" {
			s.searchEditingText += input.text
			s.searchCursor = runeCount(s.searchEditingText)
			return true
		}
		s.filterEditingText = s.filterText
		s.filterCursor = runeCount(s.filterEditingText)
		s.filterError = ""
		s.focus = loopFocusFilterInput
	case loopEventDown:
		if input.text != "" {
			s.searchEditingText += input.text
			s.searchCursor = runeCount(s.searchEditingText)
			return true
		}
		s.openSearchHistoryPicker()
	case loopEventHorizontalLeft:
		if input.text != "" {
			s.searchEditingText, s.searchCursor = insertTextAtCursor(s.searchEditingText, s.searchCursor, input.text)
			return true
		}
		s.searchCursor = moveTextCursorLeft(s.searchEditingText, s.searchCursor)
	case loopEventHorizontalRight:
		if input.text != "" {
			s.searchEditingText, s.searchCursor = insertTextAtCursor(s.searchEditingText, s.searchCursor, input.text)
			return true
		}
		s.searchCursor = moveTextCursorRight(s.searchEditingText, s.searchCursor)
	case loopEventHelpToggle:
		s.openHelp()
	case loopEventBackspace:
		s.searchEditingText, s.searchCursor = deleteRuneBeforeCursor(s.searchEditingText, s.searchCursor)
	default:
		if input.text == "" {
			return false
		}
		s.searchEditingText, s.searchCursor = insertTextAtCursor(s.searchEditingText, s.searchCursor, input.text)
	}
	return true
}

func (s *loopState) handleSignalInput(input loopInput) bool {
	// j, k, h and l arrive as movement events that carry their text.
	switch {
	case input.event == loopEventEnter:
		if err := s.applySignalFields(s.signalEditingText); err != nil {
			s.signalError = err.Error()
			return true
		}
		s.focus = loopFocusLogList
		s.recordSignalHistory()
	case input.event == loopEventEsc:
		s.signalError = ""
		s.focus = loopFocusLogList
	case input.event == loopEventHelpToggle:
		s.openHelp()
	case input.event == loopEventBackspace:
		s.signalEditingText, s.signalCursor = deleteRuneBeforeCursor(s.signalEditingText, s.signalCursor)
		s.signalError = ""
	case input.text != "":
		s.signalEditingText, s.signalCursor = insertTextAtCursor(s.signalEditingText, s.signalCursor, input.text)
		s.signalError = ""
	case input.event == loopEventDown:
		s.openSignalHistoryPicker()
	case input.event == loopEventHorizontalLeft:
		s.signalCursor = moveTextCursorLeft(s.signalEditingText, s.signalCursor)
	case input.event == loopEventHorizontalRight:
		s.signalCursor = moveTextCursorRight(s.signalEditingText, s.signalCursor)
	default:
		return false
	}
	return true
}

// handleSignalNotice takes no input. Esc closes the notice and help stays
// reachable, as from any focus.
func (s *loopState) handleSignalNotice(input loopInput) bool {
	switch input.event {
	case loopEventEsc:
		s.focus = loopFocusLogList
	case loopEventHelpToggle:
		s.openHelp()
	default:
		return false
	}
	return true
}

// openSignalInput opens the field list input. Key fields come from the command
// line only, so with signal mode off there is no spec for a field list and a
// notice opens instead.
func (s *loopState) openSignalInput() {
	if !s.signalActive() {
		s.focus = loopFocusSignalNotice
		return
	}
	s.clearSelectionMode()
	s.signalEditingText = s.signalSpec.Fields()
	// Without a field list in effect, restore the last one. History written
	// before the flag split holds key specs, which are not field lists.
	if last := s.inputHistory.Signal.Last; s.signalEditingText == "" {
		if _, err := s.signalSpec.WithFields(last); err == nil {
			s.signalEditingText = last
		}
	}
	s.signalCursor = runeCount(s.signalEditingText)
	s.signalError = ""
	s.focus = loopFocusSignalInput
}

const (
	// signalMaxKeys caps the signal rows (design spec 7.6).
	signalMaxKeys       = 2000
	signalKeyCapMessage = "signal key limit reached; new keys are ignored"
)

func (s *loopState) signalActive() bool {
	return s.signalTable != nil
}

// applySignalSpec turns signal mode on with the given key fields and field
// list. A parse error leaves the current state unchanged.
func (s *loopState) applySignalSpec(keys, fields string) error {
	spec, err := usecase.ParseSignalSpec(keys, s.session.IgnoreCase)
	if err != nil {
		return err
	}
	if spec, err = spec.WithFields(fields); err != nil {
		return err
	}
	return s.setSignalSpec(spec)
}

// applySignalFields replaces the field list and keeps the key fields. A parse
// error leaves the current state unchanged.
func (s *loopState) applySignalFields(fields string) error {
	spec, err := s.signalSpec.WithFields(fields)
	if err != nil {
		return err
	}
	return s.setSignalSpec(spec)
}

// setSignalSpec turns signal mode on, or replaces its spec.
func (s *loopState) setSignalSpec(spec usecase.SignalSpec) error {
	s.clearSelectionMode()
	signalNavigation, err := usecase.NewNavigationState(usecase.NavigationOptions{
		ViewportHeight: s.listHeight,
		DisableFollow:  true,
	})
	if err != nil {
		return err
	}
	// The log list keeps its position, follow included, until signal mode ends.
	if !s.signalActive() {
		s.logNavigation = s.navigation
	}
	s.navigation = signalNavigation
	s.signalSpec = spec
	s.signalTable = usecase.NewSignalTable(usecase.SignalTableOptions{Spec: spec, MaxKeys: signalMaxKeys})
	s.wrapOffset = 0
	s.pushMode(loopModeSignal)
	s.rebuildSignalTable()
	return nil
}

// signalStartup holds the signal values of the command line.
type signalStartup struct {
	keys   string // --signal-mode
	fields string // --fields
}

func startupSignal(options cli.Options) signalStartup {
	return signalStartup{keys: options.SignalMode, fields: options.Fields}
}

// startSignalMode turns signal mode on when --signal-mode was given. The command
// line parser has already rejected bad values.
func (s *loopState) startSignalMode(signal signalStartup) error {
	if signal.keys == "" {
		return nil
	}
	return s.applySignalSpec(signal.keys, signal.fields)
}

func (s *loopState) clearSignalMode() {
	if !s.signalActive() {
		return
	}
	s.dropSignalFeed()
	s.clearSignalKeyCapNotice()
	s.navigation, s.logNavigation = s.logNavigation, nil
	s.signalTable = nil
	s.signalSpec = usecase.SignalSpec{}
	s.signalFreeze = false
	s.signalRebuildPending = false
	s.wrapOffset = 0
	s.removeMode(loopModeSignal)
}

// markSignalTableStale empties the table until records are loaded again.
func (s *loopState) markSignalTableStale() {
	if !s.signalActive() {
		return
	}
	s.dropSignalFeed()
	s.signalTable.Reset()
	s.clearSignalKeyCapNotice()
	s.signalRebuildPending = true
}

func (s *loopState) rebuildSignalTable() {
	s.markSignalTableStale()
	s.seedPendingSignalTable()
}

// seedPendingSignalTable fills a stale table from the loaded records and
// reports whether it did.
func (s *loopState) seedPendingSignalTable() bool {
	if !s.signalRebuildPending || len(s.records) == 0 {
		return false
	}
	s.signalRebuildPending = false
	s.signalTable.SetLogType(s.logType)
	s.signalTable.BeginScan()
	for _, record := range s.records {
		s.signalTable.Apply(record)
	}
	s.signalTable.EndScan()
	s.noteSignalKeyCap()
	s.navigation.SetOutputCount(s.signalTable.Len())
	return true
}

// noteSignalKeyCap reports the key cap once. The table counts every rejected
// record, so reporting each increase would blink.
func (s *loopState) noteSignalKeyCap() {
	if s.signalCapNotified || s.signalTable.RejectedRecords() == 0 {
		return
	}
	s.signalCapNotified = true
	s.setPersistentRuntimeMessage(signalKeyCapMessage)
}

func (s *loopState) clearSignalKeyCapNotice() {
	s.signalCapNotified = false
	if s.runtimeMessage == signalKeyCapMessage {
		s.setPersistentRuntimeMessage("")
	}
}

func (s *loopState) toggleSignalFreeze() {
	if !s.signalActive() {
		return
	}
	s.signalFreeze = !s.signalFreeze
	// Moving rows drop what a selection points at.
	if !s.signalFreeze {
		s.clearSelectionMode()
	}
}

const signalSelectionFrozenOnlyMessage = "press f to freeze before select or copy"

// signalSelectable reports whether rows stand still, and tells the user if not.
func (s *loopState) signalSelectable() bool {
	if !s.signalFreeze {
		s.setTransientRuntimeMessage(signalSelectionFrozenOnlyMessage)
	}
	return s.signalFreeze
}

// toggleSignalSelection picks or unpicks the cursor row.
func (s *loopState) toggleSignalSelection() bool {
	if !s.signalSelectable() || s.cursorRawLine() < 1 {
		return false
	}
	s.selection.TogglePicked(s.cursorRawLine())
	s.syncSelectionMode()
	return true
}

// extendSignalSelection moves the cursor and picks the rows it passes. Picks
// add up, so repeated steps cover every row from where the range started. It
// sets no raw line range, which would mark rows outside those.
func (s *loopState) extendSignalSelection(move usecase.NavigationMove) {
	if !s.signalSelectable() {
		return
	}
	before := s.navigation.CursorOutputIndex()
	s.navigation.Move(move)
	after := s.navigation.CursorOutputIndex()
	if before != after {
		s.wrapOffset = 0
	}
	s.selection.PickRowRange(s.signalRecords(), before, after)
	s.syncSelectionMode()
}

func (s *loopState) copySignalSelection(ctx context.Context) {
	if !s.signalSelectable() {
		return
	}
	result := usecase.CopySelectedRows(ctx, s.clipboard, s.signalRecords(), s.selection, s.cursorRawLine())
	s.setTransientRuntimeMessage(result.Message)
}

// handleSignalSelectionInput handles the selection and copy keys of signal mode
// and reports whether input was one of them.
func (s *loopState) handleSignalSelectionInput(ctx context.Context, input loopInput) bool {
	switch input.event {
	case loopEventShiftUp:
		s.extendSignalSelection(usecase.NavigationMoveUp)
	case loopEventShiftDown:
		s.extendSignalSelection(usecase.NavigationMoveDown)
	case loopEventShiftHome:
		s.extendSignalSelection(usecase.NavigationMoveHome)
	case loopEventShiftEnd:
		s.extendSignalSelection(usecase.NavigationMoveEnd)
	case loopEventSpacePick:
		s.toggleSignalSelection()
	case loopEventCopy:
		s.copySignalSelection(ctx)
	default:
		return false
	}
	return true
}

func (s *loopState) flushSignal() {
	if !s.signalActive() {
		return
	}
	s.noteSignalKeyCap()
	if s.signalFreeze {
		return
	}
	s.signalTable.Flush()
	s.navigation.SetOutputCount(s.signalTable.Len())
}

// signalRecords returns the record of each signal row in row order.
func (s *loopState) signalRecords() []usecase.OutputLogRecord {
	if !s.signalActive() {
		return nil
	}
	rows := s.signalTable.Rows()
	records := make([]usecase.OutputLogRecord, len(rows))
	for i, row := range rows {
		records[i] = row.Record
	}
	return records
}

func (s *loopState) signalKeys() int {
	if !s.signalActive() {
		return 0
	}
	return s.signalTable.Len()
}

// sourceNavigation returns the log list position, which signal mode sets aside.
func (s *loopState) sourceNavigation() *usecase.NavigationState {
	if s.signalActive() {
		return s.logNavigation
	}
	return s.navigation
}

// viewOutputCount is the number of rows that navigation moves over.
func (s *loopState) viewOutputCount() int {
	if s.signalActive() {
		return s.signalTable.Len()
	}
	return s.outputCount()
}

func (s *loopState) visibleSignalLines() []tui.LogLineModel {
	if s.listHeight <= 0 {
		return nil
	}
	rows := s.signalTable.Rows()
	start := min(s.navigation.ScrollOffset(), len(rows))
	end := min(start+s.listHeight, len(rows))

	logs := make([]tui.LogLineModel, 0, end-start)
	matcher := usecase.NewSearchMatcher(s.searchText)
	for index, row := range rows[start:end] {
		record := row.Record
		bookmark, _ := s.bookmarks.SlotForRawLine(record.RawLineNumber)
		// The first range wins an overlap, so search goes before the diff.
		highlights := append(matcher.HighlightRanges(record.Text), row.Highlights...)
		logs = append(logs, tui.LogLineModel{
			RawLineNumber: record.RawLineNumber,
			Bookmark:      bookmark,
			Text:          record.Text,
			Highlights:    usecase.ResolveHighlightRanges(highlights),
			Selected:      s.selectionKind(record.RawLineNumber),
			Cursor:        start+index == s.navigation.CursorOutputIndex(),
			WrapOffset:    s.wrapOffset,
		})
	}
	return logs
}

func (s *loopState) handleLogListInput(ctx context.Context, input loopInput) (bool, bool) {
	// The log list paths below assume rows in raw line order.
	if s.signalActive() && s.handleSignalSelectionInput(ctx, input) {
		return true, false
	}
	switch input.event {
	case loopEventSignalInput:
		s.openSignalInput()
	case loopEventSignalFreeze:
		s.toggleSignalFreeze()
	case loopEventQuit:
		return false, true
	case loopEventUp:
		s.moveNavigation(usecase.NavigationMoveUp)
	case loopEventDown:
		s.moveNavigation(usecase.NavigationMoveDown)
	case loopEventShiftUp:
		s.moveNavigationWithSelection(usecase.NavigationMoveUp)
	case loopEventShiftHome:
		s.moveNavigationWithSelection(usecase.NavigationMoveHome)
	case loopEventShiftEnd:
		s.moveNavigationWithSelection(usecase.NavigationMoveEnd)
	case loopEventShiftDown:
		s.moveNavigationWithSelection(usecase.NavigationMoveDown)
	case loopEventPageUp:
		s.moveNavigation(usecase.NavigationMovePageUp)
	case loopEventPageDown:
		s.moveNavigation(usecase.NavigationMovePageDown)
	case loopEventHome:
		s.moveNavigation(usecase.NavigationMoveHome)
	case loopEventEnd:
		s.moveNavigation(usecase.NavigationMoveEnd)
	case loopEventLast:
		s.moveNavigation(usecase.NavigationMoveLastAndFollow)
	case loopEventBookmarkToggle:
		s.bookmarks.ToggleRawLine(s.cursorRawLine())
	case loopEventHelpToggle:
		s.openHelp()
	case loopEventText:
		if input.text == "?" {
			s.openHelp()
		}
	case loopEventFilterInput:
		s.clearSelectionMode()
		s.filterEditingText = s.filterText
		s.filterCursor = runeCount(s.filterEditingText)
		s.filterError = ""
		s.focus = loopFocusFilterInput
	case loopEventSearchInput:
		s.clearSelectionMode()
		s.searchEditingText = s.searchText
		s.searchCursor = runeCount(s.searchEditingText)
		s.focus = loopFocusSearchInput
	case loopEventSearchNext:
		return s.moveToSearchMatchOrReportBoundary(ctx, usecase.SearchDirectionNext), false
	case loopEventSearchPrevious:
		return s.moveToSearchMatchOrReportBoundary(ctx, usecase.SearchDirectionPrevious), false
	case loopEventWrapToggle:
		s.wrap = !s.wrap
		s.wrapOffset = 0
	case loopEventHorizontalLeft:
		return s.scrollHorizontal(-1), false
	case loopEventHorizontalRight:
		return s.scrollHorizontal(1), false
	case loopEventTab, loopEventShiftTab:
		return s.scrollHorizontalByColumn(input.event == loopEventShiftTab), false
	case loopEventSpacePick:
		if s.background && s.pendingSelect {
			s.intentRevision++
			s.pendingRangeActive = false
			s.selection.ClearRange()
			s.pendingSelectionOps = append(s.pendingSelectionOps, selectionOperation{Kind: selectionToggle, Output: s.navigation.CursorOutputIndex()})
		} else if s.cursorRawLine() >= 1 {
			s.intentRevision++
			s.selection.ClearRange()
			s.selection.TogglePicked(s.cursorRawLine())
			s.syncSelectionMode()
		}
	case loopEventCopy:
		s.copySelection(ctx)
	case loopEventEsc:
		return s.popMode(), false
	default:
		if slot, ok := bookmarkSlotForEvent(input.event); ok {
			return s.moveToBookmark(slot), false
		}
		return false, false
	}
	return true, false
}

func (s *loopState) moveNavigation(move usecase.NavigationMove) {
	s.pendingRangeActive = false
	if s.pendingSelect {
		s.pendingSelectionOps = append(s.pendingSelectionOps, selectionOperation{Kind: selectionClearRange})
	}
	if s.wrap && s.moveWithinWrappedLine(move) {
		return
	}
	before := s.navigation.CursorOutputIndex()
	s.navigation.Move(move)
	if before != s.navigation.CursorOutputIndex() {
		s.wrapOffset = 0
	}
	s.selection.ClearRange()
	s.syncSelectionMode()
}

func (s *loopState) moveNavigationWithSelection(move usecase.NavigationMove) {
	if s.selection == nil {
		s.navigation.Move(move)
		return
	}
	anchor := s.cursorRawLine()
	anchorOutput := s.navigation.CursorOutputIndex()
	if s.pendingSelect && s.pendingRangeActive {
		anchor = s.pendingAnchor
		anchorOutput = s.pendingAnchorOutput
	}
	if rawRange, hasRange := s.selection.Range(); hasRange {
		anchor = rawRange.Start
	}
	s.navigation.Move(move)
	if s.background {
		s.pendingSelect = true
		s.pendingRangeActive = true
		s.pendingAnchor = anchor
		s.pendingAnchorOutput = anchorOutput
		s.pendingSelectionOps = append(s.pendingSelectionOps, selectionOperation{Kind: selectionExtend, AnchorRaw: anchor, AnchorOutput: anchorOutput, Output: s.navigation.CursorOutputIndex()})
		return
	}
	if _, err := s.refreshFromSOT(context.Background()); err != nil {
		s.setPersistentRuntimeMessage(err.Error())
		return
	}
	cursor := s.cursorRawLine()
	if anchor >= 1 && cursor >= 1 {
		s.selection.StartOrUpdateRange(anchor, cursor)
		if s.lineIndex != nil {
			first, last := min(anchor, cursor), max(anchor, cursor)
			err := (selectedFileLines{s.sourcePath, *s.lineIndex}).WalkLines(context.Background(), first, last, func(n int, text string) error {
				if s.filter.Match(text) && !s.selection.IsPicked(n) {
					s.selection.TogglePicked(n)
				}
				return nil
			})
			if err != nil {
				s.setPersistentRuntimeMessage(err.Error())
			}
		} else {
			s.selection.PickRecordRange(s.records, anchor, cursor)
		}
	}
	s.syncSelectionMode()
}

func (s *loopState) pushMode(mode loopMode) {
	s.removeMode(mode)
	s.modeStack = append(s.modeStack, mode)
}

func (s *loopState) removeMode(mode loopMode) {
	if len(s.modeStack) == 0 {
		return
	}
	next := s.modeStack[:0]
	for _, existing := range s.modeStack {
		if existing != mode {
			next = append(next, existing)
		}
	}
	s.modeStack = next
}

func (s *loopState) openHelp() {
	s.helpOpen = true
	s.helpScrollOffset = 0
}

func (s *loopState) handleHelpScroll(input loopInput) bool {
	step := 1
	page := tui.HelpContentHeight(s.listHeight)
	if page < 1 {
		page = 1
	}
	switch input.event {
	case loopEventDown:
		s.scrollHelp(step)
	case loopEventUp:
		s.scrollHelp(-step)
	case loopEventPageDown:
		s.scrollHelp(page)
	case loopEventPageUp:
		s.scrollHelp(-page)
	case loopEventHome:
		s.helpScrollOffset = 0
	case loopEventEnd:
		s.helpScrollOffset = tui.HelpMaxScrollOffset(s.listHeight)
	default:
		return false
	}
	return true
}

func (s *loopState) scrollHelp(delta int) {
	maxOffset := tui.HelpMaxScrollOffset(s.listHeight)
	next := s.helpScrollOffset + delta
	if next < 0 {
		next = 0
	}
	if next > maxOffset {
		next = maxOffset
	}
	s.helpScrollOffset = next
}

func (s *loopState) popMode() bool {
	s.intentRevision++
	s.pendingSelect = false
	s.pendingSelectionOps = nil
	s.pendingSearch = false
	if len(s.modeStack) == 0 {
		if s.selection.HasSelection() {
			s.clearSelectionMode()
			return true
		}
		if strings.TrimSpace(s.searchText) != "" {
			s.clearSearchMode()
			return true
		}
		return false
	}

	mode := s.modeStack[len(s.modeStack)-1]
	s.modeStack = s.modeStack[:len(s.modeStack)-1]
	switch mode {
	case loopModeSelection:
		s.selection.Clear()
	case loopModeSearch:
		s.clearSearchMode()
	case loopModeSignal:
		s.clearSignalMode()
	default:
		return false
	}
	return true
}

func (s *loopState) syncSelectionMode() {
	if s.selection.HasSelection() {
		s.pushMode(loopModeSelection)
		return
	}
	s.removeMode(loopModeSelection)
}

func (s *loopState) clearSelectionMode() {
	s.intentRevision++
	s.pendingSearch = false
	s.pendingSelect = false
	s.pendingSelectionOps = nil
	s.pendingCopy = false
	s.selection.Clear()
	s.removeMode(loopModeSelection)
}

func (s *loopState) clearSearchMode() {
	s.intentRevision++
	s.pendingSearch = false
	s.searchText = ""
	s.searchEditingText = ""
	s.removeMode(loopModeSearch)
}

func (s *loopState) scrollHorizontal(delta int) bool {
	if s.wrap || delta == 0 {
		return false
	}
	oldOffset := s.horizontalOffset
	if delta < 0 {
		s.horizontalOffset += delta
		if s.horizontalOffset < 0 {
			s.horizontalOffset = 0
		}
		return s.horizontalOffset != oldOffset
	}
	maxOffset := max(oldOffset, tui.MaxHorizontalOffset(s.visibleLogLines(), s.width))
	s.horizontalOffset += delta
	if s.horizontalOffset > maxOffset {
		s.horizontalOffset = maxOffset
	}
	return s.horizontalOffset != oldOffset
}

func (s *loopState) scrollHorizontalByColumn(backwards bool) bool {
	if s.wrap {
		return false
	}
	for _, line := range s.visibleLogLines() {
		if line.Cursor {
			offset := tui.HorizontalTabOffset(s.logType, line.Text, s.horizontalOffset, backwards)
			changed := offset != s.horizontalOffset
			s.horizontalOffset = offset
			return changed
		}
	}
	return false
}

func (s *loopState) copySelection(ctx context.Context) {
	if s.background {
		s.pendingCopy = true
		return
	}
	var result usecase.CopyTextResult
	if s.lineIndex != nil {
		result = usecase.CopySelectedFromSource(ctx, s.clipboard, selectedFileLines{s.sourcePath, *s.lineIndex}, s.filter, s.selection, s.cursorRawLine())
	} else {
		result = usecase.CopySelectedLines(ctx, s.clipboard, s.records, s.selection, s.cursorRawLine())
	}
	s.setTransientRuntimeMessage(result.Message)
}

func (s *loopState) moveToSearchMatch(ctx context.Context, direction usecase.SearchDirection) bool {
	if strings.TrimSpace(s.searchText) == "" {
		return false
	}
	if s.signalActive() {
		return s.navigation.MoveToSearchMatch(s.signalRecords(), usecase.NewSearchMatcher(s.searchText), direction)
	}
	if s.background {
		s.pendingSearch = true
		s.selection.ClearRange()
		s.pendingDirection = direction
		return true
	}
	matcher := usecase.NewSearchMatcher(s.searchText)
	if s.fileWindowActive() && s.lineIndex != nil {
		target, moved, err := findRawSearchMatch(ctx, s.sourcePath, *s.lineIndex, matcher, s.navigation.CursorOutputIndex(), direction)
		if err != nil {
			s.setPersistentRuntimeMessage(fmt.Sprintf("search SOT: %v", err))
			return true
		}
		if !moved {
			return false
		}
		return s.moveToOutputIndex(target)
	}
	if s.filteredWindowActive() {
		target, moved, err := s.lineIndex.filtered.Search(ctx, usecase.FilterRequest{Snapshot: s.lineIndex.snapshot, FilterRevision: s.filterRevision}, s.filter, matcher, s.navigation.CursorOutputIndex(), direction)
		if err != nil {
			s.setPersistentRuntimeMessage(fmt.Sprintf("search SOT: %v", err))
			return true
		}
		if !moved {
			return false
		}
		return s.moveToOutputIndex(target)
	}
	if !s.recordsWindowActive() {
		moved := s.navigation.MoveToSearchMatch(s.records, matcher, direction)
		if moved {
			s.selection.ClearRange()
			s.syncSelectionMode()
		}
		return moved
	}

	current := s.navigation.CursorOutputIndex() - s.windowStartOutputIndex
	target, moved := usecase.NavigateSearchMatch(s.records, matcher, current, direction)
	if !moved {
		return false
	}
	return s.moveToOutputIndex(s.windowStartOutputIndex + target)
}

func (s *loopState) moveToSearchMatchOrReportBoundary(ctx context.Context, direction usecase.SearchDirection) bool {
	moved := s.moveToSearchMatch(ctx, direction)
	if moved {
		return true
	}
	if strings.TrimSpace(s.searchText) == "" {
		return false
	}
	s.setTransientRuntimeMessage("no match")
	return true
}

func (s *loopState) moveToBookmark(slot int) bool {
	if s.signalActive() {
		return s.navigation.MoveToBookmark(s.signalRecords(), s.bookmarks, slot)
	}
	if !s.recordsWindowActive() {
		moved := s.navigation.MoveToBookmark(s.records, s.bookmarks, slot)
		if moved {
			s.selection.ClearRange()
			s.syncSelectionMode()
		}
		return moved
	}
	if s.bookmarks == nil {
		return false
	}
	rawLineNumber, ok := s.bookmarks.RawLineForSlot(slot)
	if !ok {
		return false
	}
	for index, record := range s.records {
		if record.RawLineNumber == rawLineNumber {
			return s.moveToOutputIndex(s.windowStartOutputIndex + index)
		}
	}
	return false
}

func (s *loopState) moveToOutputIndex(outputIndex int) bool {
	nav, err := usecase.NewNavigationState(usecase.NavigationOptions{
		OutputCount:       s.viewOutputCount(),
		ViewportHeight:    s.listHeight,
		CursorOutputIndex: outputIndex,
		ScrollOffset:      s.navigation.ScrollOffset(),
		Follow:            false,
		DisableFollow:     s.signalActive(),
	})
	if err != nil {
		return false
	}
	if nav.CursorOutputIndex() == s.navigation.CursorOutputIndex() &&
		nav.ScrollOffset() == s.navigation.ScrollOffset() &&
		nav.Follow() == s.navigation.Follow() {
		return false
	}
	s.navigation = nav
	s.selection.ClearRange()
	s.syncSelectionMode()
	return true
}

func bookmarkSlotForEvent(event loopEvent) (int, bool) {
	switch event {
	case loopEventBookmark1:
		return 1, true
	case loopEventBookmark2:
		return 2, true
	case loopEventBookmark3:
		return 3, true
	case loopEventBookmark4:
		return 4, true
	case loopEventBookmark5:
		return 5, true
	case loopEventBookmark6:
		return 6, true
	case loopEventBookmark7:
		return 7, true
	case loopEventBookmark8:
		return 8, true
	case loopEventBookmark9:
		return 9, true
	default:
		return 0, false
	}
}

func writeFrame(output io.Writer, frame tui.Frame) error {
	if _, err := io.WriteString(output, tui.FrameText(frame)); err != nil {
		return fmt.Errorf("write TUI frame: %w", err)
	}
	return nil
}

func renderLoopRuntimeError(output io.Writer, state *loopState, err error) error {
	state.setPersistentRuntimeMessage(err.Error())
	if writeErr := writeFrame(output, state.renderFrame()); writeErr != nil {
		return fmt.Errorf("%v; render runtime error: %w", err, writeErr)
	}
	return err
}

type loopEventReader struct {
	reader *bufio.Reader
}

func newLoopEventReader(input io.Reader) *loopEventReader {
	if input == nil {
		input = strings.NewReader("")
	}
	return &loopEventReader{reader: bufio.NewReader(input)}
}

func (r *loopEventReader) Next() (loopInput, error) {
	b, err := r.reader.ReadByte()
	if err != nil {
		return eventLoopInput(loopEventUnknown), err
	}
	if b != '<' {
		return byteLoopInput(b), nil
	}
	var builder strings.Builder
	builder.WriteByte(b)
	for {
		next, err := r.reader.ReadByte()
		if err != nil {
			return eventLoopInput(loopEventUnknown), nil
		}
		builder.WriteByte(next)
		if next == '>' {
			return eventLoopInput(namedLoopEvent(builder.String())), nil
		}
	}
}

func eventLoopInput(event loopEvent) loopInput {
	return loopInput{event: event}
}

func namedLoopEvent(token string) loopEvent {
	switch token {
	case "<Esc>":
		return loopEventEsc
	case "<F1>":
		return loopEventHelpToggle
	case "<Up>":
		return loopEventUp
	case "<Down>":
		return loopEventDown
	case "<Enter>":
		return loopEventEnter
	case "<ShiftUp>":
		return loopEventShiftUp
	case "<ShiftHome>":
		return loopEventShiftHome
	case "<ShiftEnd>":
		return loopEventShiftEnd
	case "<ShiftDown>":
		return loopEventShiftDown
	case "<PageUp>":
		return loopEventPageUp
	case "<PageDown>":
		return loopEventPageDown
	case "<Home>":
		return loopEventHome
	case "<End>":
		return loopEventEnd
	case "<Left>":
		return loopEventHorizontalLeft
	case "<Right>":
		return loopEventHorizontalRight
	case "<Tab>":
		return loopEventTab
	case "<ShiftTab>":
		return loopEventShiftTab
	default:
		return loopEventUnknown
	}
}

func byteLoopInput(b byte) loopInput {
	switch b {
	case 0x03:
		return eventLoopInput(loopEventCtrlC)
	case '\n', '\r':
		return eventLoopInput(loopEventEnter)
	case '\t':
		return eventLoopInput(loopEventTab)
	case 0x7f, 0x08:
		return eventLoopInput(loopEventBackspace)
	case 'q':
		return loopInput{event: loopEventQuit, text: string(b)}
	case 'j':
		return loopInput{event: loopEventDown, text: string(b)}
	case 'k':
		return loopInput{event: loopEventUp, text: string(b)}
	case 'G':
		return loopInput{event: loopEventLast, text: string(b)}
	case 'h':
		return loopInput{event: loopEventHorizontalLeft, text: string(b)}
	case 'l':
		return loopInput{event: loopEventHorizontalRight, text: string(b)}
	case 'm':
		return loopInput{event: loopEventBookmarkToggle, text: string(b)}
	case 'w':
		return loopInput{event: loopEventWrapToggle, text: string(b)}
	case ' ':
		return loopInput{event: loopEventSpacePick, text: string(b)}
	case 'c':
		return loopInput{event: loopEventCopy, text: string(b)}
	case 's':
		return loopInput{event: loopEventSignalInput, text: string(b)}
	case 'f':
		return loopInput{event: loopEventSignalFreeze, text: string(b)}
	case ':':
		return loopInput{event: loopEventFilterInput, text: string(b)}
	case '/':
		return loopInput{event: loopEventSearchInput, text: string(b)}
	case 'n':
		return loopInput{event: loopEventSearchNext, text: string(b)}
	case 'p':
		return loopInput{event: loopEventSearchPrevious, text: string(b)}
	case '1':
		return loopInput{event: loopEventBookmark1, text: string(b)}
	case '2':
		return loopInput{event: loopEventBookmark2, text: string(b)}
	case '3':
		return loopInput{event: loopEventBookmark3, text: string(b)}
	case '4':
		return loopInput{event: loopEventBookmark4, text: string(b)}
	case '5':
		return loopInput{event: loopEventBookmark5, text: string(b)}
	case '6':
		return loopInput{event: loopEventBookmark6, text: string(b)}
	case '7':
		return loopInput{event: loopEventBookmark7, text: string(b)}
	case '8':
		return loopInput{event: loopEventBookmark8, text: string(b)}
	case '9':
		return loopInput{event: loopEventBookmark9, text: string(b)}
	default:
		if b >= 0x20 {
			return loopInput{event: loopEventText, text: string(b)}
		}
		return eventLoopInput(loopEventUnknown)
	}
}

func dropLastRune(text string) string {
	if text == "" {
		return ""
	}
	last := 0
	for index := range text {
		last = index
	}
	return text[:last]
}

func (s *loopState) moveWithinWrappedLine(move usecase.NavigationMove) bool {
	delta := 0
	switch move {
	case usecase.NavigationMoveDown:
		delta = 1
	case usecase.NavigationMoveUp:
		delta = -1
	case usecase.NavigationMovePageDown:
		delta = max(1, s.listHeight-1)
	case usecase.NavigationMovePageUp:
		delta = -max(1, s.listHeight-1)
	default:
		return false
	}
	rows := 1
	for _, log := range s.visibleLogLines() {
		if log.Cursor {
			rows = tui.WrappedRowCount(log, s.width)
			break
		}
	}
	next := max(0, min(rows-1, s.wrapOffset+delta))
	if next == s.wrapOffset {
		return false
	}
	s.wrapOffset = next
	nav, _ := usecase.NewNavigationState(usecase.NavigationOptions{OutputCount: s.viewOutputCount(), ViewportHeight: s.listHeight, CursorOutputIndex: s.navigation.CursorOutputIndex(), ScrollOffset: s.navigation.ScrollOffset(), Follow: false, DisableFollow: s.signalActive()})
	s.navigation = nav
	s.selection.ClearRange()
	s.syncSelectionMode()
	return true
}
