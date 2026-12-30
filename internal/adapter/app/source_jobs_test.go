package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"logsee/internal/adapter/filesystem"
	"logsee/internal/adapter/tui"
	"logsee/internal/port"
	"logsee/internal/usecase"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestFilterReplacementDropsStaleResult(t *testing.T) {
	s := reviewState(t)
	s.filterRevision = 2
	m := teaLoopModel{ctx: context.Background(), state: s, jobs: &sourceJobs{}, requestID: 2}
	next, _ := m.Update(sourceResult{ID: 1, FilterRevision: 1, Records: []usecase.OutputLogRecord{{RawLineNumber: 9, Text: "stale"}}})
	if next.(teaLoopModel).state.records[0].Text == "stale" {
		t.Fatal("obsolete filter result applied")
	}
}

type blockingSource struct{ started chan struct{} }

func (s *blockingSource) Path() string                        { return "blocked" }
func (s *blockingSource) Size(context.Context) (int64, error) { return 4, nil }
func (s *blockingSource) ReadAt(ctx context.Context, _ int64, _ int) ([]byte, error) {
	select {
	case <-s.started:
	default:
		close(s.started)
	}
	<-ctx.Done()
	return nil, ctx.Err()
}
func TestQuitCancelsSlowScan(t *testing.T) {
	path := writeLoopLog(t, "one\n")
	raw := &blockingSource{started: make(chan struct{})}
	jobs := newSourceJobsWithSource(context.Background(), path, raw)
	jobs.Submit(sourceRequest{ID: 1, LogType: usecase.LogTypePlain, Selection: usecase.NewSelectionState()})
	<-raw.started
	done := make(chan struct{})
	go func() { jobs.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("active source scan did not stop")
	}
}
func TestFileFollowRefreshesWithoutKey(t *testing.T) {
	path := writeLoopLog(t, "one\n")
	jobs := newSourceJobs(context.Background(), path)
	defer jobs.Close()
	req := sourceRequest{ID: 1, LogType: usecase.LogTypePlain, Navigation: usecase.NavigationOptions{ViewportHeight: 2, Follow: true}, Selection: usecase.NewSelectionState()}
	jobs.Submit(req)
	first := <-jobs.results
	if first.Err != nil {
		t.Fatal(first.Err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	file.WriteString("two\nthree\n")
	file.Close()
	req.ID++
	jobs.Submit(req)
	next := <-jobs.results
	if next.Err != nil || next.TotalRaw != 3 || next.Navigation.CursorOutputIndex() != 2 || next.Records[len(next.Records)-1].Text != "three" {
		t.Fatalf("append result=%+v", next)
	}
	// Replacement at the same byte length must invalidate source coordinates.
	replacement := path + ".new"
	os.WriteFile(replacement, []byte("new\nnew\nnew\n"), 0600)
	os.Rename(replacement, path)
	req.ID++
	jobs.Submit(req)
	next = <-jobs.results
	if next.Err != nil || !next.Replaced || next.Records[0].Text != "new" {
		t.Fatalf("replacement result=%+v", next)
	}
}

func TestStdioCursorStaysOnPausedLineWhenAppendUpdatesMtimeFirst(t *testing.T) {
	stream := startStdinStream(t)
	const initial = "one\ntwo\nthree\n"
	stream.publish(t, initial, len(initial))
	ctx := context.Background()
	state, err := newLoopState(ctx, stream.session, stream.sourcePath, usecase.LogTypePlain, 120, 10, asyncRecordLimit, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	jobs := newSourceJobs(ctx, stream.sourcePath)
	defer jobs.Close()
	model := teaLoopModel{ctx: ctx, state: state, jobs: jobs}
	update := func(msg tea.Msg) {
		next, _ := model.Update(msg)
		model = next.(teaLoopModel)
	}
	applyRefresh := func() {
		t.Helper()
		select {
		case result := <-jobs.results:
			if result.Err != nil {
				t.Fatal(result.Err)
			}
			update(result)
		case <-time.After(time.Second):
			t.Fatal("source refresh did not finish")
		}
	}
	model.submitSource()
	applyRefresh()
	update(tea.KeyMsg{Type: tea.KeyEnd})
	applyRefresh()
	update(tea.KeyMsg{Type: tea.KeyUp})
	applyRefresh()
	if state.navigation.Follow() || state.cursorRawLine() != 2 {
		t.Fatalf("after Up: cursor=%d follow=%t", state.cursorRawLine(), state.navigation.Follow())
	}
	generation := model.appliedGeneration

	// A stat during an append can observe a new mtime before the size grows.
	info, err := os.Stat(stream.sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	stamp := info.ModTime().Add(time.Second)
	if err := os.Chtimes(stream.sourcePath, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	model.submitSource()
	applyRefresh()
	if got := state.cursorRawLine(); got != 2 {
		t.Fatalf("cursor moved to line %d before new log bytes arrived, want 2", got)
	}

	const appended = "four\n"
	stream.publish(t, appended, len(initial)+len(appended))
	model.submitSource()
	applyRefresh()
	if state.navigation.Follow() || state.cursorRawLine() != 2 || state.totalRawLines != 4 || model.appliedGeneration != generation {
		t.Fatalf("after append: cursor=%d follow=%t lines=%d generation=%d (want %d)",
			state.cursorRawLine(), state.navigation.Follow(), state.totalRawLines, model.appliedGeneration, generation)
	}
}

func kvLogLines(n int) []string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("prop=0x%X status=%d", i%(n/10), i)
	}
	return lines
}

// distinctKeyLines gives every line its own key. A test list is 7 rows high, so
// keys past row 7 are keys that the seed from the loaded window cannot have.
func distinctKeyLines(n int) []string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("prop=%d status=0", i)
	}
	return lines
}

func appendLog(t *testing.T, path, content string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open log: %v", err)
	}
	defer file.Close()
	if _, err := file.WriteString(content); err != nil {
		t.Fatalf("append log: %v", err)
	}
}

