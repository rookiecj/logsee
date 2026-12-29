package usecase

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseSignalSpecReadsKeyFields(t *testing.T) {
	spec, err := ParseSignalSpec("prop,client_id", false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if want := []string{"prop", "client_id"}; !reflect.DeepEqual(spec.KeyFields(), want) {
		t.Fatalf("key fields = %#v, want %#v", spec.KeyFields(), want)
	}
}

func TestParseSignalSpecRejectsInvalidInput(t *testing.T) {
	// `prop, client_id` must not quote an empty name: the mistake is the space.
	for _, input := range []string{"", "prop,", "prop, client_id", "prop client_id", "prop,cli=ent"} {
		_, err := ParseSignalSpec(input, false)
		if err == nil {
			t.Fatalf("ParseSignalSpec(%q) = nil error, want error", input)
		}
		if strings.Contains(err.Error(), `""`) {
			t.Fatalf("ParseSignalSpec(%q) error %q quotes an empty name", input, err)
		}
	}
}

func TestParseSignalSpecPointsExclusionsAtFields(t *testing.T) {
	for _, input := range []string{"-time_ns", "prop,-time_ns", "prop -time_ns"} {
		_, err := ParseSignalSpec(input, false)
		if err == nil || !strings.Contains(err.Error(), "--fields") {
			t.Fatalf("ParseSignalSpec(%q) error = %v, want one naming --fields", input, err)
		}
	}
}

func mustSignalSpec(t *testing.T, keys, fields string, ignoreCase bool) SignalSpec {
	t.Helper()
	spec, err := ParseSignalSpec(keys, ignoreCase)
	if err == nil {
		spec, err = spec.WithFields(fields)
	}
	if err != nil {
		t.Fatalf("parse keys %q fields %q: %v", keys, fields, err)
	}
	return spec
}

func comparableKeys(spec SignalSpec, line string) []string {
	keys := []string{}
	for _, pair := range spec.ComparablePairs(line) {
		keys = append(keys, pair.Key)
	}
	return keys
}

func TestSignalSpecFieldsChooseTheComparisonSet(t *testing.T) {
	const line = "prop=0xA time_ns=1 cookie=2 status=3 userId=4"
	cases := []struct {
		fields string
		want   []string
	}{
		{"", []string{"time_ns", "cookie", "status", "userId"}},
		{"-time_ns,-cookie", []string{"status", "userId"}},
		{"status,userId", []string{"status", "userId"}},
		{"status,userId,-userId", []string{"status"}},
		{"-userId,status,userId", []string{"status"}}, // order does not matter
		{"status", []string{"status"}},
		{"status,-cookie", []string{"status"}}, // the inert token
		{"status,-status", []string{}},
		{"absent", []string{}},
	}
	for _, tt := range cases {
		if got := comparableKeys(mustSignalSpec(t, "prop", tt.fields, false), line); !reflect.DeepEqual(got, tt.want) {
			t.Fatalf("fields %q: comparable keys = %q, want %q", tt.fields, got, tt.want)
		}
	}
}

func TestSignalSpecWatchListFollowsIgnoreCase(t *testing.T) {
	spec := mustSignalSpec(t, "prop", "Status", true)
	if got, want := comparableKeys(spec, "PROP=1 STATUS=2 aux=3"), []string{"STATUS"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("keys = %q, want %q", got, want)
	}
}

func TestSignalSpecWithFieldsReplacesTheList(t *testing.T) {
	spec := mustSignalSpec(t, "prop,client_id", "status", false)
	next, err := spec.WithFields("-status")
	if err != nil {
		t.Fatalf("with fields: %v", err)
	}
	if got, want := comparableKeys(next, "prop=1 client_id=2 status=3 aux=4"), []string{"aux"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("keys = %q, want %q", got, want)
	}
	if next.Fields() != "-status" || !reflect.DeepEqual(next.KeyFields(), []string{"prop", "client_id"}) {
		t.Fatalf("fields = %q, key fields = %q", next.Fields(), next.KeyFields())
	}
	if spec.Fields() != "status" {
		t.Fatalf("original fields = %q, want it unchanged", spec.Fields())
	}
}

func TestSignalSpecWithFieldsRejectsInvalidInput(t *testing.T) {
	spec := mustSignalSpec(t, "prop", "", false)
	for _, fields := range []string{"a,", "a, -b", "-a -b", "--a", "-", "a=b", "prop", "-prop", "a,prop"} {
		_, err := spec.WithFields(fields)
		if err == nil {
			t.Fatalf("WithFields(%q) = nil error, want error", fields)
		}
		if strings.Contains(err.Error(), `""`) {
			t.Fatalf("WithFields(%q) error %q quotes an empty name", fields, err)
		}
	}
}

// Watching a key field is vacuous and excluding one is contradictory. The two
// messages stay apart so that neither rule is relaxed by reading the other.
func TestSignalSpecKeyFieldErrorsDifferByReason(t *testing.T) {
	spec := mustSignalSpec(t, "prop", "", false)
	_, watch := spec.WithFields("prop")
	_, exclude := spec.WithFields("-prop")
	if watch == nil || exclude == nil {
		t.Fatalf("errors = %v, %v, want both", watch, exclude)
	}
	if watch.Error() == exclude.Error() || !strings.Contains(exclude.Error(), "excluded") || strings.Contains(watch.Error(), "excluded") {
		t.Fatalf("watch error %q and exclude error %q must name different reasons", watch, exclude)
	}
}

func TestSignalSpecRowKeyJoinsKeyFieldValues(t *testing.T) {
	spec, _ := ParseSignalSpec("prop,client_id", false)
	line := "time_ns=1 prop=0x11500f33 area=0x0 client_id=3"

	key, ok := spec.RowKey(line)
	if !ok {
		t.Fatal("RowKey ok = false, want true")
	}
	other, _ := spec.RowKey("time_ns=2 prop=0x11500f33 area=0x0 client_id=3")
	if key != other {
		t.Fatalf("same key fields gave different keys: %q vs %q", key, other)
	}

	// 다른 키 값은 다른 행이어야 한다. 이 검사가 없으면 상수를 돌려주는
	// 구현도 통과한다. 그룹화가 이 기능의 전부이므로 반드시 고정한다.
	changed, ok := spec.RowKey("time_ns=1 prop=0x11500f34 area=0x0 client_id=3")
	if !ok {
		t.Fatal("RowKey ok = false for the second prop, want true")
	}
	if changed == key {
		t.Fatalf("different prop gave the same key %q", key)
	}

	changedClient, _ := spec.RowKey("time_ns=1 prop=0x11500f33 area=0x0 client_id=4")
	if changedClient == key {
		t.Fatalf("different client_id gave the same key %q", key)
	}
}

func TestSignalSpecRowKeySkipsLineMissingOrEmptyKeyField(t *testing.T) {
	spec, _ := ParseSignalSpec("prop,client_id", false)
	cases := []string{
		"time_ns=1 prop=0x11500f33 area=0x0", // client_id 없음
		"time_ns=1 prop=, client_id=3",       // prop 값이 빔
		"time_ns=1 prop= client_id=3",        // prop 이 다음 토큰을 삼켜 바깥 쌍으로 제거됨
	}
	for _, line := range cases {
		if _, ok := spec.RowKey(line); ok {
			t.Fatalf("RowKey(%q) ok = true, want false", line)
		}
	}
}

func TestSignalSpecRowKeyUsesFirstOccurrenceOfRepeatedKeyField(t *testing.T) {
	spec, _ := ParseSignalSpec("prop", false)

	key, ok := spec.RowKey("prop=0xAAA mid=1 prop=0xBBB")
	if !ok {
		t.Fatal("RowKey ok = false, want true")
	}
	first, _ := spec.RowKey("prop=0xAAA")
	if key != first {
		t.Fatalf("key = %q, want same as first occurrence %q", key, first)
	}
}

func TestSignalSpecComparablePairsDropsKeyAndExcludedFields(t *testing.T) {
	spec := mustSignalSpec(t, "prop", "-time_ns", false)

	var keys []string
	for _, pair := range spec.ComparablePairs("time_ns=1 prop=0xA status=0 aux=1") {
		keys = append(keys, pair.Key)
	}
	if want := []string{"status", "aux"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %#v, want %#v", keys, want)
	}
}

func TestSignalSpecIgnoreCaseMatchesFieldNames(t *testing.T) {
	spec, _ := ParseSignalSpec("prop", true)

	if _, ok := spec.RowKey("PROP=0xA"); !ok {
		t.Fatal("ignore-case RowKey ok = false, want true")
	}
}

func TestSignalSpecIgnoreCaseFoldsKeyValuesAndExclusions(t *testing.T) {
	spec := mustSignalSpec(t, "prop", "-time_ns", true)

	upper, _ := spec.RowKey("prop=0xA")
	lower, _ := spec.RowKey("prop=0xa")
	if upper != lower {
		t.Fatalf("ignore-case keys differ: %q vs %q", upper, lower)
	}
	if pairs := spec.ComparablePairs("PROP=0xA TIME_NS=1"); len(pairs) != 0 {
		t.Fatalf("pairs = %#v, want none", pairs)
	}
}

func TestSignalTableIgnoresADBTimestampChange(t *testing.T) {
	cases := []struct {
		name, first, second string
		want                []string // highlighted text
	}{
		{
			name:   "modern, only the prefix changed",
			first:  "03-17 16:13:38.811  1702  2395 D vhal:  layer=x prop=0xAA cid=3",
			second: "03-17 17:00:39.811  1800  2500 D audio: layer=x prop=0xAA cid=3",
		},
		{
			name:   "modern, one payload field changed",
			first:  "03-17 16:13:38.811  1702  2395 D vhal:  layer=x prop=0xAA cid=3",
			second: "03-17 16:13:39.811  1702  2395 D vhal:  layer=x prop=0xAA cid=4",
			want:   []string{"4"},
		},
		{
			name:   "legacy, one payload field changed",
			first:  "D/vhal: temp:30 prop=0xAA",
			second: "D/vhal: temp:31 prop=0xAA",
			want:   []string{"31"},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			table := newTestSignalTable(t, "prop")
			table.SetLogType(LogTypeADB)

			table.Apply(OutputLogRecord{RawLineNumber: 1, Text: tt.first})
			table.Flush()
			table.Apply(OutputLogRecord{RawLineNumber: 2, Text: tt.second})
			table.Flush()

			rows := table.Rows()
			if len(rows) != 1 {
				t.Fatalf("len(rows) = %d, want 1", len(rows))
			}
			var got []string
			for _, highlight := range rows[0].Highlights {
				got = append(got, tt.second[highlight.Start:highlight.End])
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("highlighted %q, want %q", got, tt.want)
			}
		})
	}
}

