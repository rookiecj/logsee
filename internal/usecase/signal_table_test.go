package usecase

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// newTestSignalTable takes "keys" or "keys fields".
func newTestSignalTable(t *testing.T, input string) *SignalTable {
	t.Helper()
	keys, fields, _ := strings.Cut(input, " ")
	spec := mustSignalSpec(t, keys, fields, false)
	return NewSignalTable(SignalTableOptions{Spec: spec, MaxKeys: 2000})
}

func TestSignalTableHighlightsOnlyChangedValueSpans(t *testing.T) {
	table := newTestSignalTable(t, "prop -time_ns")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "time_ns=1 prop=0xA status=0 aux=1"})
	table.Flush()
	second := "time_ns=2 prop=0xA status=1 aux=1"
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: second})
	table.Flush()

	rows := table.Rows()
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	if len(rows[0].Highlights) != 1 {
		t.Fatalf("highlights = %#v, want exactly 1", rows[0].Highlights)
	}
	got := rows[0].Highlights[0]
	if second[got.Start:got.End] != "1" {
		t.Fatalf("highlighted %q, want the status value %q", second[got.Start:got.End], "1")
	}
	if got.Color != SignalDiffColor {
		t.Fatalf("color = %q, want %q", got.Color, SignalDiffColor)
	}
}

func TestSignalTableFirstRecordForKeyHasNoHighlight(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Flush()

	if rows := table.Rows(); len(rows) != 1 || len(rows[0].Highlights) != 0 {
		t.Fatalf("rows = %#v, want 1 row with no highlights", rows)
	}
}

func TestSignalTableApplyDoesNotChangeRowsBeforeFlush(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Flush()
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=1"})

	if got := table.Rows()[0].Record.RawLineNumber; got != 1 {
		t.Fatalf("raw line = %d, want 1 before flush", got)
	}
}

func TestSignalTableFlushAccumulatesEveryChangeSinceLastFlush(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0 aux=1"})
	table.Flush()
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=1 aux=1"})
	table.Apply(OutputLogRecord{RawLineNumber: 3, Text: "prop=0xA status=1 aux=9"})
	table.Flush()

	// 마지막 flush 뒤에 바뀐 필드는 모두 모인다. status 와 aux 가 둘 다 강조되어야 한다.
	// 개수만 세면 엉뚱한 구간을 덮는 강조도 통과한다. 덮은 글자를 확인한다.
	row := table.Rows()[0]
	if len(row.Highlights) != 2 {
		t.Fatalf("highlights = %#v, want 2 accumulated", row.Highlights)
	}
	var covered []string
	for _, highlight := range row.Highlights {
		covered = append(covered, row.Record.Text[highlight.Start:highlight.End])
	}
	if want := []string{"1", "9"}; !reflect.DeepEqual(covered, want) {
		t.Fatalf("highlighted %#v, want %#v (status then aux)", covered, want)
	}
}

func TestSignalTableKeepsFirstArrivalRowOrder(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xB status=0"})
	table.Flush()
	// 두 번째로 도착한 키를 갱신한다. 첫 번째를 갱신하면 "갱신한 행을 맨 앞으로
	// 옮긴다"는 버그가 테스트를 통과해 버린다.
	table.Apply(OutputLogRecord{RawLineNumber: 3, Text: "prop=0xB status=1"})
	table.Flush()

	rows := table.Rows()
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2", len(rows))
	}
	spec, _ := ParseSignalSpec("prop", false)
	firstA, _ := spec.RowKey("prop=0xA")
	secondB, _ := spec.RowKey("prop=0xB")
	if rows[0].Key != firstA || rows[1].Key != secondB {
		t.Fatalf("row order = [%q %q], want [%q %q]", rows[0].Key, rows[1].Key, firstA, secondB)
	}
}

func TestSignalTableDropsHighlightForFieldThatDisappeared(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0 aux=1"})
	table.Flush()
	// aux 가 사라졌고 status 는 그대로다. 사라진 필드로 구간을 만들면 안 된다.
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=0"})
	table.Flush()

	if got := table.Rows()[0].Highlights; len(got) != 0 {
		t.Fatalf("highlights = %#v, want none", got)
	}
}

