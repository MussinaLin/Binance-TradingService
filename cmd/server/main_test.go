package main

import (
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseLogLevel(t *testing.T) {
	tests := []struct {
		raw  string
		want slog.Level
	}{
		{"debug", slog.LevelDebug},
		{"DEBUG", slog.LevelDebug},
		{"info", slog.LevelInfo},
		{"warn", slog.LevelWarn},
		{"error", slog.LevelError},
		{"", slog.LevelInfo},
		{"nonsense", slog.LevelInfo},
	}

	for _, tc := range tests {
		assert.Equal(t, tc.want, parseLogLevel(tc.raw), "input %q", tc.raw)
	}
}

func TestHealthcheckFailsWhenNothingIsListening(t *testing.T) {
	t.Setenv("HTTP_PORT", "1") // nothing listens on port 1

	assert.Equal(t, 1, healthcheck())
}
