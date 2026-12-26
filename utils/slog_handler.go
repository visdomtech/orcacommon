package utils

import (
	"context"
	"log/slog"
	"os"
)

// SplitLevelHandler routes log records to stdout for levels below Error,
// and to stderr for Error and above.
type SplitLevelHandler struct {
	StdHandler slog.Handler
	ErrHandler slog.Handler
}

func (h *SplitLevelHandler) Enabled(_ context.Context, level slog.Level) bool {
	if level >= slog.LevelError {
		return h.ErrHandler.Enabled(context.Background(), level)
	}
	return h.StdHandler.Enabled(context.Background(), level)
}

func (h *SplitLevelHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelError {
		return h.ErrHandler.Handle(ctx, r)
	}
	return h.StdHandler.Handle(ctx, r)
}

func (h *SplitLevelHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &SplitLevelHandler{
		StdHandler: h.StdHandler.WithAttrs(attrs),
		ErrHandler: h.ErrHandler.WithAttrs(attrs),
	}
}

func (h *SplitLevelHandler) WithGroup(name string) slog.Handler {
	return &SplitLevelHandler{
		StdHandler: h.StdHandler.WithGroup(name),
		ErrHandler: h.ErrHandler.WithGroup(name),
	}
}

// SetupDefaultJSONLogger installs the process-wide default slog logger using
// SplitLevelHandler backed by JSON handlers on stdout and stderr at level.
// Passing a *slog.LevelVar lets callers adjust the level at runtime.
func SetupDefaultJSONLogger(level slog.Leveler) {
	h := &SplitLevelHandler{
		StdHandler: slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}),
		ErrHandler: slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}),
	}
	slog.SetDefault(slog.New(h))
}