func TestSignalTableSkipsLineWithoutKeyField(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "layer=vhal status=0"})
	table.Flush()

	if got := table.Len(); got != 0 {
		t.Fatalf("Len() = %d, want 0", got)
	}
}

func TestSignalTableHighlightsNewlyAppearedField(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Flush()
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=0 aux=7"})
	table.Flush()

	if got := len(table.Rows()[0].Highlights); got != 1 {
		t.Fatalf("highlights = %d, want 1 for the new field", got)
	}
}

func TestSignalTableHonoursMaxKeysInLivePhase(t *testing.T) {
	spec, err := ParseSignalSpec("prop", false)
	if err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	table := NewSignalTable(SignalTableOptions{Spec: spec, MaxKeys: 1})

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xB status=0"})
	table.Apply(OutputLogRecord{RawLineNumber: 3, Text: "prop=0xA status=1"})
	table.Flush()

	rows := table.Rows()
	if table.Len() != 1 || len(rows) != 1 {
		t.Fatalf("Len() = %d, rows = %#v, want only the first key", table.Len(), rows)
	}
	if rows[0].Key != "0xA" || rows[0].Record.RawLineNumber != 3 {
		t.Fatalf("row = %#v, want key 0xA updated to line 3", rows[0])
	}
}

func TestSignalTableIgnoreCaseComparesValuesAndKeepsOriginalText(t *testing.T) {
	spec, err := ParseSignalSpec("prop", true)
	if err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	table := NewSignalTable(SignalTableOptions{Spec: spec, MaxKeys: 2000})

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA state=ON"})
	table.Flush()
	second := "PROP=0XA State=on"
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: second})
	table.Flush()

	rows := table.Rows()
	if len(rows) != 1 || rows[0].Record.Text != second {
		t.Fatalf("rows = %#v, want 1 row showing %q", rows, second)
	}
	if len(rows[0].Highlights) != 0 {
		t.Fatalf("highlights = %#v, want none for a case-only difference", rows[0].Highlights)
	}
}

func TestSignalTablePairsRepeatedFieldsInOrder(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA v=1 v=2"})
	table.Flush()
	second := "prop=0xA 상태=켜짐 v=1 v=3"
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: second})
	table.Flush()

	got := table.Rows()[0].Highlights
	if len(got) != 1 || second[got[0].Start:got[0].End] != "3" {
		t.Fatalf("highlights = %#v, want only the second v value", got)
	}
}

// coveredSignalText returns the text under each highlight of a row, so that a
// span that moved cannot pass as the same highlight.
func coveredSignalText(row SignalRow) []string {
	var covered []string
	for _, highlight := range row.Highlights {
		covered = append(covered, row.Record.Text[highlight.Start:highlight.End])
	}
	return covered
}

func TestSignalTableIdleFlushKeepsHighlights(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Flush()
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=1"})
	table.Flush()
	table.Flush()

	if got, want := coveredSignalText(table.Rows()[0]), []string{"1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %#v after an idle flush, want %#v", got, want)
	}
}

// A line without a row key and a rejected key give the table nothing to show.
func TestSignalTableIgnoredRecordsKeepHighlights(t *testing.T) {
	spec, err := ParseSignalSpec("prop", false)
	if err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	table := NewSignalTable(SignalTableOptions{Spec: spec, MaxKeys: 1})
	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Flush()
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=1"})
	table.Flush()

	table.Apply(OutputLogRecord{RawLineNumber: 3, Text: "layer=vhal status=2"})
	table.Apply(OutputLogRecord{RawLineNumber: 4, Text: "prop=0xB status=3"})
	table.Flush()

	if got, want := coveredSignalText(table.Rows()[0]), []string{"1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %#v, want %#v", got, want)
	}
}

