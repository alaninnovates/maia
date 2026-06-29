// Package tracing provides lightweight distributed tracing for the Maia gateway.
//
// The tracing system is designed to be optional and zero-overhead when disabled.
// When enabled, it captures spans for HTTP requests, LLM calls, tool executions,
// and agent iterations.  Spans are exported as structured log entries.
//
// Future iterations can add OTLP export for integration with Jaeger, Zipkin,
// or any OpenTelemetry-compatible backend.
package tracing

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// ---------------------------------------------------------------------------
// Configuration
// ---------------------------------------------------------------------------

// Config controls the tracing behaviour.
type Config struct {
	Enabled     bool   `yaml:"enabled"`       // Enable tracing (default: false)
	ServiceName string `yaml:"service_name"`  // Service name for spans (default: "maia")
	Endpoint    string `yaml:"endpoint"`      // OTLP endpoint (reserved for future use)
	ExportLogs  bool   `yaml:"export_logs"`   // Export spans as structured log entries
}

// DefaultConfig returns a disabled tracing config.
func DefaultConfig() Config {
	return Config{
		Enabled:     false,
		ServiceName: "maia",
		ExportLogs:  true,
	}
}

// ---------------------------------------------------------------------------
// Span data
// ---------------------------------------------------------------------------

// SpanKind classifies the type of span.
type SpanKind int

const (
	KindInternal SpanKind = iota // Internal operation
	KindServer                   // HTTP server handler
	KindClient                   // Outbound client call
)

func (k SpanKind) String() string {
	switch k {
	case KindInternal:
		return "internal"
	case KindServer:
		return "server"
	case KindClient:
		return "client"
	default:
		return "unknown"
	}
}

// Attribute is a key-value pair attached to a span.
type Attribute struct {
	Key   string
	Value any
}

// String creates a string attribute.
func String(key, value string) Attribute { return Attribute{Key: key, Value: value} }

// Int creates an int attribute.
func Int(key string, value int) Attribute { return Attribute{Key: key, Value: value} }

// Float64 creates a float64 attribute.
func Float64(key string, value float64) Attribute { return Attribute{Key: key, Value: value} }

// Bool creates a bool attribute.
func Bool(key string, value bool) Attribute { return Attribute{Key: key, Value: value} }

// SpanStatus represents the result of a span.
type SpanStatus int

const (
	StatusOK    SpanStatus = iota // Operation succeeded
	StatusError                   // Operation failed
)

// Span represents an in-progress operation.
type Span struct {
	name       string
	kind       SpanKind
	status     SpanStatus
	statusMsg  string
	startTime  time.Time
	endTime    time.Time
	attributes []Attribute
	events     []SpanEvent
	tracer     *Tracer
}

// SpanEvent is a timed log entry within a span.
type SpanEvent struct {
	Name       string
	Time       time.Time
	Attributes []Attribute
}

// End completes the span and records it.
func (s *Span) End() {
	if s == nil {
		return
	}
	s.endTime = time.Now()
	s.tracer.record(s)
}

// SetAttributes adds attributes to the span.
func (s *Span) SetAttributes(attrs ...Attribute) {
	if s == nil {
		return
	}
	s.attributes = append(s.attributes, attrs...)
}

// SetStatus sets the span's status.
func (s *Span) SetStatus(status SpanStatus, msg string) {
	if s == nil {
		return
	}
	s.status = status
	s.statusMsg = msg
}

// AddEvent adds a timed event to the span.
func (s *Span) AddEvent(name string, attrs ...Attribute) {
	if s == nil {
		return
	}
	s.events = append(s.events, SpanEvent{
		Name:       name,
		Time:       time.Now(),
		Attributes: attrs,
	})
}

// RecordError records an error on the span.
func (s *Span) RecordError(err error) {
	if s == nil || err == nil {
		return
	}
	s.SetStatus(StatusError, err.Error())
	s.SetAttributes(String("error.message", err.Error()))
}

// Name returns the span's operation name.
func (s *Span) Name() string {
	if s == nil {
		return ""
	}
	return s.name
}

// Duration returns the span's duration (only valid after End()).
func (s *Span) Duration() time.Duration {
	if s == nil {
		return 0
	}
	return s.endTime.Sub(s.startTime)
}

// ---------------------------------------------------------------------------
// Span data (completed, for export)
// ---------------------------------------------------------------------------

// SpanData is the completed span data, ready for export.
type SpanData struct {
	Name      string          `json:"name"`
	Kind      string          `json:"kind"`
	Status    string          `json:"status"`
	StatusMsg string          `json:"status_message,omitempty"`
	StartTime time.Time       `json:"start_time"`
	EndTime   time.Time       `json:"end_time"`
	Duration  time.Duration   `json:"duration_ns"`
	Attrs     map[string]any  `json:"attributes,omitempty"`
	Events    []SpanEventData `json:"events,omitempty"`
}

// SpanEventData is a serializable event.
type SpanEventData struct {
	Name  string         `json:"name"`
	Time  time.Time      `json:"time"`
	Attrs map[string]any `json:"attributes,omitempty"`
}

// ---------------------------------------------------------------------------
// Tracer
// ---------------------------------------------------------------------------

