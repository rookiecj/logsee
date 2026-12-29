package usecase

import "slices"

// SignalDiffColor marks a value that changed on some line in the last
// SignalFadeSteps refreshes, even if it has changed back. It is not a search color name, so it
// cannot collide with a user search color.
const SignalDiffColor = "signal"

// SignalFadeSteps is how many refreshes show a highlight after its field
// changes. Its age runs from 0 to SignalFadeSteps-1.
const SignalFadeSteps = 8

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
// keeps at most two records per key, the one shown and the latest one, and the
// names of the fields that changed or are still highlighted. It keeps no value
// history.
type SignalTable struct {
	options  SignalTableOptions
	entries  []signalEntry
	index    map[string]int // key to position in entries
	flushed  int            // leading entries that have been flushed
	scanning bool
	rejected int
}

type signalEntry struct {
	row     SignalRow     // during a scan, row.Record is the line before latest
	lit     []signalField // field of each of row.Highlights, in the same order
	latest  OutputLogRecord
	changed map[signalField]bool // fields of latest to highlight at the next flush
	scanned bool                 // row.Record holds a line to compare at EndScan
	pending bool                 // a record arrived since this key's last flush
}

// signalField names one field of a line. A repeated field is told apart by the
// order in which it appears.
type signalField struct {
	name       string
	occurrence int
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
// row key is skipped, and at MaxKeys a new key is rejected. Each line is compared
// with the line before it, so a value that changes and changes back between two
// flushes is still marked. A scan compares a key's last two lines only.
func (t *SignalTable) Apply(record OutputLogRecord) {
	key, ok := t.options.Spec.RowKey(record.Text)
	if !ok {
		return
	}
	if i, ok := t.index[key]; ok {
		entry := &t.entries[i]
		if t.scanning {
			entry.row.Record, entry.scanned = entry.latest, true
		} else {
			entry.changed = t.changedFields(entry.changed, entry.latest.Text, record.Text)
		}
		entry.latest = record
		entry.pending = true
		return
	}
	if len(t.entries) >= t.options.MaxKeys {
		t.rejected++
		return
	}
	t.index[key] = len(t.entries)
	t.entries = append(t.entries, signalEntry{row: SignalRow{Key: key}, latest: record, pending: true})
}

// Flush is one refresh. It publishes the latest record of each key that
// received one and highlights the fields that changed since the key's last
// flush at age 0. Every other highlight grows one refresh older, whether or not
// any record arrived, and is dropped at SignalFadeSteps. It does nothing during
// a scan.
func (t *SignalTable) Flush() {
	if t.scanning {
		return
	}
	for i := range t.entries {
		entry := &t.entries[i]
		if !entry.pending {
			entry.fade()
			continue
		}
		entry.pending = false
		t.publish(entry)
	}
	t.flushed = len(t.entries)
}

// fade ages the highlights of a row that shows the same record as before.
func (e *signalEntry) fade() {
	kept := 0
	for i, highlight := range e.row.Highlights {
		highlight.Age++
		if highlight.Age < SignalFadeSteps {
			e.row.Highlights[kept], e.lit[kept] = highlight, e.lit[i]
			kept++
		}
	}
	e.row.Highlights, e.lit = e.row.Highlights[:kept], e.lit[:kept]
}

// publish moves the latest record into the row. A field still fading keeps its
// age, and its span is found again in the new line.
func (t *SignalTable) publish(entry *signalEntry) {
	entry.row.Record = entry.latest
	if len(entry.changed) == 0 && len(entry.lit) == 0 {
		return
	}
	ages := map[signalField]int{}
	for i, field := range entry.lit {
		ages[field] = entry.row.Highlights[i].Age + 1
	}
	var highlights []HighlightRange
	var lit []signalField
	t.eachField(entry.latest.Text, func(field signalField, pair KVPair) {
		age := 0
		if !entry.changed[field] {
			old, ok := ages[field]
			if !ok || old >= SignalFadeSteps {
				return
			}
			age = old
		}
		highlights = append(highlights, HighlightRange{
			Start: pair.ValueStart,
			End:   pair.ValueEnd,
			Color: SignalDiffColor,
			Age:   age,
		})
		lit = append(lit, field)
	})
	entry.row.Highlights, entry.lit, entry.changed = highlights, lit, nil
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
	for i := range t.entries {
		entry := &t.entries[i]
		if entry.scanned {
			entry.changed = t.changedFields(nil, entry.row.Record.Text, entry.latest.Text)
			entry.scanned = false
		}
	}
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
	t.rejected = 0
}

// changedFields returns the fields of line that differ from previous, plus those
// of changed that line still has. A field that line lacks can be dropped: it has
// no span to mark, and if it comes back it is new again. So the result is never
// larger than one line.
func (t *SignalTable) changedFields(changed map[signalField]bool, previous, line string) map[signalField]bool {
	if previous == line {
		return changed
	}
	ignoreCase := t.options.Spec.ignoreCase
	values := map[signalField]string{}
	t.eachField(previous, func(field signalField, pair KVPair) {
		values[field] = pair.Value
	})
	var next map[signalField]bool
	t.eachField(line, func(field signalField, pair KVPair) {
		value, ok := values[field]
		if ok && !changed[field] && equalFilterValue(value, pair.Value, ignoreCase) {
			return
		}
		if next == nil {
			next = map[signalField]bool{}
		}
		next[field] = true
	})
	return next
}

// eachField visits the comparable pairs of line in the order they appear.
func (t *SignalTable) eachField(line string, visit func(signalField, KVPair)) {
	seen := map[string]int{}
	for _, pair := range t.options.Spec.ComparablePairs(line) {
		name := normalizeComparable(pair.Key, t.options.Spec.ignoreCase)
		visit(signalField{name: name, occurrence: seen[name]}, pair)
		seen[name]++
	}
}