// A highlight belongs to the record its row shows, so a flush that another key
// triggered leaves it alone. The row still holds the same record, and the change
// it marks is still the change between that record and the one before it.
// Replaces TestSignalTableFlushWithArrivalClearsOlderHighlights, which asserted
// the opposite: see the BUG-018 round-2 report for why that erase is not
// required by PRD.md 7.9 and is what hid a burst spanning several flushes.
func TestSignalTableKeepsHighlightOfAKeyThatReceivedNothing(t *testing.T) {
	table := newTestSignalTable(t, "prop")
	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Flush()
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=1"})
	table.Flush()

	table.Apply(OutputLogRecord{RawLineNumber: 3, Text: "prop=0xB status=0"})
	table.Flush()

	rows := table.Rows()
	if len(rows) != 2 {
		t.Fatalf("rows = %#v, want 2 rows", rows)
	}
	if got, want := coveredSignalText(rows[0]), []string{"1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("first row highlighted %#v after a flush it got no record in, want %#v", got, want)
	}
	if len(rows[1].Highlights) != 0 {
		t.Fatalf("second row highlighted %#v, want none on a key's first record", rows[1].Highlights)
	}
}

// A burst that lands inside one flush interval is the BUG-018 shape seen from
// the table. The key's first record has nothing to compare against, so the next
// one in the same interval becomes the comparison, exactly as it does during a
// forward scan. Without this, a source that was empty when the table was built
// shows a bare list of last lines.
func TestSignalTableBurstInsideOneIntervalDiffsTheFirstArrival(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0 aux=1"})
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=1 aux=1"})
	table.Flush()

	rows := table.Rows()
	if len(rows) != 1 || rows[0].Record.RawLineNumber != 2 {
		t.Fatalf("rows = %#v, want one row holding raw line 2", rows)
	}
	if got, want := coveredSignalText(rows[0]), []string{"1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %#v, want %#v", got, want)
	}
}

// A burst that lands before the key has ever been flushed is an interval like any
// other: state leaves idle and comes back, and is marked although the first and
// last records agree.
func TestSignalTableBurstBeforeTheFirstFlushAccumulates(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	for i, text := range []string{
		"prop=0xA state=idle seq=1",
		"prop=0xA state=busy seq=2",
		"prop=0xA state=idle seq=3",
	} {
		table.Apply(OutputLogRecord{RawLineNumber: i + 1, Text: text})
	}
	table.Flush()

	rows := table.Rows()
	if len(rows) != 1 || rows[0].Record.RawLineNumber != 3 {
		t.Fatalf("rows = %#v, want one row holding raw line 3", rows)
	}
	if got, want := coveredSignalText(rows[0]), []string{"idle", "3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %#v, want %#v", got, want)
	}
}

// Every line is compared with the line before it, and everything that changed
// inside the interval shows at once (PRD.md 7.9).
func TestSignalTableShowsEveryChangeOfALaterInterval(t *testing.T) {
	table := newTestSignalTable(t, "prop")
	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0 aux=0"})
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=1 aux=0"})
	table.Flush()

	table.Apply(OutputLogRecord{RawLineNumber: 3, Text: "prop=0xA status=2 aux=1"})
	table.Apply(OutputLogRecord{RawLineNumber: 4, Text: "prop=0xA status=3 aux=1"})
	table.Flush()

	// aux changed on the first line of the interval only, status on both.
	if got, want := coveredSignalText(table.Rows()[0]), []string{"3", "1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %#v, want %#v", got, want)
	}
}

func TestSignalTableEndScanWithoutArrivalsShowsExistingRows(t *testing.T) {
	table := newTestSignalTable(t, "prop")
	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Flush()

	table.BeginScan()
	table.EndScan()

	if got := table.Len(); got != 1 {
		t.Fatalf("Len() = %d, want the existing row back after the scan", got)
	}
}

func TestSignalTableResetDropsRows(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Flush()
	table.Reset()

	if table.Len() != 0 || len(table.Rows()) != 0 {
		t.Fatalf("Len() = %d, want an empty table after Reset", table.Len())
	}
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=1"})
	table.Flush()
	if rows := table.Rows(); len(rows) != 1 || len(rows[0].Highlights) != 0 {
		t.Fatalf("rows = %#v, want a fresh row with no highlights", rows)
	}
}

func TestSignalDiffColorIsNotASearchColor(t *testing.T) {
	if IsSearchColorName(SignalDiffColor) {
		t.Fatalf("%q collides with a search color name", SignalDiffColor)
	}
}

