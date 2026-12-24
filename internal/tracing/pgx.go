package tracing

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// QueryTracer returns a pgx tracer that records each query as a child span
// of the request that made it, or nil when tracing is off. Queries outside
// any trace, such as the periodic version check and usage writes, make no
// spans: they'd each be a trace of their own, every few seconds.
func (t *Tracing) QueryTracer() pgx.QueryTracer {
	if t.provider == nil || isNoop(t.provider) {
		return nil
	}
	return &queryTracer{tracer: t.provider.Tracer("github.com/biganashvili/toggler/postgres")}
}

type queryTracer struct{ tracer trace.Tracer }

func (q *queryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if !trace.SpanFromContext(ctx).SpanContext().IsValid() {
		return ctx
	}
	// The statement has placeholders, never values, so it is safe to record.
	ctx, span := q.tracer.Start(ctx, "postgres "+verb(data.SQL), trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("db.system.name", "postgresql"), attribute.String("db.query.text", data.SQL)))
	return context.WithValue(ctx, querySpanKey{}, span)
}

// querySpanKey holds the span TraceQueryStart started, so TraceQueryEnd
// never ends the request's own span when the query made none.
type querySpanKey struct{}

func (q *queryTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	span, ok := ctx.Value(querySpanKey{}).(trace.Span)
	if !ok {
		return
	}
	if data.Err != nil {
		span.RecordError(data.Err)
		span.SetStatus(codes.Error, data.Err.Error())
	}
	span.End()
}

// verb is the statement's first word, such as SELECT or UPDATE.
func verb(sql string) string {
	f := strings.Fields(sql)
	if len(f) == 0 {
		return "query"
	}
	return strings.ToUpper(f[0])
}
