package usecase

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTokenizeFilterSupportsQuotesAndTagValueMerge(t *testing.T) {
	tokens, err := TokenizeFilter(`timeout "over speed" over_speed: false tag:value`)
	if err != nil {
		t.Fatalf("tokenize filter: %v", err)
	}

	want := []string{"timeout", "over speed", "over_speed: false", "tag:value"}
	if !reflect.DeepEqual(tokens, want) {
		t.Fatalf("tokens = %#v, want %#v", tokens, want)
	}
}

func TestTokenizeFilterRejectsUnclosedQuotes(t *testing.T) {
	if _, err := TokenizeFilter(`timeout "over speed`); err == nil {
		t.Fatal("tokenize filter succeeded, want quote parse error")
	}
}

func TestFilterProgramMatchesBooleanCombinations(t *testing.T) {
	filter := mustCompileFilter(t, `timeout db | level:ERROR -ignored`, FilterOptions{LogType: LogTypeADB})

	tests := []struct {
		name string
		line string
		want bool
	}{
		{
			name: "and branch matches both simple terms",
			line: "request timeout while opening db",
			want: true,
		},
		{
			name: "and branch rejects missing simple term",
			line: "request timeout while opening cache",
			want: false,
		},
		{
			name: "or branch matches adb level",
			line: "01-02 03:04:05.000 123 456 E MyTag: failed request",
			want: true,
		},
		{
			name: "exclude term wins inside branch",
			line: "01-02 03:04:05.000 123 456 E MyTag: ignored failure",
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := filter.Match(tt.line); got != tt.want {
				t.Fatalf("Match(%q) = %v, want %v", tt.line, got, tt.want)
			}
		})
	}
}

func TestEmptyFilterMatchesEveryLine(t *testing.T) {
	filter := mustCompileFilter(t, " \t ", FilterOptions{})

	if !filter.Match("anything at all") {
		t.Fatal("empty filter did not match line")
	}
}

func TestCompileFilterRejectsInvalidSyntax(t *testing.T) {
	for _, input := range []string{
		`| timeout`,
		`timeout |`,
		`timeout || db`,
		`timeout|db`,
		`tag:`,
		`+`,
		`-`,
	} {
		t.Run(input, func(t *testing.T) {
			if _, err := CompileFilter(input, FilterOptions{}); err == nil {
				t.Fatal("CompileFilter succeeded, want parse error")
			}
		})
	}
}

func TestFilterProgramUsesDetectedLogTypeLevelExtraction(t *testing.T) {
	tests := []struct {
		name    string
		logType LogType
		filter  string
		line    string
		want    bool
	}{
		{
			name:    "adb level is normalized",
			logType: LogTypeADB,
			filter:  "level:ERROR",
			line:    "01-02 03:04:05.000 123 456 E MyTag: failed",
			want:    true,
		},
		{
			name:    "kernel bracket level is extracted",
			logType: LogTypeKernel,
			filter:  "level:WARN",
			line:    "[  12.345] WARN: thermal throttling",
			want:    true,
		},
		{
			name:    "plain has no structural level",
			logType: LogTypePlain,
			filter:  "level:ERROR",
			line:    "level:ERROR in plain text",
			want:    false,
		},
		{
			name:    "negative level does not exclude lines without level",
			logType: LogTypePlain,
			filter:  "-level:ERROR",
			line:    "plain text",
			want:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filter := mustCompileFilter(t, tt.filter, FilterOptions{LogType: tt.logType})
			if got := filter.Match(tt.line); got != tt.want {
				t.Fatalf("Match(%q) = %v, want %v", tt.line, got, tt.want)
			}
		})
	}
}

func TestFilterProgramMatchesKVEquivalence(t *testing.T) {
	for _, line := range []string{
		"over_speed=false",
		"over_speed:false",
		"over_speed: false",
		"over_speed = false",
		"over_speed : false",
	} {
		t.Run(line, func(t *testing.T) {
			filter := mustCompileFilter(t, `over_speed:false`, FilterOptions{})
			if !filter.Match(line) {
				t.Fatalf("filter did not match equivalent KV line %q", line)
			}
		})
	}
}

