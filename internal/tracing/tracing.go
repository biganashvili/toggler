// Package tracing sets up OpenTelemetry tracing (PLAN O5). It is off unless
// OTEL_EXPORTER_OTLP_ENDPOINT is set; then spans go there over OTLP/HTTP.
package tracing

import (
	"context"
	"net/http"
	"strings"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// Tracing is the server's tracer, real or no-op.
type Tracing struct {
	provider trace.TracerProvider
	shutdown func(context.Context) error
}

// Off returns tracing that records nothing.
func Off() *Tracing {
	return &Tracing{provider: noop.NewTracerProvider(), shutdown: func(context.Context) error { return nil }}
}

// New sends spans to the OTLP/HTTP collector at endpoint, the base URL as
// in OTEL_EXPORTER_OTLP_ENDPOINT: spans go to <endpoint>/v1/traces. An empty
// endpoint means Off. The service is named "toggler" unless
// OTEL_SERVICE_NAME or OTEL_RESOURCE_ATTRIBUTES say otherwise; the exporter
// also honours the other standard OTEL_EXPORTER_OTLP_* variables, such as
// headers.
func New(ctx context.Context, endpoint, version string) (*Tracing, error) {
	if endpoint == "" {
		return Off(), nil
	}
	exporter, err := otlptracehttp.New(ctx,
		otlptracehttp.WithEndpointURL(strings.TrimRight(endpoint, "/")+"/v1/traces"))
	if err != nil {
		return nil, err
	}
	res, err := resource.New(ctx,
		resource.WithAttributes(attribute.String("service.name", "toggler"), attribute.String("service.version", version)),
		resource.WithFromEnv(), // OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES win
	)
	if err != nil {
		return nil, err
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter), sdktrace.WithResource(res))
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	return &Tracing{provider: tp, shutdown: tp.Shutdown}, nil
}

// Provider is the tracer provider, for instrumenting other parts.
func (t *Tracing) Provider() trace.TracerProvider { return t.provider }

// Shutdown sends the spans still buffered.
func (t *Tracing) Shutdown(ctx context.Context) error { return t.shutdown(ctx) }

// Handler traces every request to next as a server span, joining a trace
// the caller started (W3C traceparent). The span is named by the route
// pattern that served the request, such as "GET /sdk/v1/flags", never by
// the raw path, so flag keys and IDs don't each make a span name.
func (t *Tracing) Handler(next http.Handler) http.Handler {
	if isNoop(t.provider) {
		return next
	}
	withRoute := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if route := routeOf(r); route != "" {
			trace.SpanFromContext(r.Context()).SetAttributes(attribute.String("http.route", route))
		}
	})
	return otelhttp.NewHandler(withRoute, "http",
		otelhttp.WithTracerProvider(t.provider),
		otelhttp.WithPropagators(otel.GetTextMapPropagator()),
		// Called when the request starts, with no route yet, and again
		// when it ends, by then with the route the request matched.
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
			if route := routeOf(r); route != "" {
				return r.Method + " " + route
			}
			return r.Method
		}))
}

// routeOf is the path of the route pattern that served r, such as
// /sdk/v1/flags or /ofrep/v1/evaluate/flags/{key}, or "" before routing. Each
// ServeMux sets r.Pattern on the request it was given, so after the nested
// muxes it holds the innermost match.
func routeOf(r *http.Request) string {
	if _, path, ok := strings.Cut(r.Pattern, " "); ok {
		return path
	}
	return r.Pattern
}

func isNoop(p trace.TracerProvider) bool {
	_, off := p.(noop.TracerProvider)
	return off
}
