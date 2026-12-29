package cli

import (
	"flag"
	"fmt"
	"io"
)

type Options struct {
	InputPath  string
	OutPath    string
	ConfigPath string
	LogType    string
	SignalMode string
	Fields     string
	FieldsSet  bool // --fields was given, even with an empty value
	IgnoreCase bool
	Version    bool
}

const usageText = `Usage: logsee [options] [input-file|-]

Arguments:
  [input-file|-]                         로그 파일 지정. 지정하지 않거나 -이면 STDIO에서 로그를 읽어 들인다.

Options:
  --config <path>                        config.toml path
  --log-type <auto|plain|adb|kernel>     입력 로그의 타입
  --out <path>                           stdio SOT output path (default: ./logsee-YYYYMMDD-HHMMSS.log)
  --signal-mode <key[,key]...>           signal 모드로 시작한다. 키 필드로 행을 묶고 변경된 값을 강조한다.
  --fields <[-]name[,[-]name]...>        비교할 필드. name은 감시, -name은 제외
  --ignore-case                          ignore case for filtering
  --version                              print version and exit

Signal mode examples:
  --signal-mode prop,client_id           prop,client_id 값이 같은 로그를 한 행으로 묶는다
  --fields status                        status만 비교
  --fields -cookie                       cookie를 뺀 모든 필드를 비교
  --fields status,-status                비교 없음. 키로 묶기만 한다
  --fields status,-cookie                status만 비교. -cookie는 아무 일도 하지 않는다
  logsee --signal-mode prop --fields -time_ns,-cookie app.log
`

func Usage() string {
	return usageText
}

func ParseArgs(args []string) (Options, error) {
	var options Options
	flags := newFlagSet(&options)

	if err := flags.Parse(args); err != nil {
		return Options{}, err
	}
	// An empty --fields= is still a flag the user typed.
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "fields" {
			options.FieldsSet = true
		}
	})
	if options.LogType != "" && !isSupportedLogType(options.LogType) {
		return Options{}, fmt.Errorf("invalid --log-type %q: supported values are auto, plain, adb, and kernel", options.LogType)
	}

	remaining := flags.Args()
	if len(remaining) > 1 {
		return Options{}, fmt.Errorf("expected at most one input path, got %d", len(remaining))
	}
	if len(remaining) == 1 {
		options.InputPath = remaining[0]
	}
	return options, nil
}

func newFlagSet(options *Options) *flag.FlagSet {
	flags := flag.NewFlagSet("logsee", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {
		fmt.Fprint(flags.Output(), Usage())
	}
	flags.StringVar(&options.OutPath, "out", "", "stdio SOT output path")
	flags.StringVar(&options.ConfigPath, "config", "", "config file path")
	flags.StringVar(&options.LogType, "log-type", "", "input log type")
	flags.StringVar(&options.SignalMode, "signal-mode", "", "signal mode key fields")
	flags.StringVar(&options.Fields, "fields", "", "signal mode comparison fields")
	flags.BoolVar(&options.IgnoreCase, "ignore-case", false, "ignore case for filtering")
	flags.BoolVar(&options.Version, "version", false, "print version and exit")
	return flags
}

func isSupportedLogType(logType string) bool {
	switch logType {
	case "auto", "plain", "adb", "kernel":
		return true
	default:
		return false
	}
}
