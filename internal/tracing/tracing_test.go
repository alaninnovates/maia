package tracing

import (
	"context"
	"sync"
	"testing"
	"time"
)

// testExporter collects exported spans for assertions.
type testExporter struct {
	mu    sync.Mutex
	spans []SpanData
}

func (e *testExporter) Export(span SpanData) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.spans = append(e.spans, span)
}

func (e *testExporter) Spans() []SpanData {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]SpanData(nil), e.spans...)
}

func TestTracerDisabled(t *testing.T) {
	tracer := NewTracer(Config{Enabled: false})
	ctx, span := tracer.Start(context.Background(), "test")
	if span != nil {
		t.Error("expected nil span when disabled")
	}
	// Nil-safe operations should not panic.
	span.End()
	span.SetAttributes(String("key", "value"))
	span.SetStatus(StatusOK, "")
	span.AddEvent("event")
	span.RecordError(nil)
	span.Name()
	span.Duration()
	if ctx.Value(contextKey{}) != nil {
		t.Error("expected no span in context when disabled")
	}
}

func TestTracerEnabled(t *testing.T) {
	exp := &testExporter{}
	tracer := NewTracer(Config{Enabled: true, ServiceName: "test", ExportLogs: false})
	tracer.AddExporter(exp)

	_, span := tracer.Start(context.Background(), "test.op",
		WithKind(KindServer),
		WithAttributes(String("http.method", "GET")),
	)
	if span == nil {
		t.Fatal("expected non-nil span when enabled")
	}

	span.SetAttributes(Int("status_code", 200))
	span.AddEvent("processing", String("step", "1"))
	span.End()

	spans := exp.Spans()
	if len(spans) != 1 {
		t.Fatalf("expected 1 span, got %d", len(spans))
	}
	s := spans[0]
	if s.Name != "test.op" {
		t.Errorf("name = %q, want %q", s.Name, "test.op")
	}
	if s.Kind != "server" {
		t.Errorf("kind = %q, want %q", s.Kind, "server")
	}
	if s.Status != "ok" {
		t.Errorf("status = %q, want %q", s.Status, "ok")
	}
	if s.Duration <= 0 {
		t.Error("expected positive duration")
	}
	if s.Attrs["http.method"] != "GET" {
		t.Errorf("attrs[http.method] = %v, want GET", s.Attrs["http.method"])
	}
	if s.Attrs["status_code"] != 200 {
		t.Errorf("attrs[status_code] = %v, want 200", s.Attrs["status_code"])
	}
	if len(s.Events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(s.Events))
	}
	if s.Events[0].Name != "processing" {
		t.Errorf("event name = %q, want %q", s.Events[0].Name, "processing")
	}
}

func TestTracerRecordError(t *testing.T) {
	exp := &testExporter{}
	tracer := NewTracer(Config{Enabled: true, ExportLogs: false})
	tracer.AddExporter(exp)

	_, span := tracer.Start(context.Background(), "test")
	span.RecordError(fmtError("something failed"))
	span.End()

	spans := exp.Spans()
	if len(spans) != 1 {
		t.Fatalf("expected 1 span, got %d", len(spans))
	}
	s := spans[0]
	if s.Status != "error" {
		t.Errorf("status = %q, want %q", s.Status, "error")
	}
	if s.StatusMsg != "something failed" {
		t.Errorf("status_msg = %q, want %q", s.StatusMsg, "something failed")
	}
	if s.Attrs["error.message"] != "something failed" {
		t.Errorf("attrs[error.message] = %v", s.Attrs["error.message"])
	}
}

func TestTracerFromContext(t *testing.T) {
	tracer := NewTracer(Config{Enabled: true, ExportLogs: false})
	ctx, span := tracer.Start(context.Background(), "parent")

	retrieved := FromContext(ctx)
	if retrieved != span {
		t.Error("FromContext should return the same span")
	}

	// Nested span.
	childCtx, childSpan := tracer.Start(ctx, "child")
	if childSpan == nil {
		t.Fatal("child span should not be nil")
	}
	childSpan.End()

	// Original context should still have the parent.
	parentSpan := FromContext(ctx)
	if parentSpan != span {
		t.Error("parent context should still reference parent span")
	}

	// Child context should have the child span.
	childFromCtx := FromContext(childCtx)
	if childFromCtx != childSpan {
		t.Error("child context should reference child span")
	}
	_ = span.End // just to use it
}