// countingLineSource counts the lines that the scan reads.
type countingLineSource struct {
	signalLineSource
	read  *int
	onRow func()
}

func (s countingLineSource) WalkLines(ctx context.Context, snap port.LogSnapshot, first, last int, visit func(int, string) error) error {
	return s.signalLineSource.WalkLines(ctx, snap, first, last, func(n int, text string) error {
		*s.read++
		if s.onRow != nil {
			s.onRow()
		}
		return visit(n, text)
	})
}

func countSignalReads(t *testing.T, state *loopState, onRow func()) *int {
	t.Helper()
	read := new(int)
	state.newSignalSource = func(path string) (signalLineSource, error) {
		source, err := usecase.NewLogSource(filesystem.NewFileSource(path))
		return countingLineSource{signalLineSource: source, read: read, onRow: onRow}, err
	}
	return read
}

func scanSignal(t *testing.T, state *loopState) {
	t.Helper()
	if err := state.scanSignalSource(context.Background()); err != nil {
		t.Fatalf("scan: %v", err)
	}
}

func TestSignalScanBuildsTableFromWholeFile(t *testing.T) {
	last := "prop=0xA status=1 aux=2"
	state := newSignalLoopState(t, []string{
		"prop=0xA status=0 aux=1",
		"prop=0xA status=0 aux=2",
		last,
	}, "prop")

	scanSignal(t, state)

	rows := state.visibleLogLines()
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].RawLineNumber != 3 {
		t.Fatalf("raw line = %d, want 3", rows[0].RawLineNumber)
	}
	if len(rows[0].Highlights) != 1 {
		t.Fatalf("highlights = %#v, want exactly 1 (status only)", rows[0].Highlights)
	}
	got := rows[0].Highlights[0]
	if last[got.Start:got.End] != "1" {
		t.Fatalf("highlighted %q, want %q", last[got.Start:got.End], "1")
	}
}

func TestSignalScanReplacesTheOneScreenSeed(t *testing.T) {
	state := newSignalLoopState(t, distinctKeyLines(30), "prop")
	if got := state.signalTable.Len(); got >= 30 {
		t.Fatalf("seeded Len() = %d, the fixture must exceed one screen", got)
	}

	scanSignal(t, state)

	if got := state.signalTable.Len(); got != 30 {
		t.Fatalf("Len() = %d, want 30", got)
	}
}

