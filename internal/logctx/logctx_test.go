package logctx_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/logctx"
)

func TestHandlerAddsRequestID(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	log := slog.New(logctx.NewHandler(slog.NewJSONHandler(&buf, nil))).With("component", "test")
	ctx := logctx.WithRequestID(context.Background(), "req-1")

	log.InfoContext(ctx, "with id")
	log.InfoContext(context.Background(), "without id")
	log.InfoContext(ctx, "explicit", "request_id", "other")

	dec := json.NewDecoder(&buf)

	var lines []map[string]any

	for dec.More() {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}

		lines = append(lines, m)
	}

	if len(lines) != 3 {
		t.Fatalf("got %d lines", len(lines))
	}

	if lines[0]["request_id"] != "req-1" || lines[0]["component"] != "test" {
		t.Errorf("line 1: %v", lines[0])
	}

	if _, ok := lines[1]["request_id"]; ok {
		t.Errorf("line 2: %v", lines[1])
	}

	if lines[2]["request_id"] != "other" {
		t.Errorf("line 3: %v", lines[2])
	}
}
