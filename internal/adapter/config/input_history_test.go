package config

import (
	"path/filepath"
	"reflect"
	"testing"

	"logsee/internal/usecase"
)

func TestLoadSaveInputHistory_RoundTripsSnapshot(t *testing.T) {
	// Given: a temp home dir and a snapshot with filter/search data
	home := t.TempDir()
	path := ResolveInputHistoryPath(home)
	snapshot := usecase.InputHistorySnapshot{
		Filter: usecase.InputChannelHistory{
			Last:    "error",
			History: []string{"error", "timeout"},
		},
		Search: usecase.InputChannelHistory{
			Last:    "db",
			History: []string{"db", "ready"},
		},
	}

	// When: saving then loading
	if err := SaveInputHistory(path, snapshot); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := LoadInputHistory(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	// Then: values match
	if got.Filter.Last != "error" || len(got.Filter.History) != 2 {
		t.Fatalf("filter = %#v, want last error and two entries", got.Filter)
	}
	if got.Search.Last != "db" || len(got.Search.History) != 2 {
		t.Fatalf("search = %#v, want last db and two entries", got.Search)
	}
	if filepath.Base(path) != "input_history.json" {
		t.Fatalf("path base = %q, want input_history.json", filepath.Base(path))
	}
}

func TestLoadInputHistory_MissingFileReturnsEmpty(t *testing.T) {
	// Given: no history file
	path := filepath.Join(t.TempDir(), "missing.json")

	// When: loading
	got, err := LoadInputHistory(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	// Then: snapshot is empty
	if got.Filter.Last != "" || len(got.Filter.History) != 0 {
		t.Fatalf("filter = %#v, want empty", got.Filter)
	}
}

func TestInputHistoryRoundTripsSignalChannel(t *testing.T) {
	// Three different values, so a channel mapped to the wrong field is caught.
	path := filepath.Join(t.TempDir(), "input_history.json")
	want := usecase.InputHistorySnapshot{
		Filter: usecase.InputChannelHistory{
			Last:    "level:ERROR",
			History: []string{"level:ERROR", "tag:db"},
		},
		Search: usecase.InputChannelHistory{
			Last:    "timeout",
			History: []string{"timeout", "ready"},
		},
		Signal: usecase.InputChannelHistory{
			Last:    "prop,client_id -time_ns",
			History: []string{"prop,client_id -time_ns", "event"},
		},
	}

	if err := SaveInputHistory(path, want); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := LoadInputHistory(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot = %#v, want %#v", got, want)
	}
}

// testdata holds a file written by the build before the --signal-mode rename
// (3d374b1). The check is on the recovered entries, not on a json tag: a test
// that spells the tag would be renamed along with it.
func TestLoadInputHistoryReadsThePreRenameFile(t *testing.T) {
	got, err := LoadInputHistory(filepath.Join("testdata", "input_history_pre_rename.json"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	want := usecase.InputChannelHistory{
		Last:    "prop,client_id -time_ns",
		History: []string{"prop,client_id -time_ns", "event"},
	}
	if !reflect.DeepEqual(got.Signal, want) {
		t.Fatalf("signal history = %#v, want %#v", got.Signal, want)
	}
}