func TestSignalScanAppliesActiveFilter(t *testing.T) {
	state := newSignalLoopState(t, []string{
		"prop=0xA keep=1", "prop=0xB keep=0",
	}, "prop")
	state.filterEditingText = "keep:1"
	if !state.applyFilterEditingText() {
		t.Fatalf("apply filter failed: %s", state.filterError)
	}

	scanSignal(t, state)

	if got := state.signalTable.Len(); got != 1 {
		t.Fatalf("Len() = %d, want 1 filtered key", got)
	}
}

func TestSignalScanOnStdioSotReadsExistingLines(t *testing.T) {
	// 20 keys on a 7-row list, so the seed alone cannot pass.
	logPath := writeLoopLog(t, strings.Join(distinctKeyLines(20), "\n")+"\n")
	state, err := newLoopState(context.Background(),
		usecase.InputSession{Mode: usecase.InputModeStdio, SOTPath: logPath},
		logPath, usecase.LogTypePlain, 200, 10, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}
	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}

	scanSignal(t, state)

	if got := state.signalTable.Len(); got != 20 {
		t.Fatalf("Len() = %d, want 20 keys from the existing SOT", got)
	}
}

// newArrivingStdioLoopState gives a stdio session whose stream is still being
// copied into the SOT. Catching up with the SOT means nothing there: the rest
// of the burst is still on its way. BUG-018 lives in that gap.
func newArrivingStdioLoopState(t *testing.T, content string) *loopState {
	t.Helper()
	path := writeLoopLog(t, content)
	state, err := newLoopState(context.Background(),
		usecase.InputSession{Mode: usecase.InputModeStdio, SOTPath: path},
		path, usecase.LogTypePlain, 200, 10, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}
	state.readState = tui.ReadStateRead
	return state
}

func TestSignalScanCoversAStdioBurstThatLandsAfterTheFeedStarted(t *testing.T) {
	state := newArrivingStdioLoopState(t, "")
	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}

	// The feed opens the SOT while the stream has written nothing, so its scan
	// ends with nothing applied. The burst then lands in the live phase.
	scanSignal(t, state)

	// Three records, so the comparison pair is visible: state leaves idle and
	// comes back, which only the last two records can show.
	appendLog(t, state.sourcePath, "prop=0xA state=idle seq=1\nprop=0xA state=busy seq=2\nprop=0xA state=idle seq=3\n")
	state.pollSignal()
	scanSignal(t, state)
	state.flushSignal()

	rows := state.visibleLogLines()
	if len(rows) != 1 || rows[0].RawLineNumber != 3 {
		t.Fatalf("rows = %#v, want one key at raw line 3", rows)
	}
	want := []string{"idle", "3"}
	if got := highlightedTexts(rows[0], usecase.SignalDiffColor); !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %#v, want %#v: the change between records 2 and 3", got, want)
	}
}

// TestSignalScanPublishesRowsWhileAStdioStreamKeepsArriving pins the live stream
// that never pauses, the shape of `adb logcat | logsee --signal prop`. Rows must
// appear while the stream is still arriving, not after the producer exits.
func TestSignalScanPublishesRowsWhileAStdioStreamKeepsArriving(t *testing.T) {
	state := newArrivingStdioLoopState(t, "")
	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}

	// Five flush ticks with a line arriving before each one: no quiet interval.
	for i := range 5 {
		appendLog(t, state.sourcePath, fmt.Sprintf("prop=0xA status=%d\n", i))
		state.pollSignal()
		scanSignal(t, state)
		state.flushSignal()
	}

	if state.signalScanning() {
		t.Fatal("the scan never ended on a stream that keeps arriving")
	}
	rows := state.visibleLogLines()
	if len(rows) != 1 {
		t.Fatalf("rows = %d after five ticks of an arriving stream, want one row per key", len(rows))
	}
	if got := highlightedTexts(rows[0], usecase.SignalDiffColor); len(got) == 0 {
		t.Fatalf("row %q carries no highlight while the stream is arriving", rows[0].Text)
	}
}

