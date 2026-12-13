package telemetry

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// HTTPMiddleware records the request metrics otelhttp provides
// (http.server.duration, request and response sizes) and adds the chi route
// pattern as http.route. Without it, every request lands in one series per
// status code, so latency cannot be broken down by endpoint.
//
// The route is only known once chi has matched it, which happens inside
// next.ServeHTTP, so it is added to the labeler after the handler returns.
// otelhttp reads the labeler after that, when it records the measurement.
func HTTPMiddleware(next http.Handler) http.Handler {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		activeRequests.Add(ctx, 1)
		defer activeRequests.Add(ctx, -1)

		next.ServeHTTP(w, r)

		route := "unmatched"
		if rc := chi.RouteContext(ctx); rc != nil && rc.RoutePattern() != "" {
			route = rc.RoutePattern()
		}
		if l, ok := otelhttp.LabelerFromContext(ctx); ok {
			l.Add(attribute.String("http.route", route))
		}
		trace.SpanFromContext(ctx).SetName(r.Method + " " + route)
	})
	return otelhttp.NewHandler(inner, "http.server")
}
