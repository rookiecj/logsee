package tui

import (
	"strings"
	"testing"
)

func TestHelpViewportLinesOverlayUsesListHeightWithoutExtraZones(t *testing.T) {
	frame := RenderFrame(RenderModel{
		Width:    80,
		Height:   10,
		HelpOpen: true,
		Status:   baseStatusModel(),
	})

	if len(frame.Zones) != 4 {
		t.Fatalf("zone count = %d, want 4 fixed zones without appended help", len(frame.Zones))
	}
	list := findZone(t, frame, ZoneLogList)
	if !list.HelpOverlay {
		t.Fatal("log list zone must render help overlay")
	}
	if got, want := list.Height, 7; got != want {
		t.Fatalf("log list height = %d, want %d", got, want)
	}
	if got, want := countFrameLines(frame), 10; got != want {
		t.Fatalf("frame line count = %d, want %d", got, want)
	}
}

func TestHelpModalIncludesRequiredPRDSections(t *testing.T) {
	// 21 rows is the help dialog of a 24-row terminal (PRD.md 7.3: height - 3).
	content := strings.Join(HelpViewportLines(0, 21, 80), "\n")
	for _, section := range []string{
		"Movement",
		"Follow",
		"Search match",
		"Filter",
		"Search",
		"Bookmarks",
		"Wrap",
		"Selection",
		"Modes",
		"Help",
		"Quit",
	} {
		if !strings.Contains(content, section) {
			t.Fatalf("help content missing section %q: %q", section, content)
		}
	}
	if !strings.Contains(content, "Esc/F1/? close") {
		t.Fatalf("help content missing close keys: %q", content)
	}
	if !strings.Contains(content, "? from log list") {
		t.Fatalf("help content missing log-list question key: %q", content)
	}
}

func TestHelpViewportLinesScrollChangesVisibleBody(t *testing.T) {
	first := HelpViewportLines(0, 6, 60)
	second := HelpViewportLines(1, 6, 60)
	if len(first) != 6 || len(second) != 6 {
		t.Fatalf("viewport heights = %d and %d, want 6", len(first), len(second))
	}
	if first[1] == second[1] {
		t.Fatalf("scrolled body did not change: first=%q second=%q", first[1], second[1])
	}
	if HelpMaxScrollOffset(6) == 0 {
		t.Fatal("help content should require scroll in a 6-line viewport")
	}
}

func TestHelpModalShowsFilterAndSearchExamplesAt60Columns(t *testing.T) {
	const height, width = 10, 60
	var visible strings.Builder
	for offset := 0; offset <= HelpMaxScrollOffset(height); offset += HelpContentHeight(height) {
		visible.WriteString(strings.Join(HelpViewportLines(offset, height, width), "\n"))
	}
	visible.WriteString(strings.Join(HelpViewportLines(HelpMaxScrollOffset(height), height, width), "\n"))
	for _, example := range []string{
		"Filter examples", "timeout retry", "timeout -retry", "error | timeout",
		"service:prod", "level:ERROR level:WARN",
		"Search examples", "error timeout", "error#red timeout#green", `"connection failed"#yellow`,
	} {
		if !strings.Contains(visible.String(), example) {
			t.Errorf("examples at %d columns are missing %q", width, example)
		}
	}
}

func TestHelpModalBindsSignalKeysToTheirActions(t *testing.T) {
	lines := helpContentLines()

	// 한 글자 키를 Contains 로 찾으면 아무것도 고정하지 못한다. "signal" 에 이미
	// "s" 가 들어 있어 조건이 Contains(line, "signal") 하나로 줄어든다. 그래서
	// 기존 help 표기 그대로 키와 동작을 붙여서 고정한다 ("Bookmarks: m toggle line" 형식).
	var signalLine string
	for _, line := range lines {
		if strings.HasPrefix(line, "Signal: ") {
			signalLine = line
			break
		}
	}
	if signalLine == "" {
		t.Fatal("help has no Signal line")
	}
	// 선택이 freeze 를 요구한다는 것도 여기서 알려야 한다. 39자 안내 메시지는
	// signal:prop, 키 6개, freeze off 일 때 상태바 폭 6행 로그에서 117칸,
	// 9999행 로그에서 123칸부터 보인다. 그보다 좁으면(80칸 포함) Space 를 눌러도
	// 상태바에 이유가 없다. help 가 그 설명 자리다.
	for _, want := range []string{"s open", "f freeze", "selection and copy need freeze"} {
		if !strings.Contains(signalLine, want) {
			t.Fatalf("Signal help line %q does not bind %q", signalLine, want)
		}
	}
}

func TestHelpModalShowsSignalInputSyntax(t *testing.T) {
	if !strings.Contains(strings.Join(helpContentLines(), "\n"), "--fields -time_ns,-cookie") {
		t.Fatal("help must show the signal input syntax example")
	}
}

// 화면은 각 줄을 폭에서 자른다. helpContentLines 만 보면 80칸 밖으로 밀려
// 보이지 않는 설명도 통과한다.
func TestHelpModalKeepsSignalHelpVisibleAt80Columns(t *testing.T) {
	content := strings.Join(HelpViewportLines(0, 24, 80), "\n")
	for _, want := range []string{
		"s open", "f freeze", "selection and copy need freeze", "--fields -time_ns,-cookie",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("80-column help does not show %q: %q", want, content)
		}
	}
}

func countFrameLines(frame Frame) int {
	return strings.Count(FrameText(frame), "\n")
}

// 80 columns is the minimum supported width (PRD 7.0). The screen cuts a longer
// line with no marker, so every help line is compared with its uncut rendering.
func TestHelpModalShowsEveryLineWholeAt80Columns(t *testing.T) {
	height := len(helpContentLines()) + 2
	at80 := HelpViewportLines(0, height, 80)
	uncut := HelpViewportLines(0, height, 400)

	// The first and last rows are the title rule and the scroll status.
	for i := 1; i < len(at80)-1; i++ {
		if at80[i] != uncut[i] {
			t.Errorf("row %d is cut at 80 columns: %q, whole line %q", i, at80[i], uncut[i])
		}
	}
}

// Shortening the Follow line must not drop what turns follow off.
func TestHelpModalSaysWhatStopsFollowAt80Columns(t *testing.T) {
	var follow string
	for _, line := range HelpViewportLines(0, len(helpContentLines())+2, 80) {
		if strings.HasPrefix(line, "Follow:") {
			follow = line
		}
	}
	for _, want := range []string{"k/Up/PgUp", "n/p", "stop follow"} {
		if !strings.Contains(follow, want) {
			t.Fatalf("Follow line at 80 columns = %q, want %q", follow, want)
		}
	}
}

// EPIC-034: a highlighted value can equal the one shown before, so the help has
// to say what a highlight means.
func TestHelpModalSaysWhatASignalHighlightMeans(t *testing.T) {
	want := "Signal highlight: field changed in the last 2s (fades), even if changed back"
	got := strings.Join(HelpViewportLines(0, len(helpContentLines())+2, 80), "\n")
	if !strings.Contains(got, want) {
		t.Fatalf("help at 80 columns lacks %q:\n%s", want, got)
	}
}