// TestSignalScanCoversAFileThatWasEmptyWhenTheTableWasBuilt is the file half of
// BUG-018. A file created empty and then written is never rescued by the feed
// restart at signalJob, because an empty file is detected as plain and no log
// type transition follows, so only the scan boundary can save it.
func TestSignalScanCoversAFileThatWasEmptyWhenTheTableWasBuilt(t *testing.T) {
	path := writeLoopLog(t, "")
	state, err := newLoopState(context.Background(),
		usecase.InputSession{Mode: usecase.InputModeFile, SOTPath: path},
		path, usecase.LogTypePlain, 200, 10, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}
	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}

	scanSignal(t, state)

	appendLog(t, path, "prop=0xA state=idle seq=1\nprop=0xA state=busy seq=2\nprop=0xA state=idle seq=3\n")
	state.pollSignal()
	scanSignal(t, state)
	state.flushSignal()

	rows := state.visibleLogLines()
	if len(rows) != 1 || rows[0].RawLineNumber != 3 {
		t.Fatalf("rows = %#v, want one key at raw line 3", rows)
	}
	want := []string{"idle", "3"}
	if got := highlightedTexts(rows[0], usecase.SignalDiffColor); !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %#v, want %#v: the change between records 2 and 3", got, want)
	}
}

// TestSignalScanRebuildsEveryKeyAfterTheFeedResetsTheSeed guards the second path
// of BUG-018. startSignalFeed resets whatever seedPendingSignalTable filled from
// the loaded window, which it must, because the feed rescans from line 1 and
// applying a record twice would push a key's baseline onto its own duplicate.
// The reset may therefore not lose anything: the rescan must restore every key,
// including those the one-screen seed never held, and their highlights with them.
func TestSignalScanRebuildsEveryKeyAfterTheFeedResetsTheSeed(t *testing.T) {
	var lines []string
	for i := range 20 {
		lines = append(lines,
			fmt.Sprintf("prop=%d status=0", i),
			fmt.Sprintf("prop=%d status=1", i))
	}
	state := newSignalLoopState(t, lines, "prop")
	state.readState = tui.ReadStateRead // a stdio stream that has not ended
	seeded := state.signalTable.Len()
	if seeded == 0 || seeded >= 20 {
		t.Fatalf("seeded Len() = %d, want a partial one-screen seed", seeded)
	}

	scanSignal(t, state)
	state.flushSignal()

	if got := state.signalTable.Len(); got != 20 {
		t.Fatalf("Len() = %d after the rescan, want every one of the 20 keys", got)
	}
	rows := state.visibleLogLines()
	if len(rows) == 0 {
		t.Fatal("the reset left the table empty")
	}
	for i, row := range rows {
		if got := highlightedTexts(row, usecase.SignalDiffColor); len(got) != 1 || got[0] != "1" {
			t.Fatalf("row %d (%q) highlighted %#v, want the changed status value only", i, row.Text, got)
		}
	}
}

// TestSignalKeepsEveryKeyHighlightedAcrossABurstThatSpansTicks is the large
// burst in miniature. Its deliveries straddle flush ticks, so each key is news
// in a different interval. Every row must still carry its change at the end: a
// flush that one key triggered may not erase another key's highlight.
func TestSignalKeepsEveryKeyHighlightedAcrossABurstThatSpansTicks(t *testing.T) {
	state := newArrivingStdioLoopState(t, "")
	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}
	scanSignal(t, state)

	for _, burst := range []string{
		"prop=0xA status=0\nprop=0xA status=1\n",
		"prop=0xB status=0\nprop=0xB status=1\n",
	} {
		appendLog(t, state.sourcePath, burst)
		state.pollSignal()
		scanSignal(t, state)
		state.flushSignal() // a tick between two deliveries of the same burst
	}

	rows := state.visibleLogLines()
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2 keys", len(rows))
	}
	for i, row := range rows {
		if got := highlightedTexts(row, usecase.SignalDiffColor); len(got) != 1 || got[0] != "1" {
			t.Fatalf("row %d highlighted %#v, want the changed status value only", i, got)
		}
	}
}

