package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"logsee/internal/adapter/filesystem"
	"logsee/internal/adapter/tui"
	"logsee/internal/port"
	"logsee/internal/usecase"
)

type selectionOperationKind int

const (
	selectionExtend selectionOperationKind = iota
	selectionToggle
	selectionClearRange
)

type selectionOperation struct {
	Kind                            selectionOperationKind
	AnchorRaw, AnchorOutput, Output int
}
type sourceRequest struct {
	SelectionOps                           []selectionOperation
	IntentRevision, AcknowledgedGeneration uint64
	AnchorOutput                           int
	ID, FilterRevision                     uint64
	Session                                usecase.InputSession
	LogType                                usecase.LogType
	FilterText                             string
	Navigation                             usecase.NavigationOptions
	Search                                 string
	SearchDirection                        usecase.SearchDirection
	SearchRequested                        bool
	Copy, Select                           bool
	Anchor                                 int
	Selection                              *usecase.SelectionState
	Clipboard                              port.ClipboardWriter
}
type sourceResult struct {
	IntentRevision                uint64
	ID, FilterRevision            uint64
	Snapshot                      port.LogSnapshot
	Records                       []usecase.OutputLogRecord
	Start, TotalRaw, TotalMatches int
	Navigation                    *usecase.NavigationState
	LogType                       usecase.LogType
	Selection                     *usecase.SelectionState
	Message                       string
	Replaced, Retry               bool
	Err                           error
}
type sourceJobs struct {
	ctx        context.Context
	cancel     context.CancelFunc
	requests   chan sourceRequest
	results    chan sourceResult
	done       chan struct{}
	mu         sync.Mutex
	active     context.CancelFunc
	latest     uint64
	path       string
	source     *usecase.LogSource
	filtered   *usecase.FilteredSource
	info       os.FileInfo
	generation uint64
	finalType  usecase.LogType
}

