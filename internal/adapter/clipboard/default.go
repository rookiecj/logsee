package clipboard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"logsee/internal/port"
)

// DefaultWriter returns the platform clipboard adapter for interactive copy (c).
func DefaultWriter(output io.Writer) port.ClipboardWriter {
	var native port.ClipboardWriter = XclipWriter{}
	if runtime.GOOS == "darwin" {
		native = PbcopyWriter{}
	}
	if tty, ok := output.(*os.File); ok && tty != nil && term.IsTerminal(tty.Fd()) && os.Getenv("TERM") != "dumb" {
		return terminalFallback{native: native, output: tty}
	}
	return native
}

type terminalFallback struct {
	native port.ClipboardWriter
	output io.Writer
}

func (w terminalFallback) WriteText(ctx context.Context, text string) error {
	nativeErr := w.native.WriteText(ctx, text)
	if nativeErr == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := io.WriteString(w.output, ansi.SetSystemClipboard(text)); err != nil {
		return errors.Join(nativeErr, fmt.Errorf("write terminal clipboard: %w", err))
	}
	return nil
}

// DefaultCommandName reports the external command used by DefaultWriter on this OS.
func DefaultCommandName() string {
	switch runtime.GOOS {
	case "darwin":
		return "pbcopy"
	case "linux":
		return "xclip"
	default:
		return "xclip"
	}
}

// InstallHint returns a short note when the default clipboard command may be missing.
func InstallHint() string {
	switch runtime.GOOS {
	case "darwin":
		return "macOS includes /usr/bin/pbcopy; if copy fails, verify pbcopy is available in PATH"
	case "linux":
		return "install xclip, for example: apt install xclip  or  brew install xclip"
	default:
		return fmt.Sprintf("install %s for clipboard copy on %s", DefaultCommandName(), runtime.GOOS)
	}
}