// TestSignalHighlightsALateStdioDump covers `adb logcat -d`, which answers after
// a pause. The silence passes several flush ticks before the first line, and the
// burst must still show each key's change when it lands.
func TestSignalHighlightsALateStdioDump(t *testing.T) {
	state := newArrivingStdioLoopState(t, "")
	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}
	scanSignal(t, state)

	for range 4 { // four silent flush ticks
		state.flushSignal()
	}

	appendLog(t, state.sourcePath, "prop=0xA status=0\nprop=0xA status=1\n")
	state.pollSignal()
	scanSignal(t, state)
	state.flushSignal()

	rows := state.visibleLogLines()
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1 key", len(rows))
	}
	if got := highlightedTexts(rows[0], usecase.SignalDiffColor); len(got) != 1 || got[0] != "1" {
		t.Fatalf("highlighted %#v, want the changed status value only", got)
	}
}

func TestTeaLoopStartupSignalHighlightsAStdioBurstThatLandsAfterInit(t *testing.T) {
	state := newArrivingStdioLoopState(t, "")
	mustStartSignal(t, state, signalStartup{keys: "prop"})
	jobs := newSourceJobs(context.Background(), state.sourcePath)
	t.Cleanup(jobs.Close)
	model := teaLoopModel{ctx: context.Background(), state: state, jobs: jobs}

	// Init starts the feed against the still empty SOT.
	current := pumpSignal(t, model, model.Init(), func() bool {
		return state.signalFeed != nil && !state.signalFeed.busy
	})

	appendLog(t, state.sourcePath, "prop=0xA status=0\nprop=0xA status=1\n")
	current, cmd := current.Update(fileRefreshMsg{})
	pumpSignal(t, current, cmd, func() bool {
		current.Update(signalFlushMsg{}) // the flush that publishes the burst
		return state.signalTable.Len() == 1
	})

	rows := state.visibleLogLines()
	if got := highlightedTexts(rows[0], usecase.SignalDiffColor); len(got) != 1 || got[0] != "1" {
		t.Fatalf("highlighted %#v, want the changed status value only", got)
	}
}

func TestSignalScanRereadsOnlyTheAppendedLines(t *testing.T) {
	state := newSignalLoopState(t, []string{
		"prop=0xA status=0", "prop=0xA status=1", "prop=0xA status=2",
	}, "prop")
	read := countSignalReads(t, state, nil)
	scanSignal(t, state)
	if *read != 3 {
		t.Fatalf("first scan read %d lines, want 3", *read)
	}

	appendLog(t, state.sourcePath, "prop=0xA status=3\n")
	*read = 0
	scanSignal(t, state)

	if *read != 1 {
		t.Fatalf("second scan read %d lines, want 1", *read)
	}
	state.flushSignal()
	rows := state.visibleLogLines()
	if len(rows) != 1 || rows[0].RawLineNumber != 4 {
		t.Fatalf("rows = %#v, want one key at raw line 4", rows)
	}
}

func TestSignalScanWaitsForTheEndOfAGrowingLine(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xAA status=0"}, "prop")
	scanSignal(t, state)

	appendLog(t, state.sourcePath, "prop=0xB")
	scanSignal(t, state)
	appendLog(t, state.sourcePath, "B status=1\n")
	scanSignal(t, state)
	state.flushSignal()

	rows := state.visibleLogLines()
	if len(rows) != 2 || rows[1].Text != "prop=0xBB status=1" {
		t.Fatalf("rows = %#v, want 0xAA and the whole 0xBB line only", rows)
	}
}

func TestSignalScanTakesAnUnterminatedLastLine(t *testing.T) {
	path := writeLoopLog(t, "prop=0xA status=0\nprop=0xA status=1")
	state, err := newLoopState(context.Background(),
		usecase.InputSession{Mode: usecase.InputModeFile, SOTPath: path},
		path, usecase.LogTypePlain, 200, 10, unboundedRecordLimit, "")
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}
	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}
	scanSignal(t, state)
	highlighted := state.visibleLogLines()[0].Highlights

	// The newline alone is no news, so the highlight must stay.
	appendLog(t, path, "\n")
	scanSignal(t, state)
	state.flushSignal()

	rows := state.visibleLogLines()
	if rows[0].RawLineNumber != 2 || len(highlighted) != 1 || len(rows[0].Highlights) != 1 {
		t.Fatalf("rows = %#v, first highlights = %#v", rows, highlighted)
	}
}