func TestSignalTableScanPhaseDiffsLastTwoRecords(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.BeginScan()
	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0 aux=1"})
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=0 aux=2"})
	last := "prop=0xA status=1 aux=2"
	table.Apply(OutputLogRecord{RawLineNumber: 3, Text: last})
	table.EndScan()

	rows := table.Rows()
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	if rows[0].Record.RawLineNumber != 3 {
		t.Fatalf("raw line = %d, want the last record 3", rows[0].Record.RawLineNumber)
	}
	if len(rows[0].Highlights) != 1 {
		t.Fatalf("highlights = %#v, want exactly 1 (status only)", rows[0].Highlights)
	}
	got := rows[0].Highlights[0]
	if last[got.Start:got.End] != "1" {
		t.Fatalf("highlighted %q, want %q", last[got.Start:got.End], "1")
	}
}

func TestSignalTableScanPhaseEmitsNoRowsBeforeEndScan(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.BeginScan()
	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Flush() // scan 중 flush 는 무시된다
	if rows := table.Rows(); len(rows) != 0 {
		t.Fatalf("rows = %#v, want none during scan", rows)
	}

	table.EndScan()
	if got := len(table.Rows()); got != 1 {
		t.Fatalf("rows after EndScan = %d, want 1", got)
	}
}

// scan 단계의 판별자는 이 테스트가 아니라 ...DiffsLastTwoRecords 다. 레코드가
// 하나뿐이면 scan 이든 live 든 baseline 이 없어서 결과가 같다. 이 테스트는
// "한 번만 본 키는 강조하지 않는다"를 고정한다.
func TestSignalTableSingleRecordKeyHasNoHighlight(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.BeginScan()
	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.EndScan()

	if got := len(table.Rows()[0].Highlights); got != 0 {
		t.Fatalf("highlights = %d, want 0", got)
	}
}

func TestSignalTableResetLeavesScanPhase(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.BeginScan()
	table.Reset()
	// Reset 이 scan 을 끄지 않으면 Flush 가 무시되어 행이 0개가 된다.
	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Flush()

	if got := len(table.Rows()); got != 1 {
		t.Fatalf("rows after Reset = %d, want 1; the table is stuck in the scan phase", got)
	}
}

func TestSignalTableEndScanWithoutBeginScanKeepsVisibleHighlights(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Flush()
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=1"})
	table.Flush()
	if got := len(table.Rows()[0].Highlights); got != 1 {
		t.Fatalf("highlights before EndScan = %d, want 1", got)
	}

	// 짝이 안 맞는 EndScan 은 주기 밖 flush 를 일으켜 보이던 강조를 지운다.
	table.EndScan()

	if got := len(table.Rows()[0].Highlights); got != 1 {
		t.Fatalf("highlights after a stray EndScan = %d, want the visible 1 to survive", got)
	}
}

func TestSignalTableRejectsNewKeysAtCapButKeepsUpdatingExistingOnes(t *testing.T) {
	spec, _ := ParseSignalSpec("prop", false)
	table := NewSignalTable(SignalTableOptions{Spec: spec, MaxKeys: 2})

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xB status=0"})
	table.Flush()
	table.Apply(OutputLogRecord{RawLineNumber: 3, Text: "prop=0xC status=0"}) // 거절
	table.Apply(OutputLogRecord{RawLineNumber: 4, Text: "prop=0xC status=1"}) // 같은 새 키, 또 거절
	table.Apply(OutputLogRecord{RawLineNumber: 5, Text: "prop=0xA status=1"}) // 갱신은 통과
	table.Flush()

	if got := table.Len(); got != 2 {
		t.Fatalf("Len() = %d, want 2 at cap", got)
	}
	// 레코드를 센다. 키를 세면 2가 아니라 1이 된다. 서로 다른 키를 기억하려면
	// 메모리가 무한히 늘어서 상한의 목적을 깬다.
	if got := table.RejectedRecords(); got != 2 {
		t.Fatalf("RejectedRecords() = %d, want 2 rejected records", got)
	}
	if got := table.Rows()[0].Record.RawLineNumber; got != 5 {
		t.Fatalf("existing key raw line = %d, want 5", got)
	}
}