func TestTracerConcurrent(t *testing.T) {
	exp := &testExporter{}
	tracer := NewTracer(Config{Enabled: true, ExportLogs: false})
	tracer.AddExporter(exp)

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, span := tracer.Start(context.Background(), "concurrent.op")
			span.SetAttributes(Int("i", i))
			span.End()
		}(i)
	}
	wg.Wait()

	spans := exp.Spans()
	if len(spans) != 100 {
		t.Errorf("expected 100 spans, got %d", len(spans))
	}
}

func TestTraceLLMCall(t *testing.T) {
	exp := &testExporter{}
	tracer := NewTracer(Config{Enabled: true, ExportLogs: false})
	tracer.AddExporter(exp)

	_, span := TraceLLMCall(context.Background(), tracer, "gpt-4")
	span.End()

	spans := exp.Spans()
	if len(spans) != 1 {
		t.Fatalf("expected 1 span, got %d", len(spans))
	}
	if spans[0].Name != "llm.invoke" {
		t.Errorf("name = %q, want %q", spans[0].Name, "llm.invoke")
	}
	if spans[0].Kind != "client" {
		t.Errorf("kind = %q, want %q", spans[0].Kind, "client")
	}
	if spans[0].Attrs["llm.model"] != "gpt-4" {
		t.Errorf("model attr = %v", spans[0].Attrs["llm.model"])
	}
}

func TestTraceToolCall(t *testing.T) {
	exp := &testExporter{}
	tracer := NewTracer(Config{Enabled: true, ExportLogs: false})
	tracer.AddExporter(exp)

	_, span := TraceToolCall(context.Background(), tracer, "shell")
	span.End()

	spans := exp.Spans()
	if spans[0].Name != "tool.execute" {
		t.Errorf("name = %q, want %q", spans[0].Name, "tool.execute")
	}
	if spans[0].Attrs["tool.name"] != "shell" {
		t.Errorf("tool attr = %v", spans[0].Attrs["tool.name"])
	}
}

func TestTraceAgentIteration(t *testing.T) {
	exp := &testExporter{}
	tracer := NewTracer(Config{Enabled: true, ExportLogs: false})
	tracer.AddExporter(exp)

	_, span := TraceAgentIteration(context.Background(), tracer, 3)
	span.End()

	spans := exp.Spans()
	if spans[0].Name != "agent.iteration.3" {
		t.Errorf("name = %q, want %q", spans[0].Name, "agent.iteration.3")
	}
}

func TestTraceDisabledConvenienceFunctions(t *testing.T) {
	tracer := NewTracer(Config{Enabled: false})

	ctx1, span1 := TraceLLMCall(context.Background(), tracer, "gpt-4")
	if span1 != nil {
		t.Error("expected nil span when disabled")
	}

	ctx2, span2 := TraceToolCall(ctx1, tracer, "shell")
	if span2 != nil {
		t.Error("expected nil span when disabled")
	}

	ctx3, span3 := TraceAgentIteration(ctx2, tracer, 1)
	if span3 != nil {
		t.Error("expected nil span when disabled")
	}
	_ = ctx3
}

func TestSpanNameAndDuration(t *testing.T) {
	exp := &testExporter{}
	tracer := NewTracer(Config{Enabled: true, ExportLogs: false})
	tracer.AddExporter(exp)

	_, span := tracer.Start(context.Background(), "timed.op")
	if span.Name() != "timed.op" {
		t.Errorf("Name() = %q, want %q", span.Name(), "timed.op")
	}

	time.Sleep(5 * time.Millisecond)
	span.End()

	if span.Duration() < 5*time.Millisecond {
		t.Errorf("Duration() = %v, want >= 5ms", span.Duration())
	}
}

// fmtError creates a simple error (avoids importing fmt in test).
type fmtErr string

func fmtError(s string) error { return fmtErr(s) }
func (e fmtErr) Error() string { return string(e) }