func newSourceJobs(ctx context.Context, path string) *sourceJobs {
	return newSourceJobsWithSource(ctx, path, filesystem.NewFileSource(path))
}
func newSourceJobsWithSource(ctx context.Context, path string, raw port.RawPageSource) *sourceJobs {
	ctx, cancel := context.WithCancel(ctx)
	j := &sourceJobs{ctx: ctx, cancel: cancel, path: path, requests: make(chan sourceRequest, 1), results: make(chan sourceResult, 1), done: make(chan struct{}), generation: 1}
	j.source, _ = usecase.NewLogSource(raw)
	j.filtered = usecase.NewFilteredSource(j.source)
	go j.run()
	return j
}
func (j *sourceJobs) Submit(req sourceRequest) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.latest = req.ID
	if j.active != nil {
		j.active()
	}
	select {
	case <-j.requests:
	default:
	}
	select {
	case j.requests <- req:
	case <-j.ctx.Done():
	}
}
func (j *sourceJobs) Close() { j.cancel(); <-j.done }
func (j *sourceJobs) run() {
	defer close(j.done)
	defer close(j.results)
	for {
		select {
		case <-j.ctx.Done():
			return
		case req := <-j.requests:
			j.mu.Lock()
			if req.ID != j.latest {
				j.mu.Unlock()
				continue
			}
			ctx, cancel := context.WithCancel(j.ctx)
			j.active = cancel
			j.mu.Unlock()
			result := j.execute(ctx, req)
			if ctx.Err() == nil {
				select {
				case j.results <- result:
				case <-ctx.Done():
				}
			}
			cancel()
		}
	}
}
func sourceReplaced(before, after os.FileInfo) bool {
	return before != nil && (!os.SameFile(before, after) || after.Size() < before.Size() || after.Size() == before.Size() && !after.ModTime().Equal(before.ModTime()))
}
func (j *sourceJobs) execute(ctx context.Context, req sourceRequest) (result sourceResult) {
	result.ID = req.ID
	result.IntentRevision = req.IntentRevision
	result.FilterRevision = req.FilterRevision
	result.LogType = req.LogType
	info, err := os.Stat(j.path)
	if err != nil {
		result.Err = fmt.Errorf("stat rendered SOT: %w", err)
		return
	}
	result.Replaced = sourceReplaced(j.info, info)
	if result.Replaced {
		j.generation++
	}
	result.Replaced = result.Replaced || req.AcknowledgedGeneration != 0 && req.AcknowledgedGeneration != j.generation
	j.info = info
	size := info.Size()
	if limit, ok := req.Session.PublishedLimit(); ok {
		size = min(size, limit)
	}
	result.Snapshot = port.LogSnapshot{Generation: j.generation, ByteLimit: size}
	if j.finalType != "" {
		result.LogType = j.finalType
	}
	if result.LogType == usecase.LogTypeAuto {
		cfg, e := usecase.ResolveLogTypeConfig("", req.Session.LogTypeConfig)
		if e != nil {
			result.Err = e
			return
		}
		sampler := filesystem.NewFileSource(j.path).WithLimit(func() int64 { return size })
		var lines []string
		if req.Session.Progress().EOF {
			lines, e = sampler.SampleLines(ctx, cfg.ProbeLines)
		} else {
			lines, e = sampler.SampleCompleteLines(ctx, cfg.ProbeLines)
		}
		if e != nil {
			result.Err = e
			return
		}
		if req.Session.Progress().EOF || len(lines) >= cfg.ProbeLines {
			result.LogType, e = usecase.DetectLogType(ctx, sampler, cfg)
			if e != nil {
				result.Err = e
				return
			}
			j.finalType = result.LogType
		}
	}
	filter, e := usecase.CompileFilter(req.FilterText, usecase.FilterOptions{LogType: result.LogType, IgnoreCase: req.Session.IgnoreCase})
	if e != nil {
		result.Err = e
		return
	}
	// A type transition changes level-filter semantics even with the same query.
	revision := req.FilterRevision * 2
	if result.LogType != usecase.LogTypeAuto {
		revision++
	}
	fReq := usecase.FilterRequest{Snapshot: result.Snapshot, FilterRevision: revision}
	emptyFilter := strings.TrimSpace(req.FilterText) == ""
	if emptyFilter {
		result.TotalRaw, err = j.source.Refresh(ctx, result.Snapshot)
		result.TotalMatches = result.TotalRaw
	} else {
		var w usecase.FilterWindow
		w, err = j.filtered.ScanFilter(ctx, fReq, filter)
		result.TotalRaw = w.TotalRawLines
		result.TotalMatches = w.TotalMatches
	}
	if err != nil {
		result.Err = err
		return
	}
	navOptions := req.Navigation
	navOptions.OutputCount = result.TotalMatches
	if result.Replaced {
		navOptions.CursorOutputIndex = 0
		navOptions.ScrollOffset = 0
		req.Selection = usecase.NewSelectionState()
		req.Copy = false
		req.Select = false
	}
	nav, _ := usecase.NewNavigationState(navOptions)
	if req.SearchRequested {
		target, moved, e := j.filtered.Search(ctx, fReq, filter, usecase.NewSearchMatcher(req.Search), nav.CursorOutputIndex(), req.SearchDirection)
		if e != nil {
			result.Err = e
			return
		}
		if moved {
			navOptions.CursorOutputIndex = target
			navOptions.Follow = false
			navOptions.ScrollOffset = nav.ScrollOffset()
			nav, _ = usecase.NewNavigationState(navOptions)
		} else {
			result.Message = "no match"
		}
	}
	result.Navigation = nav
	result.Start = nav.ScrollOffset()
	capacity := usecase.DefaultOutputLogCacheCapacity
	if emptyFilter {
		capacity = req.Navigation.ViewportHeight
	}
	fReq.StartOutputIndex = result.Start
	fReq.Capacity = capacity
	if emptyFilter {
		err = j.source.WalkLines(ctx, result.Snapshot, result.Start+1, result.Start+capacity, func(n int, text string) error {
			result.Records = append(result.Records, usecase.OutputLogRecord{RawLineNumber: n, Text: text})
			return nil
		})
	} else {
		var w usecase.FilterWindow
		w, err = j.filtered.ScanFilter(ctx, fReq, filter)
		result.Records = w.Records
	}
	if err != nil {
		result.Err = err
		return
	}
	cursor := 0
	for i, r := range result.Records {
		if result.Start+i == nav.CursorOutputIndex() {
			cursor = r.RawLineNumber
			break
		}
	}
	resolveRaw := func(output int) (int, error) {
		if output < 0 || output >= result.TotalMatches {
			return 0, nil
		}
		if emptyFilter {
			return output + 1, nil
		}
		seek := fReq
		seek.StartOutputIndex = output
		seek.Capacity = 1
		window, e := j.filtered.ScanFilter(ctx, seek, filter)
		if e != nil {
			return 0, e
		}
		if len(window.Records) == 0 {
			return 0, nil
		}
		return window.Records[0].RawLineNumber, nil
	}
	if req.Select {
		selection := req.Selection
		for _, op := range req.SelectionOps {
			if op.Kind == selectionClearRange {
				selection.ClearRange()
				continue
			}
			end, e := resolveRaw(op.Output)
			if e != nil {
				result.Err = e
				return
			}
			if end == 0 {
				continue
			}
			if op.Kind == selectionToggle {
				selection.ClearRange()
				selection.TogglePicked(end)
				continue
			}
			anchor := op.AnchorRaw
			if anchor == 0 {
				anchor, e = resolveRaw(op.AnchorOutput)
				if e != nil {
					result.Err = e
					return
				}
			}
			if anchor == 0 {
				continue
			}
			selection.StartOrUpdateRange(anchor, end)
			err = j.source.WalkLines(ctx, result.Snapshot, min(anchor, end), max(anchor, end), func(n int, text string) error {
				if filter.Match(text) && !selection.IsPicked(n) {
					selection.TogglePicked(n)
				}
				return nil
			})
			if err != nil {
				result.Err = err
				return
			}
		}
		result.Selection = selection
	}

	if req.Copy {
		copied := usecase.CopySelectedFromSource(ctx, req.Clipboard, snapshotLines{j.source, result.Snapshot}, filter, req.Selection, cursor)
		result.Message = copied.Message
	}
	after, e := os.Stat(j.path)
	if e != nil {
		result.Err = e
		return
	}
	if sourceReplaced(info, after) {
		result.Retry = true
	}
	return
}

