package flow

import (
	"context"
	"reflect"
	"strings"
)

type testIDCtxKey struct{}

// WithTestID returns a derived context carrying testID for flow isolation.
func WithTestID(ctx context.Context, testID string) context.Context {
	if ctx == nil || testID == "" {
		return ctx
	}
	return context.WithValue(ctx, testIDCtxKey{}, testID)
}

// BindTestIDFromContext extracts a test/trace identifier from ctx and binds it to the
// current goroutine if no TestID is already bound.
//
// Supported sources (in priority order):
//  1. Explicit flow.WithTestID(ctx, id)
//  2. Incoming gRPC metadata (map[string][]string) keys: "x-test-id", "traceparent" (W3C OTel TraceID)
//
// It returns a restore function (or nil if nothing was bound). Fast-path returns nil
// immediately when flow is disabled or the goroutine already has a TestID.
func BindTestIDFromContext(ctx context.Context) func() {
	if ctx == nil || !defaultTracker.enabled.Load() {
		return nil
	}
	if CurrentTestID() != "" {
		return nil
	}
	tid := ExtractTestIDFromContext(ctx)
	if tid == "" {
		return nil
	}
	return SetTestID(tid)
}

// ExtractTestIDFromContext inspects ctx for an explicit TestID or incoming gRPC metadata
// ("x-test-id" / W3C "traceparent") using pure Go stdlib reflection (zero grpc dependency).
func ExtractTestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(testIDCtxKey{}).(string); ok && v != "" {
		return v
	}

	// Walk standard context.Context chain (valueCtx / cancelCtx / timerCtx) looking for
	// a map[string][]string (such as google.golang.org/grpc/metadata.MD).
	cur := reflect.ValueOf(ctx)
	for depth := 0; depth < 32 && cur.IsValid(); depth++ {
		if cur.Kind() == reflect.Interface {
			if cur.IsNil() {
				break
			}
			cur = cur.Elem()
		}
		if cur.Kind() == reflect.Ptr {
			if cur.IsNil() {
				break
			}
			cur = cur.Elem()
		}
		if cur.Kind() != reflect.Struct {
			break
		}

		// Check `val` field (present on context.valueCtx).
		if valField := cur.FieldByName("val"); valField.IsValid() {
			if tid := extractFromMetadataValue(valField); tid != "" {
				return tid
			}
		}

		// Advance to parent Context field.
		parent := cur.FieldByName("Context")
		if !parent.IsValid() {
			break
		}
		cur = parent
	}
	return ""
}

func extractFromMetadataValue(v reflect.Value) string {
	if !v.IsValid() {
		return ""
	}
	if v.Kind() == reflect.Interface {
		if v.IsNil() {
			return ""
		}
		v = v.Elem()
	}
	if v.Kind() == reflect.Ptr {
		if v.IsNil() {
			return ""
		}
		v = v.Elem()
	}
	// Match map[string][]string (e.g. grpc/metadata.MD) or struct wrapping one (grpc rawMD).
	if v.Kind() == reflect.Struct {
		// grpc-go stores incoming metadata in a struct with field `md` of type MD (map[string][]string).
		if mdField := v.FieldByName("md"); mdField.IsValid() {
			if tid := extractFromStringSliceMap(mdField); tid != "" {
				return tid
			}
		}
		return ""
	}
	return extractFromStringSliceMap(v)
}

func extractFromStringSliceMap(v reflect.Value) string {
	if !v.IsValid() || v.Kind() != reflect.Map || v.IsNil() {
		return ""
	}
	t := v.Type()
	if t.Key().Kind() != reflect.String || t.Elem().Kind() != reflect.Slice || t.Elem().Elem().Kind() != reflect.String {
		return ""
	}

	// 1. Prefer explicit "x-test-id"
	if val := lookupFirstString(v, "x-test-id"); val != "" {
		return val
	}
	if val := lookupFirstString(v, "X-Test-ID"); val != "" {
		return val
	}
	// 2. Fallback to W3C OTel "traceparent" ("00-<32hex-traceid>-<16hex-spanid>-<flags>")
	if tp := lookupFirstString(v, "traceparent"); tp != "" {
		if tid := parseTraceparent(tp); tid != "" {
			return tid
		}
	}
	return ""
}

func lookupFirstString(m reflect.Value, key string) string {
	mv := m.MapIndex(reflect.ValueOf(key))
	if !mv.IsValid() || mv.Len() == 0 {
		return ""
	}
	return strings.TrimSpace(mv.Index(0).String())
}

func parseTraceparent(tp string) string {
	parts := strings.Split(strings.TrimSpace(tp), "-")
	if len(parts) >= 2 && len(parts[1]) == 32 {
		return parts[1]
	}
	return ""
}
