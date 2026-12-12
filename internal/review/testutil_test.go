package review

import (
	"log/slog"
	"os"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}

func readFile(p string) (string, error) {
	b, err := os.ReadFile(p)
	return string(b), err
}
