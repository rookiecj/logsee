package tui

import (
	"reflect"
	"strings"
	"testing"
)

func TestRenderSignalInputOverlayShowsLabelAndCursor(t *testing.T) {
	lines := RenderSignalInputOverlay(TextInputModel{Text: "prop -time_ns", Editing: true, CursorPos: 13}, 40, 6)

	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "SIGNAL") {
		t.Fatalf("overlay %q must label the input", joined)
	}
	if !strings.Contains(joined, "prop -time_ns") {
		t.Fatalf("overlay %q must show the editing text", joined)
	}
}

func TestRenderSignalInputOverlayShowsParseError(t *testing.T) {
	lines := RenderSignalInputOverlay(TextInputModel{Text: "-time_ns", Error: "key field required"}, 40, 6)

	if !strings.Contains(strings.Join(lines, "\n"), "key field required") {
		t.Fatal("overlay must show the parse error")
	}
}

func TestRenderFrameOverlaysSignalInputOverLogZoneOnly(t *testing.T) {
	model := RenderModel{
		Width: 40, Height: 10,
		Filter:      TextInputModel{Text: "level:ERROR", CursorPos: 5},
		Search:      TextInputModel{Text: "timeout", CursorPos: 3},
		SignalInput: TextInputModel{Text: "prop", Editing: true},
		Logs:        []LogLineModel{{RawLineNumber: 1, Text: "prop=0xA"}},
		Status:      StatusModel{CursorRawLine: 1, TotalRawLines: 1},
	}
	closed := RenderFrame(model)
	model.SignalInputOpen = true
	open := RenderFrame(model)

	// list zone 만 오버레이로 바뀌어야 한다. 높이는 오버레이를 닫은 frame 에서
	// 가져온다. 열린 frame 에서 가져오면 자기 자신과 비교하는 꼴이 된다.
	want := RenderSignalInputOverlay(model.SignalInput, 40, findZone(t, closed, ZoneLogList).Height)
	if got := findZone(t, open, ZoneLogList).Lines; !reflect.DeepEqual(got, want) {
		t.Fatalf("list zone = %#v, want the overlay %#v", got, want)
	}

	// 나머지 zone 은 통째로 같아야 한다. 화면은 Lines 가 아니라 Input 으로 그린다.
	for _, name := range []ZoneName{ZoneFilterInput, ZoneSearchInput, ZoneStatusbar} {
		if !reflect.DeepEqual(findZone(t, open, name), findZone(t, closed, name)) {
			t.Fatalf("zone %q changed when the signal overlay opened", name)
		}
	}

	// 로그 줄은 가려져야 한다.
	if strings.Contains(FrameText(open), "prop=0xA") {
		t.Fatal("the overlay must cover the log line")
	}

	// 실제 화면은 StyledFrameText 로 그린다. 여기에 오버레이가 보여야 한다.
	if !strings.Contains(StyledFrameText(open), "SIGNAL INPUT") {
		t.Fatal("the styled screen must show the signal overlay")
	}
}

// Pins the row of each element: title on top, input below it, error below that,
// and the whole zone height filled so no log line shows through.
func TestRenderSignalInputOverlayRowLayout(t *testing.T) {
	lines := RenderSignalInputOverlay(TextInputModel{Text: "prop", Error: "bad spec", Editing: true, CursorPos: 2}, 24, 5)

	blank := strings.Repeat(" ", 24)
	want := []string{"─ SIGNAL INPUT ─────────", "> pr_op", "err: bad spec", blank, blank}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("overlay = %#v, want %#v", lines, want)
	}
}

func TestRenderSignalInputOverlayFitsSmallViewport(t *testing.T) {
	input := TextInputModel{Text: "prop,client_id", Editing: true, CursorPos: 14}

	if got := RenderSignalInputOverlay(input, 8, 0); len(got) != 0 {
		t.Fatalf("height 0 overlay = %#v, want no lines", got)
	}
	want := []string{" SIGNAL ", "> prop,c"}
	if got := RenderSignalInputOverlay(input, 8, 2); !reflect.DeepEqual(got, want) {
		t.Fatalf("overlay = %#v, want %#v", got, want)
	}
}

// Down in the signal input opens the history picker, so the picker and help
// must draw above the signal overlay.
func TestRenderFrameDrawsHelpAndHistoryPickerAboveSignalInput(t *testing.T) {
	model := RenderModel{
		Width: 40, Height: 10,
		SignalInputOpen:    true,
		SignalInput:        TextInputModel{Text: "prop", Editing: true},
		HistoryPickerOpen:  true,
		HistoryPickerTitle: "Signal history",
		HistoryPickerItems: []string{"event"},
	}

	got := findZone(t, RenderFrame(model), ZoneLogList).Lines
	want := HistoryPickerViewportLines("Signal history", []string{"event"}, 0, 0, 7, 40)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("list zone = %#v, want the history picker %#v", got, want)
	}

	model.HelpOpen = true
	got = findZone(t, RenderFrame(model), ZoneLogList).Lines
	if want := HelpViewportLines(0, 7, 40); !reflect.DeepEqual(got, want) {
		t.Fatalf("list zone = %#v, want help %#v", got, want)
	}
}
