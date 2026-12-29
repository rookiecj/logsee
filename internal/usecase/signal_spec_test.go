package usecase

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseSignalSpecReadsKeyFields(t *testing.T) {
	spec, err := ParseSignalSpec("prop,client_id -time_ns -cookie", false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if want := []string{"prop", "client_id"}; !reflect.DeepEqual(spec.KeyFields(), want) {
		t.Fatalf("key fields = %#v, want %#v", spec.KeyFields(), want)
	}
}

func TestParseSignalSpecRejectsInvalidInput(t *testing.T) {
	cases := []string{
		"",                      // 키 필드 없음
		"-time_ns",              // 첫 토큰이 제외 토큰
		"prop -prop",            // 키 필드를 제외로도 지정
		"prop, -time_ns",        // 빈 키 필드
		"prop,-time_ns",         // 키 필드가 `-` 로 시작
		"prop --time_ns",        // 제외 필드 이름이 `-` 로 시작
		"prop,cli ent -time_ns", // 필드 이름에 공백
	}
	for _, input := range cases {
		if _, err := ParseSignalSpec(input, false); err == nil {
			t.Fatalf("ParseSignalSpec(%q) = nil error, want error", input)
		}
	}
}

func TestParseSignalSpecErrorsNameTheOffendingText(t *testing.T) {
	// `prop, -time_ns` 는 `invalid signal key field ""` 를 내기 쉽다. 빈 따옴표는
	// 사용자에게 아무것도 알려주지 않는다. 사용자의 실수는 콤마 뒤 공백이다.
	for _, input := range []string{"", "-time_ns", "prop -prop", "prop, -time_ns", "prop,-time_ns", "prop --time_ns", "prop,cli ent -time_ns"} {
		_, err := ParseSignalSpec(input, false)
		if err == nil {
			t.Fatalf("ParseSignalSpec(%q) = nil error, want error", input)
		}
		if strings.Contains(err.Error(), `""`) {
			t.Fatalf("ParseSignalSpec(%q) error %q quotes an empty name; it must name the real problem", input, err)
		}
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
	spec, _ := ParseSignalSpec("prop -time_ns", false)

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
	spec, err := ParseSignalSpec("prop -time_ns", true)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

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