type contextKey struct{}

// Tracer creates and records spans.
type Tracer struct {
	config    Config
	exporters []Exporter
	mu        sync.Mutex
}

// NewTracer creates a new tracer.  If config.Enabled is false, all operations
// are no-ops (Start returns nil spans).
func NewTracer(cfg Config) *Tracer {
	t := &Tracer{config: cfg}
	if cfg.ExportLogs {
		t.exporters = append(t.exporters, &logExporter{service: cfg.ServiceName})
	}
	return t
}

// AddExporter adds a custom span exporter.
func (t *Tracer) AddExporter(e Exporter) {
	t.exporters = append(t.exporters, e)
}

// Enabled returns whether tracing is active.
func (t *Tracer) Enabled() bool {
	return t != nil && t.config.Enabled
}

// Start creates a new span.  If tracing is disabled, returns a nil span
// (all span methods are nil-safe).
func (t *Tracer) Start(ctx context.Context, name string, opts ...StartOption) (context.Context, *Span) {
	if !t.Enabled() {
		return ctx, nil
	}

	span := &Span{
		name:      name,
		kind:      KindInternal,
		startTime: time.Now(),
		tracer:    t,
	}

	for _, opt := range opts {
		opt(span)
	}

	return context.WithValue(ctx, contextKey{}, span), span
}

// StartOption configures a span at creation time.
type StartOption func(*Span)

// WithKind sets the span kind.
func WithKind(kind SpanKind) StartOption { return func(s *Span) { s.kind = kind } }

// WithAttributes sets initial attributes on the span.
func WithAttributes(attrs ...Attribute) StartOption {
	return func(s *Span) { s.attributes = append(s.attributes, attrs...) }
}

// FromContext retrieves the current span from the context.
func FromContext(ctx context.Context) *Span {
	span, _ := ctx.Value(contextKey{}).(*Span)
	return span
}

// record exports the completed span data.
func (t *Tracer) record(s *Span) {
	if len(t.exporters) == 0 {
		return
	}

	data := SpanData{
		Name:      s.name,
		Kind:      s.kind.String(),
		Status:    statusString(s.status),
		StatusMsg: s.statusMsg,
		StartTime: s.startTime,
		EndTime:   s.endTime,
		Duration:  s.endTime.Sub(s.startTime),
	}

	if len(s.attributes) > 0 {
		data.Attrs = make(map[string]any, len(s.attributes))
		for _, a := range s.attributes {
			data.Attrs[a.Key] = a.Value
		}
	}

	if len(s.events) > 0 {
		data.Events = make([]SpanEventData, len(s.events))
		for i, e := range s.events {
			data.Events[i] = SpanEventData{Name: e.Name, Time: e.Time}
			if len(e.Attributes) > 0 {
				data.Events[i].Attrs = make(map[string]any, len(e.Attributes))
				for _, a := range e.Attributes {
					data.Events[i].Attrs[a.Key] = a.Value
				}
			}
		}
	}

	for _, e := range t.exporters {
		e.Export(data)
	}
}

func statusString(s SpanStatus) string {
	switch s {
	case StatusOK:
		return "ok"
	case StatusError:
		return "error"
	default:
		return "unknown"
	}
}

// ---------------------------------------------------------------------------
// Exporter interface
// ---------------------------------------------------------------------------

// Exporter processes completed spans.
type Exporter interface {
	Export(span SpanData)
}

// logExporter writes spans as structured log entries.
type logExporter struct {
	service string
}

func (e *logExporter) Export(span SpanData) {
	slog.Info("span",
		"span.name", span.Name,
		"span.kind", span.Kind,
		"span.status", span.Status,
		"span.duration_ms", fmt.Sprintf("%.1f", span.Duration.Seconds()*1000),
		"service", e.service,
		"attributes", span.Attrs,
	)
}

// ---------------------------------------------------------------------------
// Convenience: trace agent operations
// ---------------------------------------------------------------------------

// TraceAgentIteration creates a span for a single agent ReAct loop iteration.
func TraceAgentIteration(ctx context.Context, tracer *Tracer, iteration int) (context.Context, *Span) {
	if !tracer.Enabled() {
		return ctx, nil
	}
	return tracer.Start(ctx, fmt.Sprintf("agent.iteration.%d", iteration),
		WithKind(KindInternal),
		WithAttributes(Int("iteration", iteration)),
	)
}

// TraceLLMCall creates a span for an LLM invocation.
func TraceLLMCall(ctx context.Context, tracer *Tracer, model string) (context.Context, *Span) {
	if !tracer.Enabled() {
		return ctx, nil
	}
	return tracer.Start(ctx, "llm.invoke",
		WithKind(KindClient),
		WithAttributes(String("llm.model", model)),
	)
}

// TraceToolCall creates a span for a tool execution.
func TraceToolCall(ctx context.Context, tracer *Tracer, toolName string) (context.Context, *Span) {
	if !tracer.Enabled() {
		return ctx, nil
	}
	return tracer.Start(ctx, "tool.execute",
		WithKind(KindInternal),
		WithAttributes(String("tool.name", toolName)),
	)
}
