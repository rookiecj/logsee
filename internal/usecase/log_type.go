package usecase

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type LogType string

const (
	LogTypeAuto   LogType = "auto"
	LogTypePlain  LogType = "plain"
	LogTypeADB    LogType = "adb"
	LogTypeKernel LogType = "kernel"
)

const DefaultLogTypeProbeLines = 200

type LogTypeConfig struct {
	Default    LogType
	ProbeLines int
	Patterns   map[LogType][]string
}

type LogLineSampler interface {
	SampleLines(context.Context, int) ([]string, error)
}

func DefaultLogTypeConfig() LogTypeConfig {
	return LogTypeConfig{
		Default:    LogTypeAuto,
		ProbeLines: DefaultLogTypeProbeLines,
		Patterns: map[LogType][]string{
			LogTypePlain:  {},
			LogTypeADB:    defaultADBPatterns(),
			LogTypeKernel: defaultKernelPatterns(),
		},
	}
}

func ResolveLogTypeConfig(cliDefault LogType, config LogTypeConfig) (LogTypeConfig, error) {
	resolved := DefaultLogTypeConfig()

	if config.Default != "" {
		resolved.Default = config.Default
	}
	if config.ProbeLines != 0 {
		resolved.ProbeLines = config.ProbeLines
	}
	for logType, patterns := range config.Patterns {
		if resolved.Patterns == nil {
			resolved.Patterns = map[LogType][]string{}
		}
		resolved.Patterns[logType] = append([]string(nil), patterns...)
	}
	if cliDefault != "" {
		resolved.Default = cliDefault
	}

	if err := validateLogTypeConfig(resolved); err != nil {
		return LogTypeConfig{}, err
	}
	return resolved, nil
}

func DetectLogType(ctx context.Context, sampler LogLineSampler, config LogTypeConfig) (LogType, error) {
	resolved, err := ResolveLogTypeConfig("", config)
	if err != nil {
		return "", err
	}
	if resolved.Default != LogTypeAuto {
		return resolved.Default, nil
	}
	if sampler == nil {
		return "", fmt.Errorf("log type detection requires a line sampler")
	}

	patterns, err := compileLogTypePatterns(resolved.Patterns)
	if err != nil {
		return "", err
	}
	lines, err := sampler.SampleLines(ctx, resolved.ProbeLines)
	if err != nil {
		return "", fmt.Errorf("sample log lines for type detection: %w", err)
	}

	scores := map[LogType]int{}
	for _, line := range lines {
		for logType, typedPatterns := range patterns {
			for _, pattern := range typedPatterns {
				if pattern.MatchString(line) {
					scores[logType]++
				}
			}
		}
	}

	winner := LogTypePlain
	winningScore := 0
	tied := false
	for _, logType := range []LogType{LogTypeADB, LogTypeKernel} {
		score := scores[logType]
		switch {
		case score > winningScore:
			winner = logType
			winningScore = score
			tied = false
		case score > 0 && score == winningScore:
			tied = true
		}
	}
	if winningScore == 0 || tied {
		return LogTypePlain, nil
	}
	return winner, nil
}

func ExtractLogLevel(logType LogType, line string) (string, bool) {
	switch logType {
	case LogTypeADB:
		for _, pattern := range logPrefixPatterns[logType] {
			if match := pattern.FindStringSubmatch(line); match != nil {
				return normalizeADBLevel(match[pattern.SubexpIndex("level")]), true
			}
		}
	case LogTypeKernel:
		if match := kernelBracketLevelPattern.FindStringSubmatch(line); len(match) == 2 {
			return match[1], true
		}
	}
	return "", false
}

// logPrefixEnd returns the byte offset where the line prefix of logType ends,
// or 0 when line has none.
func logPrefixEnd(logType LogType, line string) int {
	for _, pattern := range logPrefixPatterns[logType] {
		if match := pattern.FindStringIndex(line); match != nil {
			return match[1]
		}
	}
	return 0
}

// SameSignalPrefix reports whether signal mode reads the same part of every line
// under both log types.
func SameSignalPrefix(a, b LogType) bool {
	return slices.Equal(logPrefixPatterns[a], logPrefixPatterns[b])
}

func validateLogTypeConfig(config LogTypeConfig) error {
	if !isValidLogTypeMode(config.Default, true) {
		return fmt.Errorf("invalid log type default %q: want auto, plain, adb, or kernel", config.Default)
	}
	if config.ProbeLines < 1 {
		return fmt.Errorf("log_type.probe_lines must be 1 or greater")
	}
	for logType := range config.Patterns {
		if !isValidLogTypeMode(logType, false) {
			return fmt.Errorf("invalid log type pattern key %q: want plain, adb, or kernel", logType)
		}
	}
	if _, err := compileLogTypePatterns(config.Patterns); err != nil {
		return err
	}
	return nil
}