// A key field inside the prefix is not a parse error: the spec is read before
// the log type is known. It only finds nothing on adb input.
func TestSignalSpecPrefixKeyFieldMakesNoRowOnADB(t *testing.T) {
	spec, err := ParseSignalSpec("16", false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	line := "03-17 16:13:38.811  1702  2395 D vhal:  layer=x prop=0xAA cid=3"

	if key, ok := spec.WithLogType(LogTypeADB).RowKey(line); ok {
		t.Fatalf("adb RowKey = %q, want no row", key)
	}
	if key, ok := spec.WithLogType(LogTypePlain).RowKey(line); !ok || key != "13:38.811" {
		t.Fatalf("plain RowKey = %q, %v, want the hour pair", key, ok)
	}
}

func TestSignalSpecKeepsEveryPairWithoutADBType(t *testing.T) {
	cases := []struct {
		logType LogType
		line    string
		want    []string
	}{
		{LogTypePlain, "03-17 16:13:38.811  1702  2395 D vhal:  prop=0xAA", []string{"16", "prop"}},
		{LogTypeKernel, "[ 12.345] ERR: cpu prop=0xAA", []string{"ERR", "prop"}},
	}
	spec, err := ParseSignalSpec("unused", false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, tt := range cases {
		var got []string
		for _, pair := range spec.WithLogType(tt.logType).ComparablePairs(tt.line) {
			got = append(got, pair.Key)
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Fatalf("%s: keys = %q, want %q", tt.logType, got, tt.want)
		}
	}
}
