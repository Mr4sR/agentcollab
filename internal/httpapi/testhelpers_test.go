package httpapi

import (
	"io"
	"log/slog"
)

// discardLogger returns a logger that writes nowhere, for tests that exercise
// error paths without noisy output.
func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}