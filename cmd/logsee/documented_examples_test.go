package main

import (
	"strings"
	"testing"

	"logsee/internal/adapter/cli"
	"logsee/internal/adapter/tui"
	"logsee/internal/usecase"
)

// Every signal flag example in the usage text and the help modal runs as
// written. The examples are cut out of the shown text, split on spaces the way
// an unquoted shell line is, and parsed. A value that needs quotes leaves a
// stray word behind and fails here. The shipped `--signal <key[,key] [-field]...>`
// was such a value.
func TestDocumentedSignalExamplesRunUnquoted(t *testing.T) {
	// 80 columns: an example cut off by the screen edge fails too.
	sources := map[string][]string{
		"usage": strings.Split(cli.Usage(), "\n"),
		"help":  tui.HelpViewportLines(0, 200, 80),
	}
	for name, lines := range sources {
		seen := map[string]bool{}
		for _, line := range lines {
			start := -1
			for _, flag := range []string{"--signal-mode ", "--fields "} {
				if i := strings.Index(line, flag); i >= 0 && (start < 0 || i < start) {
					start = i
				}
			}
			if start < 0 {
				continue
			}
			// Two spaces separate an example from its description.
			example, _, _ := strings.Cut(line[start:], "  ")
			words := strings.Fields(example)
			if strings.Contains(example, "<") {
				if len(words) != 2 {
					t.Errorf("%s: placeholder %q holds a space", name, example)
				}
				continue
			}

			options, err := cli.ParseArgs(words)
			if err != nil {
				t.Errorf("%s: %q does not parse: %v", name, example, err)
				continue
			}
			if options.InputPath != "" && !strings.HasSuffix(options.InputPath, ".log") {
				t.Errorf("%s: %q leaves the stray word %q", name, example, options.InputPath)
			}
			keys := options.SignalMode
			if keys == "" {
				keys = "unused_key"
			} else {
				seen["--signal-mode"] = true
			}
			spec, err := usecase.ParseSignalSpec(keys, false)
			if err != nil {
				t.Errorf("%s: %q: keys: %v", name, example, err)
				continue
			}
			if options.FieldsSet {
				seen["--fields"] = true
				if _, err := spec.WithFields(options.Fields); err != nil {
					t.Errorf("%s: %q: fields: %v", name, example, err)
				}
			}
		}
		for _, flag := range []string{"--signal-mode", "--fields"} {
			if !seen[flag] {
				t.Errorf("%s shows no runnable %s example", name, flag)
			}
		}
	}
}