func compileLogTypePatterns(patterns map[LogType][]string) (map[LogType][]*regexp.Regexp, error) {
	compiled := map[LogType][]*regexp.Regexp{}
	for logType, typedPatterns := range patterns {
		for _, pattern := range typedPatterns {
			re, err := regexp.Compile(pattern)
			if err != nil {
				return nil, fmt.Errorf("invalid regex for log type %s pattern %q: %w", logType, pattern, err)
			}
			compiled[logType] = append(compiled[logType], re)
		}
	}
	return compiled, nil
}

func isValidLogTypeMode(logType LogType, allowAuto bool) bool {
	switch logType {
	case LogTypePlain, LogTypeADB, LogTypeKernel:
		return true
	case LogTypeAuto:
		return allowAuto
	default:
		return false
	}
}

func defaultADBPatterns() []string {
	return []string{
		adbModernLevelPattern.String(),
		adbLegacyLevelPattern.String(),
		adbTimeLevelPattern.String(),
	}
}

func defaultKernelPatterns() []string {
	return []string{kernelTimestampPattern.String(), kernelSyslogPattern.String()}
}

// LogColumn is the byte range of a field, excluding its separators.
type LogColumn struct{ Start, End int }

// LogColumns returns fields in their original display order. An unrecognized
// line has one column containing its entire text.
func LogColumns(logType LogType, line string) []LogColumn {
	patterns := logPrefixPatterns[logType]
	if logType == LogTypeKernel {
		patterns = []*regexp.Regexp{kernelTimestampPattern, kernelSyslogPattern}
	}
	for _, pattern := range patterns {
		match := pattern.FindStringSubmatchIndex(line)
		if match == nil {
			continue
		}
		columns := make([]LogColumn, 0, 6)
		add := func(start, end int) {
			if start < 0 || start == end {
				return
			}
			value := strings.TrimLeft(line[start:end], " \t")
			start = end - len(value)
			end = start + len(strings.TrimRight(value, " \t"))
			if start < end {
				columns = append(columns, LogColumn{start, end})
			}
		}
		for i := 2; i < len(match); i += 2 {
			add(match[i], match[i+1])
		}
		message := match[1]
		if pattern == adbModernLevelPattern {
			tagEnd := strings.Index(line[message:], ": ")
			if tagEnd < 0 {
				tagEnd = strings.IndexByte(line[message:], ':')
			}
			if tagEnd >= 0 {
				add(message, message+tagEnd)
				message += tagEnd + 1
			}
		}
		if pattern == kernelTimestampPattern {
			if level := kernelBracketLevelPattern.FindStringSubmatchIndex(line); level != nil {
				add(level[2], level[3])
				message = level[1]
			}
		}
		add(message, len(line))
		return columns
	}
	return []LogColumn{{0, len(line)}}
}

func normalizeADBLevel(level string) string {
	switch level {
	case "V":
		return "VERBOSE"
	case "D":
		return "DEBUG"
	case "I":
		return "INFO"
	case "W":
		return "WARN"
	case "E":
		return "ERROR"
	case "F":
		return "FATAL"
	default:
		return ""
	}
}

var (
	// `-v threadtime`, the logcat default; `-v year` adds the year.
	adbModernLevelPattern = regexp.MustCompile(`^((?:\d{4}-)?\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\.\d+)\s+(\d+)\s+(\d+)\s+(?P<level>[VDIWEF])\s+`)
	adbLegacyLevelPattern = regexp.MustCompile(`^(?P<level>[VDIWEF])/([^:]+?)(?:\([ \t]*(\d+)\))?:\s+`)
	// `-v time`. logcat pads the pid to five columns, which keeps a line such
	// as "12-30 10:00:00.000 D/tag(5): retry" out.
	adbTimeLevelPattern       = regexp.MustCompile(`^((?:\d{4}-)?\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\.\d+)\s+(?P<level>[VDIWEF])/(.*?)\(([ \d]{4,}\d)\):\s*`)
	kernelTimestampPattern    = regexp.MustCompile(`^(\[[\s\d.]+\])\s+`)
	kernelSyslogPattern       = regexp.MustCompile(`^(\w{3}\s+\d+\s+\d{2}:\d{2}:\d{2})\s+(\S+)\s+(kernel):`)
	kernelBracketLevelPattern = regexp.MustCompile(`^\[[\s\d.]+\]\s+([A-Z]+):`)

	// logPrefixPatterns lists, per log type, the patterns that match the line
	// prefix signal mode does not read. A pattern must be anchored with ^.
	logPrefixPatterns = map[LogType][]*regexp.Regexp{
		LogTypeADB: {adbModernLevelPattern, adbLegacyLevelPattern, adbTimeLevelPattern},
	}
)