func TestSignalScanStopsOnCancelledContext(t *testing.T) {
	state := newSignalLoopState(t, kvLogLines(5000), "prop")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := state.scanSignalSource(ctx); err == nil {
		t.Fatal("scanSignalSource(cancelled ctx) = nil error, want context error")
	}
}

func TestSignalScanStopsMidway(t *testing.T) {
	state := newSignalLoopState(t, kvLogLines(5000), "prop")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var read *int
	read = countSignalReads(t, state, func() {
		if *read == 10 {
			cancel()
		}
	})

	err := state.scanSignalSource(ctx)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if *read > 11 {
		t.Fatalf("read %d lines after cancel at 10", *read)
	}
}

func TestSignalScanPublishesOnlyWhenCaughtUp(t *testing.T) {
	state := newSignalLoopState(t, distinctKeyLines(signalScanBatch+10), "prop")
	state.pollSignal()

	state.applySignalResult(state.signalJob(context.Background())())
	state.flushSignal() // the 250ms tick can arrive between two batches
	if got := state.signalTable.Len(); got != 0 || !state.signalScanning() {
		t.Fatalf("after one batch: Len() = %d, scanning = %v", got, state.signalScanning())
	}
	if text := tui.FrameText(state.renderFrame()); !strings.Contains(text, "/?") {
		t.Fatalf("frame = %q, want the counting mark", text)
	}

	state.applySignalResult(state.signalJob(context.Background())())
	if got := state.signalTable.Len(); got != signalMaxKeys || state.signalScanning() {
		t.Fatalf("after all batches: Len() = %d, scanning = %v", got, state.signalScanning())
	}
	if job := state.signalJob(context.Background()); job != nil {
		t.Fatal("a caught-up scan offers another job before the next refresh")
	}
}

func TestSignalScanDropsAResultFromBeforeAFilterChange(t *testing.T) {
	state := newSignalLoopState(t, []string{"prop=0xA keep=1", "prop=0xB keep=0"}, "prop")
	state.pollSignal()
	stale := state.signalJob(context.Background())()

	state.filterEditingText = "keep:1"
	state.applyFilterEditingText()
	state.pollSignal()
	job := state.signalJob(context.Background())
	state.applySignalResult(stale)
	state.applySignalResult(job())

	if got := state.signalTable.Len(); got != 1 {
		t.Fatalf("Len() = %d, want 1 filtered key", got)
	}
}

// pumpSignal runs the commands of the model and feeds scan results back until
// done reports true.
func pumpSignal(t *testing.T, model tea.Model, cmd tea.Cmd, done func() bool) tea.Model {
	t.Helper()
	for round := 0; round < 5 && !done(); round++ {
		var next []tea.Cmd
		for _, msg := range batchMessages(cmd) {
			if result, ok := msg.(signalResult); ok {
				var c tea.Cmd
				model, c = model.Update(result)
				next = append(next, c)
			}
		}
		cmd = tea.Batch(next...)
	}
	if !done() {
		t.Fatal("the commands of the model never completed the signal scan")
	}
	return model
}

func teaSignalModel(t *testing.T, spec string) teaLoopModel {
	t.Helper()
	state := newPlainLoopState(t, distinctKeyLines(30))
	mustStartSignal(t, state, signalStartup{keys: spec})
	jobs := newSourceJobs(context.Background(), state.sourcePath)
	t.Cleanup(jobs.Close)
	return teaLoopModel{ctx: context.Background(), state: state, jobs: jobs}
}

func TestTeaLoopStartupSignalScansAndFollowsAppends(t *testing.T) {
	model := teaSignalModel(t, "prop")
	state := model.state
	current := pumpSignal(t, model, model.Init(), func() bool { return state.signalTable.Len() == 30 })

	appendLog(t, state.sourcePath, "prop=99 status=0\n")
	current, cmd := current.Update(fileRefreshMsg{})
	current = pumpSignal(t, current, cmd, func() bool {
		current.Update(signalFlushMsg{})
		return state.signalTable.Len() == 31
	})
}

