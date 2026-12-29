package usecase

import (
	"fmt"
	"slices"
	"strings"
)

// SignalSpec names the key fields that identify a signal row and chooses the
// fields to compare. The zero value means no spec.
type SignalSpec struct {
	fields     string // the text given to WithFields
	keyFields  []string
	watched    []string // empty means every field
	excluded   []string // taken out of watched, or out of every field
	ignoreCase bool
	logType    LogType // resolved type of the input; its prefix is not read
}

// ParseSignalSpec parses a comma separated key field list such as
// "prop,client_id". The spec compares every other field.
func ParseSignalSpec(keys string, ignoreCase bool) (SignalSpec, error) {
	words := strings.Fields(keys)
	if len(words) == 0 {
		return SignalSpec{}, fmt.Errorf("signal spec needs key fields")
	}
	// Before the space check, so that "prop -time_ns" points at --fields.
	for _, name := range strings.FieldsFunc(keys, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if strings.HasPrefix(name, "-") {
			return SignalSpec{}, fmt.Errorf("%s belongs in --fields", name)
		}
	}
	if len(words) > 1 {
		return SignalSpec{}, fmt.Errorf("key fields take commas and no spaces")
	}

	spec := SignalSpec{ignoreCase: ignoreCase}
	for _, field := range strings.Split(words[0], ",") {
		if field == "" {
			return SignalSpec{}, fmt.Errorf("empty key field in %q", words[0])
		}
		if !validFilterTag(field) {
			return SignalSpec{}, fmt.Errorf("invalid signal key field %q", field)
		}
		spec.keyFields = append(spec.keyFields, field)
	}
	return spec, nil
}

// WithFields returns s comparing the fields that the comma separated list
// chooses: a name is watched and -name is excluded. With no watched name every
// field is compared. Exclusions then come out of that set, so "a,-a" compares
// nothing, and the table only groups rows by key. An empty list compares every
// field.
func (s SignalSpec) WithFields(fields string) (SignalSpec, error) {
	s.fields, s.watched, s.excluded = strings.TrimSpace(fields), nil, nil
	if s.fields == "" {
		return s, nil
	}
	if len(strings.Fields(s.fields)) > 1 {
		return SignalSpec{}, fmt.Errorf("fields take commas and no spaces")
	}
	for _, token := range strings.Split(s.fields, ",") {
		if token == "" {
			return SignalSpec{}, fmt.Errorf("empty field name in %q", s.fields)
		}
		name, exclude := strings.CutPrefix(token, "-")
		if strings.HasPrefix(name, "-") || !validFilterTag(name) {
			return SignalSpec{}, fmt.Errorf("invalid signal field %q: expected name or -name", token)
		}
		switch {
		case exclude && s.hasField(s.keyFields, name):
			// Contradictory: one field as the row identity and as left out.
			return SignalSpec{}, fmt.Errorf("signal key field %q cannot be excluded", name)
		case s.hasField(s.keyFields, name):
			// Vacuous: a key value cannot change within its row.
			return SignalSpec{}, fmt.Errorf("signal key field %q is never compared", name)
		case exclude:
			s.excluded = append(s.excluded, name)
		default:
			s.watched = append(s.watched, name)
		}
	}
	return s, nil
}

// WithLogType returns s for input of the resolved type logType.
func (s SignalSpec) WithLogType(logType LogType) SignalSpec {
	s.logType = logType
	return s
}

// IsZero reports whether s holds no spec.
func (s SignalSpec) IsZero() bool {
	return len(s.keyFields) == 0
}

// KeyFields returns the key field names in the order given.
func (s SignalSpec) KeyFields() []string {
	return slices.Clone(s.keyFields)
}

// Fields returns the field list the spec compares by.
func (s SignalSpec) Fields() string {
	return s.fields
}

// RowKey joins the values of the key fields, taking the first occurrence of
// each. ok is false when a key field is missing or empty. With ignoreCase the
// key is lowercased so that equal values give one row.
func (s SignalSpec) RowKey(line string) (string, bool) {
	if s.IsZero() {
		return "", false
	}
	pairs := s.pairs(line)
	values := make([]string, 0, len(s.keyFields))
	for _, field := range s.keyFields {
		i := slices.IndexFunc(pairs, func(pair KVPair) bool {
			return equalFilterValue(pair.Key, field, s.ignoreCase)
		})
		if i < 0 || pairs[i].Value == "" {
			return "", false
		}
		values = append(values, normalizeComparable(pairs[i].Value, s.ignoreCase))
	}
	// A value never holds a comma, so the joined key is unambiguous.
	return strings.Join(values, ","), true
}

// ComparablePairs returns the pairs of line in the comparison set: the watched
// fields, or all of them without a watch list, less the excluded fields and the
// key fields.
func (s SignalSpec) ComparablePairs(line string) []KVPair {
	return slices.DeleteFunc(s.pairs(line), func(pair KVPair) bool {
		if len(s.watched) > 0 && !s.hasField(s.watched, pair.Key) {
			return true
		}
		return s.hasField(s.keyFields, pair.Key) || s.hasField(s.excluded, pair.Key)
	})
}

// pairs returns the KV pairs after the log prefix of line, with offsets into
// line. The prefix is cut off before the scan: a legacy adb tag would otherwise
// take the first payload pair as its value.
func (s SignalSpec) pairs(line string) []KVPair {
	start := logPrefixEnd(s.logType, line)
	pairs := ExtractKVPairs(line[start:])
	for i := range pairs {
		pairs[i].ValueStart += start
		pairs[i].ValueEnd += start
	}
	return pairs
}

func (s SignalSpec) hasField(fields []string, name string) bool {
	return slices.ContainsFunc(fields, func(field string) bool {
		return equalFilterValue(field, name, s.ignoreCase)
	})
}
