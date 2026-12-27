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
// keeps at most two records per key: the last flushed one and the latest one.
type SignalTable struct {
	options SignalTableOptions
	entries []signalEntry
	index   map[string]int // key to position in entries
	flushed int            // leading entries that have been flushed
}

type signalEntry struct {
	row    SignalRow // row.Record is the baseline once flushed
	latest OutputLogRecord
}

// NewSignalTable returns an empty table.
func NewSignalTable(options SignalTableOptions) *SignalTable {
	return &SignalTable{options: options, index: map[string]int{}}
}

// Apply records the latest line of its key without changing Rows. A line with no
// row key is skipped, and at MaxKeys a new key is rejected.
func (t *SignalTable) Apply(record OutputLogRecord) {
	key, ok := t.options.Spec.RowKey(record.Text)
	if !ok {
		return
	}
	if i, ok := t.index[key]; ok {
		t.entries[i].latest = record
		return
	}
	if len(t.entries) >= t.options.MaxKeys {
		return
	}
	t.index[key] = len(t.entries)
	t.entries = append(t.entries, signalEntry{row: SignalRow{Key: key}, latest: record})
}

// Flush publishes the latest record of each key and highlights the values that
// differ from the previously flushed one.
func (t *SignalTable) Flush() {
	for i := range t.entries {
		entry := &t.entries[i]
		entry.row.Highlights = nil
		if i < t.flushed {
			entry.row.Highlights = t.diff(entry.row.Record.Text, entry.latest.Text)
		}
		entry.row.Record = entry.latest
	}
	t.flushed = len(t.entries)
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

// Len returns the number of rows.
func (t *SignalTable) Len() int {
	return t.flushed
}

// Reset drops every key.
func (t *SignalTable) Reset() {
	t.entries = nil
	t.index = map[string]int{}
	t.flushed = 0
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