func TestTeaLoopSignalEntryStartsTheScan(t *testing.T) {
	// Init is not run, so the scan can only start from the Enter key.
	model := teaSignalModel(t, "prop")
	var current tea.Model = model
	var cmd tea.Cmd
	for _, key := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune("s")},
		{Type: tea.KeyRunes, Runes: []rune("status")},
		{Type: tea.KeyEnter},
	} {
		// submitSource needs a live job runner, so keep the source side idle.
		current, cmd = current.Update(key)
	}

	pumpSignal(t, current, cmd, func() bool { return model.state.signalKeys() == 30 })
}

func TestInitialFrameScansTheWholeSource(t *testing.T) {
	path := writeLoopLog(t, strings.Join(distinctKeyLines(30), "\n")+"\n")
	frame, err := buildInitialFrame(context.Background(),
		usecase.InputSession{Mode: usecase.InputModeFile, SOTPath: path},
		path, usecase.LogTypePlain, 200, 10, t.TempDir(), signalStartup{keys: "prop"})
	if err != nil {
		t.Fatalf("build frame: %v", err)
	}
	if text := tui.FrameText(frame); !strings.Contains(text, "keys:30") {
		t.Fatalf("frame = %q, want keys:30", text)
	}
}

type lockedBuffer struct {
	mu      sync.Mutex
	builder strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.builder.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.builder.String()
}

func TestInteractiveLoopScansInTheBackground(t *testing.T) {
	path := writeLoopLog(t, strings.Join(distinctKeyLines(30), "\n")+"\n")
	keys, keyWriter := io.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output := &lockedBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- runInteractiveLoop(ctx,
			usecase.InputSession{Mode: usecase.InputModeFile, SOTPath: path},
			path, usecase.LogTypePlain, 200, 10, keys, output, nil, nil, t.TempDir(), signalStartup{keys: "prop"})
	}()

	for !strings.Contains(output.String(), "keys:30") {
		select {
		case <-ctx.Done():
			t.Fatal("the loop never showed keys:30")
		case <-time.After(10 * time.Millisecond):
		}
	}
	keyWriter.Close()
	if err := <-done; err != nil {
		t.Fatalf("loop: %v", err)
	}
}

// stdinStream runs a stdio session that the test feeds by hand.
type stdinStream struct {
	session    usecase.InputSession
	sourcePath string
	writer     *io.PipeWriter
}

func startStdinStream(t *testing.T) stdinStream {
	t.Helper()
	session, sourcePath, closeInput, err := openInputSession(usecase.InputRequest{OutPath: writeLoopLog(t, "")})
	if err != nil {
		t.Fatalf("open stdio session: %v", err)
	}
	input, writer := io.Pipe()
	stream := startStdioStream(context.Background(), session, input)
	t.Cleanup(func() {
		writer.Close()
		_ = stream.stop()
		closeInput()
	})
	return stdinStream{session: session, sourcePath: sourcePath, writer: writer}
}

