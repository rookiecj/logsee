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
	content := strings.Join(HelpViewportLines(0, 20, 80), "\n")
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
