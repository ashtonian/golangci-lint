package logscope

import (
	"context"
	"log/slog"
	"net/http"
)

func blank(_ context.Context)        { slog.Warn("context") }
func request(_ *http.Request)        { slog.Warn("request") }
func namedRequest(req *http.Request) { slog.Warn("named request") }
func usable(ctx context.Context)     { slog.Warn("named") }
func shadow(ctx context.Context, enabled bool) {
	if enabled {
		ctx := "message"
		slog.Warn(ctx)
	}
}

func shadowType(ctx context.Context) {
	{
		type ctx = context.Context
		slog.Warn("type")
	}
}