func (s stdinStream) waitFor(t *testing.T, done func(port.SourceProgress) bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !done(s.session.Progress()) {
		select {
		case <-deadline:
			t.Fatalf("stream progress = %+v", s.session.Progress())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// publish writes text and waits until all total bytes are in the SOT.
func (s stdinStream) publish(t *testing.T, text string, total int) {
	t.Helper()
	if _, err := io.WriteString(s.writer, text); err != nil {
		t.Fatalf("write stdin: %v", err)
	}
	s.waitFor(t, func(p port.SourceProgress) bool { return p.PublishedBytes >= int64(total) })
}

func (s stdinStream) signalState(t *testing.T) *loopState {
	t.Helper()
	state, err := newLoopState(context.Background(), s.session, s.sourcePath, usecase.LogTypePlain, 200, 10, unboundedRecordLimit, t.TempDir())
	if err != nil {
		t.Fatalf("new loop state: %v", err)
	}
	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}
	return state
}

// A running stream publishes bytes that can end inside a line. Even the first
// scan must wait for the rest of that line.
func TestSignalScanWaitsForAStreamingLine(t *testing.T) {
	stream := startStdinStream(t)
	const published = "prop=0xAA status=0\nprop=0xB"
	stream.publish(t, published, len(published))
	state := stream.signalState(t)

	scanSignal(t, state)

	if got := state.signalTable.Len(); got != 1 {
		t.Fatalf("Len() = %d, want 1: the unfinished line must not make a key", got)
	}
}

// The end of a stream completes its last line, which gets no newline.
func TestSignalScanTakesTheLastLineWhenTheStreamEnds(t *testing.T) {
	stream := startStdinStream(t)
	const first, tail = "prop=0xA status=0\n", "prop=0xB status=0"
	stream.publish(t, first, len(first))
	state := stream.signalState(t)
	scanSignal(t, state)

	stream.publish(t, tail, len(first)+len(tail))
	scanSignal(t, state)
	state.flushSignal()
	if got := state.signalTable.Len(); got != 1 {
		t.Fatalf("Len() before EOF = %d, want 1: the line can still grow", got)
	}

	stream.writer.Close()
	stream.waitFor(t, func(p port.SourceProgress) bool { return p.EOF })
	scanSignal(t, state)
	state.flushSignal()

	rows := state.visibleLogLines()
	if len(rows) != 2 || rows[1].Text != tail {
		t.Fatalf("rows after EOF = %#v, want the last line as a second key", rows)
	}
}

// A stdio stream has the type auto until enough lines have arrived, so signal
// mode can start before the type is known. The rows read until then must be read
// again when it resolves to adb.
func TestSignalRescansWhenLogTypeResolvesToADB(t *testing.T) {
	first := "03-17 16:13:38.811  1702  2395 D vhal:  prop=0xAA cid=3"
	second := "03-17 16:13:39.811  1702  2395 D vhal:  prop=0xAA cid=4"
	state := newPlainLoopState(t, []string{first, second})
	state.logType = usecase.LogTypeAuto
	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}
	scanSignal(t, state)

	state.logType = usecase.LogTypeADB
	scanSignal(t, state)

	rows := state.visibleLogLines()
	if len(rows) != 1 {
		t.Fatalf("rows = %#v, want 1", rows)
	}
	if got, want := highlightedTexts(rows[0], usecase.SignalDiffColor), []string{"4"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %q, want %q", got, want)
	}
}

// The rows seeded from the loaded records, before the first scan, skip the
// prefix too.
func TestSignalSeedSkipsADBPrefix(t *testing.T) {
	state := newPlainLoopState(t, []string{
		"03-17 16:13:38.811  1702  2395 D vhal:  prop=0xAA cid=3",
		"03-17 16:13:39.811  1702  2395 D vhal:  prop=0xAA cid=4",
	})
	state.logType = usecase.LogTypeADB

	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}

	rows := state.visibleLogLines()
	if len(rows) != 1 {
		t.Fatalf("rows = %#v, want 1", rows)
	}
	if got, want := highlightedTexts(rows[0], usecase.SignalDiffColor), []string{"4"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %q, want %q", got, want)
	}
}

// EPIC-034: three lines inside one flush interval, the middle one differs. The
// lines reach the table through the live feed jobs, not through a scan.
func TestSignalLiveFeedHighlightsAFieldThatChangedAndReverted(t *testing.T) {
	state := newArrivingStdioLoopState(t, "prop=0xA status=0 aux=5\n")
	if err := state.applySignalSpec("prop", ""); err != nil {
		t.Fatalf("apply signal spec: %v", err)
	}
	scanSignal(t, state)

	for _, line := range []string{"prop=0xA status=1 aux=5\n", "prop=0xA status=0 aux=5\n"} {
		appendLog(t, state.sourcePath, line)
		state.pollSignal()
		scanSignal(t, state)
	}
	state.flushSignal()

	rows := state.visibleLogLines()
	if len(rows) != 1 || rows[0].RawLineNumber != 3 {
		t.Fatalf("rows = %#v, want one key at raw line 3", rows)
	}
	if got, want := highlightedTexts(rows[0], usecase.SignalDiffColor), []string{"0"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %#v, want %#v", got, want)
	}
}