type snapshotLines struct {
	source   *usecase.LogSource
	snapshot port.LogSnapshot
}

func (s snapshotLines) WalkLines(ctx context.Context, first, last int, visit func(int, string) error) error {
	return s.source.WalkLines(ctx, s.snapshot, first, last, visit)
}
func sourceJobCanceled(err error) bool { return errors.Is(err, context.Canceled) }

// signalScanBatch bounds the lines that one signal scan job reads, so that the
// UI applies a large source in steps.
const signalScanBatch = 4096

const signalScanErrorPrefix = "signal scan: "

type signalLineSource interface {
	Refresh(context.Context, port.LogSnapshot) (int, error)
	WalkLines(context.Context, port.LogSnapshot, int, int, func(int, string) error) error
}

// signalFeed tracks how far the source has been fed into the signal table. One
// job at a time uses source. The UI loop owns every other field.
type signalFeed struct {
	source  signalLineSource
	logType usecase.LogType // type that the active filter was compiled for
	next    int             // first raw line that is not applied as a complete line
	partial string          // applied text of line next while it had no newline
	mark    int             // next as the previous flush tick saw it

	scanning, due, busy bool
	cancel              context.CancelFunc
}

type signalRequest struct {
	feed     *signalFeed
	source   signalLineSource
	path     string
	session  usecase.InputSession
	filter   usecase.CompiledFilter
	next     int
	partial  string
	scanning bool
}

type signalResult struct {
	feed    *signalFeed
	records []usecase.OutputLogRecord
	next    int
	partial string
	more    bool // complete lines remain after next
	err     error
}

