package server

import (
	"fmt"
	"testing"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/store"
)

func TestClassifyErrorStatus_Forbidden(t *testing.T) {
	if got := classifyErrorStatus(engine.ErrPermissionDenied); got != "forbidden" {
		t.Fatalf("expected classifyErrorStatus(engine.ErrPermissionDenied) = %q, got %q", "forbidden", got)
	}
	if got := classifyErrorStatus(fmt.Errorf("wrapped: %w", store.ErrPermissionDenied)); got != "forbidden" {
		t.Fatalf("expected classifyErrorStatus(wrapped store.ErrPermissionDenied) = %q, got %q", "forbidden", got)
	}
}