func TestSignalTableReturnsToLivePhaseAfterEndScan(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.BeginScan()
	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0 aux=1"})
	table.EndScan()
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=1 aux=1"})
	table.Apply(OutputLogRecord{RawLineNumber: 3, Text: "prop=0xA status=1 aux=9"})
	table.Flush()

	// A table still scanning would ignore Flush, or compare only lines 2 and 3.
	row := table.Rows()[0]
	var covered []string
	for _, highlight := range row.Highlights {
		covered = append(covered, row.Record.Text[highlight.Start:highlight.End])
	}
	if want := []string{"1", "9"}; row.Record.RawLineNumber != 3 || !reflect.DeepEqual(covered, want) {
		t.Fatalf("line %d highlighted %#v, want line 3 with %#v", row.Record.RawLineNumber, covered, want)
	}
}

func TestSignalTableHidesRowsWhenScanStartsAfterFlush(t *testing.T) {
	table := newTestSignalTable(t, "prop")

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Flush()
	table.BeginScan()
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=1"})
	table.Apply(OutputLogRecord{RawLineNumber: 3, Text: "prop=0xA status=2"})

	if rows := table.Rows(); len(rows) != 0 || table.Len() != 0 {
		t.Fatalf("Len() = %d, rows = %#v, want none during scan", table.Len(), rows)
	}
}

func TestSignalTableCountsEveryRejectedRecordUntilReset(t *testing.T) {
	spec, err := ParseSignalSpec("prop", false)
	if err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	table := NewSignalTable(SignalTableOptions{Spec: spec, MaxKeys: 1})

	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA status=0"})
	table.Apply(OutputLogRecord{RawLineNumber: 2, Text: "prop=0xA status=1"})
	table.Apply(OutputLogRecord{RawLineNumber: 3, Text: "layer=vhal status=0"})
	if got := table.RejectedRecords(); got != 0 {
		t.Fatalf("RejectedRecords() = %d, want 0 for updates and unkeyed lines", got)
	}
	table.Apply(OutputLogRecord{RawLineNumber: 4, Text: "prop=0xB status=0"})
	table.Apply(OutputLogRecord{RawLineNumber: 5, Text: "prop=0xC status=0"})
	table.Apply(OutputLogRecord{RawLineNumber: 6, Text: "prop=0xB status=1"})
	if got := table.RejectedRecords(); got != 3 {
		t.Fatalf("RejectedRecords() = %d, want 3", got)
	}
	table.Reset()
	if got := table.RejectedRecords(); got != 0 {
		t.Fatalf("RejectedRecords() = %d, want 0 after Reset", got)
	}
}

// flushSignalLines applies first and flushes it, then applies rest inside one
// flush interval and returns the single row of the next flush.
func flushSignalLines(t *testing.T, table *SignalTable, first string, rest ...string) SignalRow {
	t.Helper()
	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: first})
	table.Flush()
	for i, text := range rest {
		table.Apply(OutputLogRecord{RawLineNumber: i + 2, Text: text})
	}
	table.Flush()
	rows := table.Rows()
	if len(rows) != 1 {
		t.Fatalf("rows = %#v, want 1", rows)
	}
	return rows[0]
}

// The measured defect of EPIC-034: both ends of the interval hold status=0, so
// comparing only the ends never sees that status moved.
func TestSignalTableHighlightsAFieldThatChangedAndRevertedInsideAnInterval(t *testing.T) {
	row := flushSignalLines(t, newTestSignalTable(t, "prop"),
		"prop=0xA status=0 aux=5",
		"prop=0xA status=1 aux=5",
		"prop=0xA status=0 aux=5",
	)

	// The span shows the same value as the baseline. The user accepted this: a
	// highlight means the field moved during the interval.
	start := strings.Index(row.Record.Text, "status=") + len("status=")
	want := []HighlightRange{{Start: start, End: start + 1, Color: SignalDiffColor}}
	if row.Record.RawLineNumber != 3 || !reflect.DeepEqual(row.Highlights, want) {
		t.Fatalf("row = %#v, want raw line 3 with %#v", row, want)
	}
	if got := row.Record.Text[start : start+1]; got != "0" {
		t.Fatalf("highlighted value %q, want the baseline value 0", got)
	}
}

