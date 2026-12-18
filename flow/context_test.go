package flow

import (
	"context"
	"testing"
)

type fakeMD map[string][]string

type fakeRawMD struct {
	md fakeMD
}

type fakeMDKey struct{}

func TestExtractAndBindTestIDFromContext(t *testing.T) {
	SetEnabled(true)

	t.Run("explicit WithTestID", func(t *testing.T) {
		ctx := WithTestID(context.Background(), "tc-explicit")
		if got := ExtractTestIDFromContext(ctx); got != "tc-explicit" {
			t.Fatalf("expected tc-explicit, got %q", got)
		}
	})

	t.Run("gRPC-style map[string][]string x-test-id", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), fakeMDKey{}, fakeMD{
			"x-test-id": {"tc-grpc-123"},
		})
		// Wrap with cancelCtx to test walking parent chain.
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()

		restore := BindTestIDFromContext(ctx)
		if restore == nil {
			t.Fatalf("expected non-nil restore func")
		}
		if got := CurrentTestID(); got != "tc-grpc-123" {
			t.Fatalf("expected CurrentTestID=tc-grpc-123, got %q", got)
		}
		// Nested BindTestIDFromContext should fast-path return nil when already bound.
		if nested := BindTestIDFromContext(ctx); nested != nil {
			t.Fatalf("expected nil on nested bind when already bound")
		}
		restore()
		if got := CurrentTestID(); got != "" {
			t.Fatalf("expected empty TestID after restore, got %q", got)
		}
	})

	t.Run("gRPC-style rawMD struct with W3C traceparent", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), fakeMDKey{}, fakeRawMD{
			md: fakeMD{
				"traceparent": {"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
			},
		})
		if got := ExtractTestIDFromContext(ctx); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
			t.Fatalf("expected OTel trace ID, got %q", got)
		}
	})
}