func TestFilterProgramHonorsIgnoreCaseForFilters(t *testing.T) {
	filter := mustCompileFilter(t, `LEVEL:error TAG:VALUE`, FilterOptions{
		LogType:    LogTypeADB,
		IgnoreCase: true,
	})

	line := "01-02 03:04:05.000 123 456 E MyTag: tag=value"
	if !filter.Match(line) {
		t.Fatalf("ignore-case filter did not match %q", line)
	}
}

func TestFilterStateParseFailureKeepsPreviousFilterAndSearchText(t *testing.T) {
	state := NewFilterState(FilterOptions{})
	state.SetSearchText("needle")

	if err := state.ApplyFilter("timeout"); err != nil {
		t.Fatalf("apply initial filter: %v", err)
	}
	if err := state.ApplyFilter(`broken "quote`); err == nil {
		t.Fatal("apply invalid filter succeeded, want error")
	}

	if got, want := state.FilterText(), "timeout"; got != want {
		t.Fatalf("filter text = %q, want previous valid %q", got, want)
	}
	if got, want := state.SearchText(), "needle"; got != want {
		t.Fatalf("search text = %q, want unchanged %q", got, want)
	}
	if !state.Match("request timeout") || state.Match("request success") {
		t.Fatal("state did not keep previous compiled filter")
	}
}

