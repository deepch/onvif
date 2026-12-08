package soap

import "context"

type responseBodyKey struct{}

// WithResponseBody returns a context that makes Transport.Call pass the
// raw response body to fn before the body is decoded. fn runs once per
// HTTP response, also for a fault or an error status. The slice must not
// be kept after fn returns.
func WithResponseBody(ctx context.Context, fn func(body []byte)) context.Context {
	return context.WithValue(ctx, responseBodyKey{}, fn)
}

func responseBody(ctx context.Context, body []byte) {
	if fn, ok := ctx.Value(responseBodyKey{}).(func([]byte)); ok && fn != nil {
		fn(body)
	}
}