// scanSignalLines reads at most signalScanBatch lines from req.next and returns
// the ones that pass the filter.
func scanSignalLines(ctx context.Context, req signalRequest) (result signalResult) {
	result = signalResult{feed: req.feed, next: req.next, partial: req.partial}
	if result.err = ctx.Err(); result.err != nil {
		return
	}
	// Read EOF before the size. In the other order, an old size could end inside
	// a line that the finished stream has completed since.
	stdio := req.session.Mode == usecase.InputModeStdio
	ended := stdio && req.session.Progress().EOF
	size, err := readableSize(req.session, req.path)
	if err != nil {
		result.err = err
		return
	}
	snapshot := port.LogSnapshot{Generation: 1, ByteLimit: size}
	total, err := req.source.Refresh(ctx, snapshot)
	if err != nil {
		result.err = err
		return
	}
	unterminated, err := lacksFinalNewline(req.path, size)
	if err != nil {
		result.err = err
		return
	}
	// A line without a newline may still be growing, and half a key would make
	// its own row. It is complete when the stream has ended. A file gives no such
	// sign, so only the scan of existing lines takes it.
	end := total
	if unterminated && !ended && (stdio || !req.scanning) {
		end--
	}
	stop := min(end, req.next+signalScanBatch-1)
	if stop < req.next {
		return
	}
	last := ""
	result.err = req.source.WalkLines(ctx, snapshot, req.next, stop, func(n int, text string) error {
		last = text
		applied := n == req.next && req.partial != "" && text == req.partial
		if !applied && req.filter.Match(text) {
			result.records = append(result.records, usecase.OutputLogRecord{RawLineNumber: n, Text: text})
		}
		return nil
	})
	if unterminated && stop == total {
		result.next, result.partial = total, last
	} else {
		result.next, result.partial = stop+1, ""
	}
	result.more = stop < end
	return
}

func lacksFinalNewline(path string, size int64) (bool, error) {
	if size <= 0 {
		return false, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return false, fmt.Errorf("open rendered SOT: %w", err)
	}
	defer file.Close()
	var last [1]byte
	if _, err := file.ReadAt(last[:], size-1); err != nil {
		return false, fmt.Errorf("read rendered SOT: %w", err)
	}
	return last[0] != '\n', nil
}

// pollSignal marks that the source may have new lines.
func (s *loopState) pollSignal() {
	if s.signalFeed != nil {
		s.signalFeed.due = true
	}
}

// signalJob returns the next scan job, or nil when there is nothing to do. The
// first job after signal mode starts, or after the table went stale, rebuilds
// the table from the first line. The caller passes the result to
// applySignalResult.
func (s *loopState) signalJob(ctx context.Context) func() signalResult {
	if !s.signalActive() {
		return nil
	}
	// A level filter means something else once the log type is known.
	if s.signalFeed != nil && s.signalFeed.logType != s.logType && s.filterText != "" {
		s.dropSignalFeed()
	}
	if s.signalFeed == nil && !s.startSignalFeed() {
		return nil
	}
	feed := s.signalFeed
	if !feed.due || feed.busy {
		return nil
	}
	feed.due, feed.busy = false, true
	ctx, feed.cancel = context.WithCancel(ctx)
	cancel := feed.cancel
	request := signalRequest{feed: feed, source: feed.source, path: s.sourcePath, session: s.session, filter: s.filter, next: feed.next, partial: feed.partial, scanning: feed.scanning}
	return func() signalResult {
		defer cancel()
		return scanSignalLines(ctx, request)
	}
}

func (s *loopState) startSignalFeed() bool {
	open := s.newSignalSource
	if open == nil {
		open = func(path string) (signalLineSource, error) {
			return usecase.NewLogSource(filesystem.NewFileSource(path))
		}
	}
	source, err := open(s.sourcePath)
	if err != nil {
		s.setPersistentRuntimeMessage(signalScanErrorPrefix + err.Error())
		return false
	}
	s.signalFeed = &signalFeed{source: source, logType: s.logType, next: 1, scanning: true, due: true}
	// The scan replaces whatever was seeded from the loaded window.
	s.signalRebuildPending = false
	s.clearSignalKeyCapNotice()
	s.signalTable.Reset()
	s.signalTable.BeginScan()
	s.navigation.SetOutputCount(0)
	return true
}