func TestApplyFilterToRawLogsPreservesRawLineNumbers(t *testing.T) {
	filter := mustCompileFilter(t, "keep", FilterOptions{})
	lines := []RawLogLine{
		{RawLineNumber: 7, Text: "drop this"},
		{RawLineNumber: 8, Text: "keep this"},
		{RawLineNumber: 42, Text: "also keep"},
	}

	got := ApplyFilterToRawLogs(lines, filter)
	want := []OutputLogRecord{
		{RawLineNumber: 8, Text: "keep this"},
		{RawLineNumber: 42, Text: "also keep"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("output logs = %#v, want %#v", got, want)
	}
}

func mustCompileFilter(t *testing.T, input string, options FilterOptions) CompiledFilter {
	t.Helper()

	filter, err := CompileFilter(input, options)
	if err != nil {
		t.Fatalf("compile filter %q: %v", input, err)
	}
	return filter
}

func TestExtractKVPairsReturnsByteOffsets(t *testing.T) {
	line := "layer=vhal status=0 prop=0x11500f33"
	pairs := ExtractKVPairs(line)

	want := []KVPair{
		{Key: "layer", Value: "vhal", ValueStart: 6, ValueEnd: 10},
		{Key: "status", Value: "0", ValueStart: 18, ValueEnd: 19},
		{Key: "prop", Value: "0x11500f33", ValueStart: 25, ValueEnd: 35},
	}
	if !reflect.DeepEqual(pairs, want) {
		t.Fatalf("pairs = %#v, want %#v", pairs, want)
	}
	for _, pair := range pairs {
		if got := line[pair.ValueStart:pair.ValueEnd]; got != pair.Value {
			t.Fatalf("slice %q != value %q", got, pair.Value)
		}
	}
}

func TestExtractKVPairsDropsOuterPairContainingInnerPair(t *testing.T) {
	pairs := ExtractKVPairs("aux=6 summary: original_event=vhal.get.requested additional_count=6")

	var keys []string
	for _, pair := range pairs {
		keys = append(keys, pair.Key)
	}
	want := []string{"aux", "original_event", "additional_count"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %#v, want %#v", keys, want)
	}
}

func TestExtractKVPairsKeepsValueContainingColonsWhenNoSpaceAfterSeparator(t *testing.T) {
	// `time=` 뒤에 공백이 없으므로 값은 토큰 하나다. 안쪽 10:, 30: 이 진다.
	pairs := ExtractKVPairs("time=10:30:00")

	if len(pairs) != 1 {
		t.Fatalf("pairs = %#v, want exactly 1", pairs)
	}
	if pairs[0].Key != "time" || pairs[0].Value != "10:30:00" {
		t.Fatalf("pair = %#v, want time=10:30:00", pairs[0])
	}
}

func TestExtractKVPairsKeepsSpacedLabelWhoseValueHoldsColons(t *testing.T) {
	// 공백은 있지만 안쪽 구분자가 `:` 다. 값은 토큰 하나이므로 time 이 이긴다.
	for _, line := range []string{"time: 10:30:00", "url: http://h:8080"} {
		pairs := ExtractKVPairs(line)
		if len(pairs) != 1 {
			t.Fatalf("%q: pairs = %#v, want exactly 1", line, pairs)
		}
		key, value, _ := strings.Cut(line, ": ")
		if pairs[0].Key != key || pairs[0].Value != value {
			t.Fatalf("%q: pair = %#v, want %s=%s", line, pairs[0], key, value)
		}
	}
}

func TestExtractKVPairsDropsOuterOnlyWhenInnerSeparatorIsEquals(t *testing.T) {
	// 공백이 없으면 안쪽 `=` 도 바깥을 못 이긴다.
	pairs := ExtractKVPairs("token=abc=def")

	if len(pairs) != 1 {
		t.Fatalf("pairs = %#v, want exactly 1", pairs)
	}
	if pairs[0].Key != "token" || pairs[0].Value != "abc=def" {
		t.Fatalf("pair = %#v, want token=abc=def", pairs[0])
	}
}

func TestExtractKVPairsKeepsSpacedValueThatIsNotOneCompletePair(t *testing.T) {
	// 공백은 있지만 라벨 형태가 아니다. 바깥을 남긴다.
	cases := map[string]string{
		"token: YWJj==": "YWJj==",  // 안쪽 값이 구분자뿐
		"url: h/p?k=v":  "h/p?k=v", // 안쪽 키가 값 시작이 아님
	}
	for line, wantValue := range cases {
		pairs := ExtractKVPairs(line)
		if len(pairs) != 1 {
			t.Fatalf("%q: pairs = %#v, want exactly 1", line, pairs)
		}
		wantKey, _, _ := strings.Cut(line, ":")
		if pairs[0].Key != wantKey || pairs[0].Value != wantValue {
			t.Fatalf("%q: pair = %#v, want %s=%s", line, pairs[0], wantKey, wantValue)
		}
	}
}

func TestExtractKVPairsKeepsUrlAndBase64Values(t *testing.T) {
	var got []string
	for _, pair := range ExtractKVPairs("url=http://h:8080 token=YWJj==") {
		got = append(got, pair.Key+"="+pair.Value)
	}

	want := []string{"url=http://h:8080", "token=YWJj=="}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pairs = %#v, want %#v", got, want)
	}
}

func TestExtractKVPairsResolvesNestingAtEachLevel(t *testing.T) {
	// summary: 는 공백이 있으니 진다. url= 는 공백이 없으니 이긴다.
	pairs := ExtractKVPairs("summary: url=http://h:8080")

	if len(pairs) != 1 {
		t.Fatalf("pairs = %#v, want exactly 1", pairs)
	}
	if pairs[0].Key != "url" || pairs[0].Value != "http://h:8080" {
		t.Fatalf("pair = %#v, want url=http://h:8080", pairs[0])
	}
}

