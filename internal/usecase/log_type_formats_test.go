package usecase

import (
	"context"
	"slices"
	"testing"
)

func TestLogColumnsPreserveFieldOrder(t *testing.T) {
	for _, tt := range []struct {
		name string
		kind LogType
		line string
		want []string
	}{
		{"threadtime", LogTypeADB, "2026-03-17 16:13:38.811  1702  2395 E Finsky:background   : content: text", []string{"2026-03-17 16:13:38.811", "1702", "2395", "E", "Finsky:background", "content: text"}},
		{"time", LogTypeADB, "03-17 16:13:38.811 D/vhal    ( 1702): content", []string{"03-17 16:13:38.811", "D", "vhal", "1702", "content"}},
		{"brief", LogTypeADB, "I/vhal( 1702): content", []string{"I", "vhal", "1702", "content"}},
		{"kernel", LogTypeKernel, "[    0.123456] ERROR: content", []string{"[    0.123456]", "ERROR", "content"}},
		{"syslog", LogTypeKernel, "Mar  7 16:13:38 localhost kernel: content", []string{"Mar  7 16:13:38", "localhost", "kernel", "content"}},
		{"unrecognized", LogTypeADB, "unstructured line", []string{"unstructured line"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, field := range LogColumns(tt.kind, tt.line) {
				got = append(got, tt.line[field.Start:field.End])
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("fields = %q, want %q", got, tt.want)
			}
		})
	}
}

type sliceSampler []string

func (s sliceSampler) SampleLines(context.Context, int) ([]string, error) { return s, nil }

func detectLines(t *testing.T, lines ...string) LogType {
	t.Helper()
	got, err := DetectLogType(context.Background(), sliceSampler(lines), DefaultLogTypeConfig())
	if err != nil {
		t.Fatalf("detect: %v", err)
	}
	return got
}

// EPIC-036: `adb logcat -v time` lines and year-bearing lines are adb lines.
// Each pair differs in the timestamp and in nothing else that is compared.
func TestADBTimestampFormats(t *testing.T) {
	formats := []struct{ name, first, second, level string }{
		{
			"time",
			"03-17 16:13:38.811 D/vhal    ( 1702): prop=0xA status=0",
			"03-17 17:00:00.002 D/vhal    ( 1702): prop=0xA status=0",
			"DEBUG",
		},
		{
			"time with year",
			"2026-03-17 16:13:38.811 W/Finsky:background(  702): prop=0xA status=0",
			"2026-03-17 17:00:00.002 W/Finsky:background(  702): prop=0xA status=0",
			"WARN",
		},
		{
			"threadtime with year",
			"2026-03-17 16:13:38.811  1702  2395 E vhal    : prop=0xA status=0",
			"2026-03-17 17:00:00.002  1702  2395 E vhal    : prop=0xA status=0",
			"ERROR",
		},
	}
	for _, f := range formats {
		t.Run(f.name, func(t *testing.T) {
			if got := detectLines(t, f.first, f.second); got != LogTypeADB {
				t.Errorf("detected %q, want adb", got)
			}
			if got, ok := ExtractLogLevel(LogTypeADB, f.first); !ok || got != f.level {
				t.Errorf("level = %q, %v, want %q", got, ok, f.level)
			}
			table := newTestSignalTable(t, "prop")
			table.SetLogType(LogTypeADB)
			row := flushSignalLines(t, table, f.first, f.second)
			if len(row.Highlights) != 0 {
				t.Errorf("highlighted %q, want nothing: only the timestamp differs", coveredSignalText(row))
			}
		})
	}
}

// A date and a time alone do not make an adb line.
func TestADBTimestampFormatsLeavePlainLinesPlain(t *testing.T) {
	for _, line := range []string{
		"2026-03-17 16:13:38.811 INFO service started",
		"2026-03-17 16:13:38,811 ERROR request failed (12): timeout",
		"03-17 16:13:38.811 D some text",
		"03-17 16:13:38.811 D/vhal: no pid",
		"03-17 16:13:38.811 GET/index (200): ok",
		"2026-03-17 16:13:38.811 I/O error on device (5): retry",
		"2026-03-17 16:13:38.811 request (12345): done",
		"2026-03-17T16:13:38.811 D/vhal( 1702): prop=0xA",
		"at 03-17 16:13:38.811 D/vhal( 1702): prop=0xA",
	} {
		if got := detectLines(t, line); got != LogTypePlain {
			t.Errorf("detected %q for %q, want plain", got, line)
		}
		if got, ok := ExtractLogLevel(LogTypeADB, line); ok {
			t.Errorf("level %q from %q, want none", got, line)
		}
	}
}
