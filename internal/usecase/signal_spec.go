package usecase

import (
	"fmt"
	"slices"
	"strings"
)

// SignalSpec names the key fields that identify a signal row and the fields
// left out of comparison. The zero value means no spec.
type SignalSpec struct {
	input      string
	keyFields  []string
	excluded   []string
	ignoreCase bool
	logType    LogType // resolved type of the input; its prefix is not read
}

// ParseSignalSpec parses input such as "prop,client_id -time_ns": a comma
// separated key field list followed by -field exclusions.
func ParseSignalSpec(input string, ignoreCase bool) (SignalSpec, error) {
	tokens := strings.FieldsFunc(input, func(r rune) bool { return r == ' ' || r == '\t' })
	if len(tokens) == 0 || strings.HasPrefix(tokens[0], "-") {
		return SignalSpec{}, fmt.Errorf("signal spec must start with key fields")
	}

	spec := SignalSpec{input: input, ignoreCase: ignoreCase}
	for _, field := range strings.Split(tokens[0], ",") {
		if field == "" {
			return SignalSpec{}, fmt.Errorf("empty key field in %q: separate key fields with a comma and no spaces", tokens[0])
		}
		if !validFilterTag(field) {
			return SignalSpec{}, fmt.Errorf("invalid signal key field %q", field)
		}
		if strings.HasPrefix(field, "-") {
			return SignalSpec{}, fmt.Errorf("signal key field %q cannot start with '-'", field)
		}
		spec.keyFields = append(spec.keyFields, field)
	}

	for _, token := range tokens[1:] {
		field, ok := strings.CutPrefix(token, "-")
		if !ok {
			return SignalSpec{}, fmt.Errorf("signal exclusion %q must start with '-' (key fields take commas and no spaces)", token)
		}
		if strings.HasPrefix(field, "-") {
			return SignalSpec{}, fmt.Errorf("excluded field %q cannot start with '-': use a single '-' before the name", field)
		}
		if !validFilterTag(field) {
			return SignalSpec{}, fmt.Errorf("invalid signal exclusion %q: expected -field", token)
		}
		if spec.hasField(spec.keyFields, field) {
			return SignalSpec{}, fmt.Errorf("signal key field %q cannot be excluded", field)
		}
		spec.excluded = append(spec.excluded, field)
	}
	return spec, nil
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

// Input returns the text the spec was parsed from.
func (s SignalSpec) Input() string {
	return s.input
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

// ComparablePairs returns the pairs of line that are neither key fields nor
// excluded fields.
func (s SignalSpec) ComparablePairs(line string) []KVPair {
	return slices.DeleteFunc(s.pairs(line), func(pair KVPair) bool {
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