func (s *loopState) dropSignalFeed() {
	if s.signalFeed != nil && s.signalFeed.cancel != nil {
		s.signalFeed.cancel()
	}
	s.signalFeed = nil
}

func (s *loopState) signalScanning() bool {
	return s.signalFeed != nil && s.signalFeed.scanning
}

// applySignalResult feeds the records of a job into the table. It ignores a job
// of a feed that has been dropped.
func (s *loopState) applySignalResult(result signalResult) {
	feed := s.signalFeed
	if feed == nil || result.feed != feed {
		return
	}
	feed.busy = false
	if result.err != nil {
		// The next refresh retries from the same line.
		if !sourceJobCanceled(result.err) {
			s.setPersistentRuntimeMessage(signalScanErrorPrefix + result.err.Error())
		}
		return
	}
	if strings.HasPrefix(s.runtimeMessage, signalScanErrorPrefix) {
		s.setPersistentRuntimeMessage("")
	}
	for _, record := range result.records {
		s.signalTable.Apply(record)
	}
	feed.next, feed.partial = result.next, result.partial
	feed.due = feed.due || result.more
	if !result.more && !s.signalScanAwaitsContent() {
		s.endSignalScan()
	}
	s.noteSignalKeyCap()
}

// signalStreamArriving reports whether a stdio stream is still being copied into
// the SOT. It reads the runtime's own record of the stream, not
// InputSession.Progress, whose EOF is true for every file session because such a
// session has no progress to report (internal/usecase/input.go:142-145).
// newLoopState starts at ReadStateEOF, so a file session never reports an
// arriving stream.
func (s *loopState) signalStreamArriving() bool {
	return s.readState == tui.ReadStateRead
}

// signalScanAwaitsContent reports whether reaching the end of the source proves
// nothing yet, so the scan must stay open. Two cases say it does. A scan that
// has read no line at all has seen an empty source, and the content it exists to
// absorb is still to come; this holds for a file created empty as much as for a
// stdio SOT that the stream has not reached. And while a stdio stream is still
// being copied, the rest of the burst is on its way. Ending the scan in either
// case leaves the records to the live phase, where a key's first flush has no
// baseline to compare against, so a burst that lands inside one flush interval
// shows nothing.
func (s *loopState) signalScanAwaitsContent() bool {
	feed := s.signalFeed
	return feed != nil && (feed.next <= 1 || s.signalStreamArriving())
}

// endSignalScan leaves the scan phase and publishes one row per key, each with
// the change between its last two records.
func (s *loopState) endSignalScan() {
	feed := s.signalFeed
	if feed == nil || !feed.scanning {
		return
	}
	feed.scanning = false
	s.signalTable.EndScan()
	s.navigation.SetOutputCount(s.signalTable.Len())
}

// settleSignalScan ends a scan that waits only for more of an arriving stdio
// stream. The flush tick is the settle point: the feed is idle and the stream
// delivered no line during the whole interval, so the burst has ended. A stream
// that keeps delivering keeps the scan open, exactly as a large file does.
// Silence before the first line settles nothing, because a dump may answer late,
// as `adb logcat -d` does; such a scan ends on the catch-up after its first
// line instead.
func (s *loopState) settleSignalScan() {
	feed := s.signalFeed
	if feed == nil || !feed.scanning || feed.due || feed.busy || feed.next <= 1 {
		return
	}
	if feed.mark != feed.next {
		feed.mark = feed.next
		return
	}
	s.endSignalScan()
}

// scanSignalSource feeds every line that has not been applied yet, and returns
// when the table has caught up with the source.
func (s *loopState) scanSignalSource(ctx context.Context) error {
	s.pollSignal()
	for job := s.signalJob(ctx); job != nil; job = s.signalJob(ctx) {
		result := job()
		s.applySignalResult(result)
		if result.err != nil {
			return result.err
		}
	}
	return nil
}
