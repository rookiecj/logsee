package usecase

import "slices"

// SignalDiffColor marks a value that changed since the last flush. It is not a
// search color name, so it cannot collide with a user search color.
const SignalDiffColor = "signal"

// SignalRow is the flushed state of one key. Key groups rows and may be
// lowercased, so display Record.Text instead. Highlights are byte offsets into
// Record.Text.
type SignalRow struct {
	Key        string
	Record     OutputLogRecord
	Highlights []HighlightRange
}

// SignalTableOptions configures a SignalTable.
type SignalTableOptions struct {
	Spec    SignalSpec
	MaxKeys int // row cap; 0 or less rejects every key, so the caller must set it
}

// SignalTable holds one row per key, in the order the keys first arrived. It
// keeps at most two records per key: a baseline and the latest one. The baseline
// is the last flushed record, or the previous arrival during a scan.
type SignalTable struct {
	options  SignalTableOptions
	entries  []signalEntry
	index    map[string]int // key to position in entries
	flushed  int            // leading entries that have been flushed
	scanning bool
	pending  bool // a record arrived since the last flush
	rejected int
}

type signalEntry struct {
	row         SignalRow // row.Record is the baseline if hasBaseline
	latest      OutputLogRecord
	hasBaseline bool
	published   bool // a flush has shown this key at least once
	pending     bool // a record arrived for this key since its last flush
}

// NewSignalTable returns an empty table.
func NewSignalTable(options SignalTableOptions) *SignalTable {
	return &SignalTable{options: options, index: map[string]int{}}
}

// SetLogType sets the resolved type of the input. Keys and highlights depend on
// it, so call it only on a table with no records.
func (t *SignalTable) SetLogType(logType LogType) {
	t.options.Spec = t.options.Spec.WithLogType(logType)
}

// Apply records the latest line of its key without changing Rows. A line with no
// row key is skipped, and at MaxKeys a new key is rejected. Each arrival pushes
// the baseline to the record before it until a flush has shown the key, so the
// key's first appearance reports the change between its last two records. That
// is what a forward scan does, and a key that arrives as a burst before any
// flush needs the same treatment: comparing against its first record instead
// would report "unchanged" for a value that left and came back. Once a flush has
// shown the key the base is that flush, so everything that changed inside an
// interval shows at once.
func (t *SignalTable) Apply(record OutputLogRecord) {
	key, ok := t.options.Spec.RowKey(record.Text)
	if !ok {
		return
	}
	if i, ok := t.index[key]; ok {
		entry := &t.entries[i]
		if t.scanning || !entry.published {
			entry.row.Record = entry.latest
			entry.hasBaseline = true
		}
		entry.latest = record
		entry.pending, t.pending = true, true
		return
	}
	if len(t.entries) >= t.options.MaxKeys {
		t.rejected++
		return
	}
	t.index[key] = len(t.entries)
	t.entries = append(t.entries, signalEntry{row: SignalRow{Key: key}, latest: record, pending: true})
	t.pending = true
}

// Flush publishes the latest record of each key that received one and highlights
// the values that differ from the baseline. It does nothing during a scan, or
// when no record arrived since the last flush. A key that received nothing is
// left alone, so its row keeps the record it shows and the highlight that marks
// what changed in it; news about one key is no reason to erase another's.
func (t *SignalTable) Flush() {
	if t.scanning || !t.pending {
		return
	}
	t.pending = false
	for i := range t.entries {
		entry := &t.entries[i]
		if !entry.pending {
			continue
		}
		entry.pending = false
		entry.row.Highlights = nil
		if entry.hasBaseline {
			entry.row.Highlights = t.diff(entry.row.Record.Text, entry.latest.Text)
		}
		entry.row.Record = entry.latest
		entry.hasBaseline, entry.published = true, true
	}
	t.flushed = len(t.entries)
}

// BeginScan starts the scan phase, used while existing lines are read at once.
// Rows stays empty until EndScan.
func (t *SignalTable) BeginScan() {
	t.scanning = true
	t.flushed = 0
}

// EndScan flushes once, so each key shows the change between its last two
// records, and returns to the live phase. Outside a scan it does nothing, so a
// stray call cannot clear the visible highlights early.
func (t *SignalTable) EndScan() {
	if !t.scanning {
		return
	}
	t.scanning = false
	t.pending = true // BeginScan hid the rows, so publish even without arrivals
	t.Flush()
}

// RejectedRecords returns how many records were rejected because their key was new
// and the table was full. A rejected key counts again each time it arrives,
// which keeps memory bounded.
func (t *SignalTable) RejectedRecords() int {
	return t.rejected
}

// Rows returns a copy of the flushed rows.
func (t *SignalTable) Rows() []SignalRow {
	rows := make([]SignalRow, t.flushed)
	for i := range rows {
		rows[i] = t.entries[i].row
		rows[i].Highlights = slices.Clone(rows[i].Highlights)
	}
	return rows
}

// Len returns the number of rows. It is 0 during a scan, like Rows.
func (t *SignalTable) Len() int {
	return t.flushed
}

// Reset drops every key and returns to the live phase.
func (t *SignalTable) Reset() {
	t.entries = nil
	t.index = map[string]int{}
	t.flushed = 0
	t.scanning = false
	t.pending = false
	t.rejected = 0
}

// diff returns the value spans of latest that differ from baseline. Repeated
// fields are paired in the order they appear. A field missing from latest has no
// span to highlight.
func (t *SignalTable) diff(baseline, latest string) []HighlightRange {
	if baseline == latest {
		return nil
	}
	ignoreCase := t.options.Spec.ignoreCase
	previous := map[string][]string{}
	for _, pair := range t.options.Spec.ComparablePairs(baseline) {
		field := normalizeComparable(pair.Key, ignoreCase)
		previous[field] = append(previous[field], pair.Value)
	}
	var highlights []HighlightRange
	for _, pair := range t.options.Spec.ComparablePairs(latest) {
		field := normalizeComparable(pair.Key, ignoreCase)
		values := previous[field]
		if len(values) > 0 {
			previous[field] = values[1:]
			if equalFilterValue(values[0], pair.Value, ignoreCase) {
				continue
			}
		}
		highlights = append(highlights, HighlightRange{
			Start: pair.ValueStart,
			End:   pair.ValueEnd,
			Color: SignalDiffColor,
		})
	}
	return highlights
}