func TestSignalTableHighlightsAFieldChangedOnlyOnAMiddleLine(t *testing.T) {
	row := flushSignalLines(t, newTestSignalTable(t, "prop"),
		"prop=0xA mode=a aux=5 seq=1",
		"prop=0xA mode=a aux=5 seq=2",
		"prop=0xA mode=b aux=5 seq=3",
		"prop=0xA mode=a aux=5 seq=4",
		"prop=0xA mode=a aux=5 seq=5",
	)

	// aux never moved on any line, so it is not marked.
	if got, want := coveredSignalText(row), []string{"a", "5"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %#v, want %#v (mode then seq)", got, want)
	}
	if got := row.Highlights[0].Start; got != strings.Index(row.Record.Text, "mode=")+len("mode=") {
		t.Fatalf("first highlight starts at %d, want the mode value", got)
	}
}

func TestSignalTableForgetsTheChangedFieldsAtFlush(t *testing.T) {
	table := newTestSignalTable(t, "prop")
	flushSignalLines(t, table, "prop=0xA status=0", "prop=0xA status=1")

	table.Apply(OutputLogRecord{RawLineNumber: 3, Text: "prop=0xA status=1"})
	table.Flush()

	// The fade goes on: the change is not counted as new again.
	if got, want := spanAges(table.Rows()[0]), map[string]int{"1": 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ages = %v, want %v: nothing changed in this interval", got, want)
	}
}

func TestSignalTableHighlightsAFieldThatLeftAndCameBack(t *testing.T) {
	row := flushSignalLines(t, newTestSignalTable(t, "prop"),
		"prop=0xA status=0 aux=5",
		"prop=0xA aux=5",
		"prop=0xA status=0 aux=5",
	)

	if got, want := coveredSignalText(row), []string{"0"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %#v, want %#v", got, want)
	}
}

func TestSignalTableAccumulatesRepeatedFieldsByOccurrence(t *testing.T) {
	row := flushSignalLines(t, newTestSignalTable(t, "prop"),
		"prop=0xA v=1 v=2",
		"prop=0xA v=1 v=3",
		"prop=0xA v=1 v=2",
	)

	start := strings.LastIndex(row.Record.Text, "v=") + len("v=")
	want := []HighlightRange{{Start: start, End: start + 1, Color: SignalDiffColor}}
	if !reflect.DeepEqual(row.Highlights, want) {
		t.Fatalf("highlights = %#v, want only the second v: %#v", row.Highlights, want)
	}
}

// A scan still compares a key's last two samples only.
func TestSignalTableScanDoesNotAccumulateOlderChanges(t *testing.T) {
	table := newTestSignalTable(t, "prop")
	table.BeginScan()
	for i, text := range []string{
		"prop=0xA status=0 seq=1",
		"prop=0xA status=1 seq=2",
		"prop=0xA status=1 seq=3",
	} {
		table.Apply(OutputLogRecord{RawLineNumber: i + 1, Text: text})
	}
	table.EndScan()

	if got, want := coveredSignalText(table.Rows()[0]), []string{"3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %#v after the scan, want %#v", got, want)
	}

	// The next live interval compares with the last scanned line.
	table.Apply(OutputLogRecord{RawLineNumber: 4, Text: "prop=0xA status=0 seq=3"})
	table.Apply(OutputLogRecord{RawLineNumber: 5, Text: "prop=0xA status=1 seq=3"})
	table.Flush()
	// seq is still fading from the scan.
	if got, want := spanAges(table.Rows()[0]), map[string]int{"1": 0, "3": 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ages = %v after the live interval, want %v", got, want)
	}
}

// PRD.md 10: the state of a key must not grow with the number of lines, even
// when every line brings new field names.
func TestSignalTableChangedFieldsStayWithinOneLine(t *testing.T) {
	table := newTestSignalTable(t, "prop")
	table.Apply(OutputLogRecord{RawLineNumber: 1, Text: "prop=0xA a=0 b=0"})
	table.Flush()

	for i := range 1000 {
		text := "prop=0xA f" + strconv.Itoa(i) + "=1 g" + strconv.Itoa(i) + "=2"
		table.Apply(OutputLogRecord{RawLineNumber: i + 2, Text: text})
		if got := len(table.entries[0].changed); got > 2 {
			t.Fatalf("changed fields = %d after line %d, want at most the 2 on that line", got, i+2)
		}
	}
}

