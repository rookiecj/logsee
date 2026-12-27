package usecase

import (
	"fmt"
	"reflect"
	"strconv"
	"testing"
)

func TestRecordHistoryEntry_DedupesAndCapsAtTen(t *testing.T) {
	// Given: nine prior entries and a repeat of the oldest value
	history := []string{
		"nine", "eight", "seven", "six", "five",
		"four", "three", "two", "one",
	}

	// When: recording "one" again
	got := RecordHistoryEntry(history, "one")

	// Then: "one" is newest and length stays at nine
	if len(got) != 9 {
		t.Fatalf("len = %d, want 9", len(got))
	}
	if got[0] != "one" {
		t.Fatalf("first = %q, want one", got[0])
	}
	if got[1] != "nine" {
		t.Fatalf("second = %q, want nine", got[1])
	}

	// When: adding ten distinct new values on top
	for i := 0; i < 10; i++ {
		got = RecordHistoryEntry(got, fmt.Sprintf("v%d", i))
	}

	// Then: only ten entries remain with newest first
	if len(got) != MaxInputHistoryEntries {
		t.Fatalf("len = %d, want %d", len(got), MaxInputHistoryEntries)
	}
	if got[0] != "v9" {
		t.Fatalf("newest = %q, want v9", got[0])
	}
}

func TestRecordHistoryEntry_IgnoresEmptyValue(t *testing.T) {
	// Given: existing history
	history := []string{"alpha"}

	// When: recording empty string
	got := RecordHistoryEntry(history, "")

	// Then: history is unchanged
	if len(got) != 1 || got[0] != "alpha" {
		t.Fatalf("history = %#v, want [alpha]", got)
	}
}

func TestRecordChannelHistory_UpdatesLast(t *testing.T) {
	// Given: empty channel history
	channel := InputChannelHistory{History: []string{"old"}}

	// When: applying "new"
	got := RecordChannelHistory(channel, "new")

	// Then: last and history front match
	if got.Last != "new" {
		t.Fatalf("last = %q, want new", got.Last)
	}
	if len(got.History) != 2 || got.History[0] != "new" {
		t.Fatalf("history = %#v, want [new old]", got.History)
	}
}

func TestInputHistorySnapshotKeepsSignalChannelSeparate(t *testing.T) {
	snapshot := InputHistorySnapshot{}
	snapshot.Signal = RecordChannelHistory(snapshot.Signal, "prop -time_ns")
	snapshot.Signal = RecordChannelHistory(snapshot.Signal, "event")

	if snapshot.Signal.Last != "event" {
		t.Fatalf("Signal.Last = %q, want %q", snapshot.Signal.Last, "event")
	}
	if len(snapshot.Filter.History) != 0 || len(snapshot.Search.History) != 0 {
		t.Fatal("signal entries must not leak into filter or search history")
	}
}

func TestInputHistorySignalChannelCapsAtMaxEntries(t *testing.T) {
	var channel InputChannelHistory
	for i := 0; i < MaxInputHistoryEntries+5; i++ {
		channel = RecordChannelHistory(channel, "spec"+strconv.Itoa(i))
	}
	// 개수만 보면 처음 10개를 남기거나 하나도 안 남겨도 통과한다. 어느 10개인지 본다.
	if got := len(channel.History); got != MaxInputHistoryEntries {
		t.Fatalf("history = %d entries, want exactly %d", got, MaxInputHistoryEntries)
	}
	// RecordHistoryEntry 는 새 값을 앞에 붙이고 앞 10개로 자른다. 최신이 먼저다.
	var want []string
	for i := MaxInputHistoryEntries + 4; i >= 5; i-- {
		want = append(want, "spec"+strconv.Itoa(i))
	}
	if !reflect.DeepEqual(channel.History, want) {
		t.Fatalf("history = %#v, want the most recent entries newest first %#v", channel.History, want)
	}
}