func TestExtractKVPairsKeepsMultibyteValueBoundaries(t *testing.T) {
	line := "name=한글값 next=1"
	pairs := ExtractKVPairs(line)

	if len(pairs) != 2 {
		t.Fatalf("len(pairs) = %d, want 2", len(pairs))
	}
	if pairs[0].Value != "한글값" {
		t.Fatalf("value = %q, want %q", pairs[0].Value, "한글값")
	}
	if got := line[pairs[0].ValueStart:pairs[0].ValueEnd]; got != "한글값" {
		t.Fatalf("slice %q != %q", got, "한글값")
	}
	if !utf8.ValidString(line[pairs[0].ValueStart:pairs[0].ValueEnd]) {
		t.Fatal("value slice is not valid UTF-8")
	}
}

func TestExtractKVPairsKeepsEmptyValueWithZeroWidthSpan(t *testing.T) {
	// 값이 비려면 구분자 바로 뒤가 값 종료 문자여야 한다. 콤마가 그렇다.
	pairs := ExtractKVPairs("area=, client_id=3")

	if len(pairs) != 2 {
		t.Fatalf("len(pairs) = %d, want 2", len(pairs))
	}
	if pairs[0].Key != "area" || pairs[0].Value != "" {
		t.Fatalf("pair[0] = %#v, want area with empty value", pairs[0])
	}
	if pairs[0].ValueStart != pairs[0].ValueEnd {
		t.Fatalf("empty value span = [%d,%d), want zero width", pairs[0].ValueStart, pairs[0].ValueEnd)
	}
}

func TestExtractKVPairsSkipsWhitespaceAfterSeparatorSoBareKeySwallowsNextToken(t *testing.T) {
	// PRD §8.2.6: 구분자 뒤 공백/탭을 건너뛴 지점부터 값이 시작한다.
	// 그래서 `area=` 다음 토큰이 area 의 값이 되고, 그 값이 또 KV 라서
	// area 는 바깥 쌍으로 제거된다. 직관과 다르지만 필터와 같은 규칙이다.
	pairs := ExtractKVPairs("area= client_id=3")

	if len(pairs) != 1 {
		t.Fatalf("pairs = %#v, want exactly 1", pairs)
	}
	if pairs[0].Key != "client_id" || pairs[0].Value != "3" {
		t.Fatalf("pair = %#v, want client_id=3", pairs[0])
	}
}

const (
	adbModernLine = "03-17 16:13:38.811  1702  2395 D vhal:  layer=x prop=0xAA cid=3"
)

func TestSignalExtractionSkipsADBPrefix(t *testing.T) {
	cases := []struct {
		name, line, prefix string
		want               []string // key=value of the pairs outside the prefix
	}{
		{"modern", adbModernLine, "03-17 16:13:38.811  1702  2395 D ", []string{"layer=x", "prop=0xAA", "cid=3"}},
		// The tag belongs to the legacy prefix. It must not take the first
		// payload pair with it.
		{"legacy", "D/vhal: temp:30 cid=3", "D/vhal: ", []string{"temp=30", "cid=3"}},
	}
	spec, err := ParseSignalSpec("unused", false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	spec = spec.WithLogType(LogTypeADB)

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, pair := range spec.ComparablePairs(tt.line) {
				if pair.ValueStart < len(tt.prefix) {
					t.Errorf("pair %q starts at %d, inside the %d byte prefix", pair.Key, pair.ValueStart, len(tt.prefix))
				}
				if slice := tt.line[pair.ValueStart:pair.ValueEnd]; slice != pair.Value {
					t.Errorf("slice %q != value %q", slice, pair.Value)
				}
				got = append(got, pair.Key+"="+pair.Value)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("pairs = %q, want %q", got, tt.want)
			}
		})
	}
}

// The prefix exclusion belongs to signal mode. The filter reads "16:13:38.811"
// as the tag 16 and must still find it in the prefix.
func TestFilterStillMatchesADBTimestampValue(t *testing.T) {
	filter := mustCompileFilter(t, "16:13:38.811", FilterOptions{LogType: LogTypeADB})

	if !filter.Match(adbModernLine) {
		t.Fatalf("filter did not match the timestamp of %q", adbModernLine)
	}
}