// status is the same on the last two lines, so neither the ends of the interval
// nor its last two lines differ in it.
func TestSignalTableKeepsARevertedFieldMarkedThroughLaterLines(t *testing.T) {
	row := flushSignalLines(t, newTestSignalTable(t, "prop"),
		"prop=0xA status=0 seq=1",
		"prop=0xA status=1 seq=2",
		"prop=0xA status=0 seq=3",
		"prop=0xA status=0 seq=4",
	)

	if got, want := coveredSignalText(row), []string{"0", "4"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("highlighted %#v, want %#v", got, want)
	}
}

// spanAges maps each highlighted text of row to its age.
func spanAges(row SignalRow) map[string]int {
	ages := map[string]int{}
	for _, h := range row.Highlights {
		ages[row.Record.Text[h.Start:h.End]] = h.Age
	}
	return ages
}

// One change, then no arrivals at all: the span is shown at ages 0 to 7 and is
// gone at the eighth refresh. A one character value and a twelve character value
// take the same number of refreshes and keep their extent.
func TestSignalTableFadesAHighlightWithoutAnyArrival(t *testing.T) {
	table := newTestSignalTable(t, "prop")
	row := flushSignalLines(t, table,
		"prop=0xA s=0 id=aaaaaaaaaaaa",
		"prop=0xA s=1 id=bbbbbbbbbbbb",
	)
	first := row.Highlights
	if len(first) != 2 || first[0].Age != 0 || first[1].Age != 0 {
		t.Fatalf("highlights = %#v, want 2 at age 0", first)
	}

	for refresh := 1; refresh < 8; refresh++ {
		table.Flush()
		got := table.Rows()[0].Highlights
		if len(got) != 2 {
			t.Fatalf("refresh %d: highlights = %#v, want 2", refresh, got)
		}
		for i, h := range got {
			want := first[i]
			want.Age = refresh
			if h != want {
				t.Fatalf("refresh %d: highlight = %#v, want %#v", refresh, h, want)
			}
		}
	}
	table.Flush()
	if got := table.Rows()[0].Highlights; len(got) != 0 {
		t.Fatalf("highlights = %#v at the eighth refresh, want none", got)
	}
}

// Another key that keeps arriving neither holds nor hurries the fade.
func TestSignalTableFadesAQuietKeyWhileAnotherKeyArrives(t *testing.T) {
	table := newTestSignalTable(t, "prop")
	flushSignalLines(t, table, "prop=0xA s=0", "prop=0xA s=1")

	for refresh := 1; refresh <= 8; refresh++ {
		table.Apply(OutputLogRecord{RawLineNumber: 2 + refresh, Text: "prop=0xB n=" + strconv.Itoa(refresh)})
		table.Flush()
		got := spanAges(table.Rows()[0])
		want := map[string]int{"1": refresh}
		if refresh == 8 {
			want = map[string]int{}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("refresh %d: ages = %v, want %v", refresh, got, want)
		}
	}
}

func TestSignalTableAgesEachFieldOnItsOwn(t *testing.T) {
	table := newTestSignalTable(t, "prop")
	flushSignalLines(t, table, "prop=0xA a=0 b=0", "prop=0xA a=1 b=0")
	step := func(text string, want map[string]int) {
		t.Helper()
		if text != "" {
			table.Apply(OutputLogRecord{RawLineNumber: 9, Text: text})
		}
		table.Flush()
		if got := spanAges(table.Rows()[0]); !reflect.DeepEqual(got, want) {
			t.Fatalf("after %q: ages = %v, want %v", text, got, want)
		}
	}

	step("", map[string]int{"1": 1})
	step("prop=0xA a=1 b=2", map[string]int{"1": 2, "2": 0})
	// Lines that change nothing do not restart a fade. The first one differs
	// in the field order, so the spans follow the fields.
	step("prop=0xA b=2 a=1", map[string]int{"1": 3, "2": 1})
	// A second change returns that field, and only it, to full strength.
	step("prop=0xA b=2 a=7", map[string]int{"7": 0, "2": 2})
	step("", map[string]int{"7": 1, "2": 3})
}
