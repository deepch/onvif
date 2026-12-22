package soap

import "context"

type responseBodyKey struct{}

// WithResponseBody returns a context that makes Transport.Call pass the
// raw response body to fn before the body is decoded. fn runs once per
// HTTP response that Call reads, also for a fault, an error status, or a
// reply with an unexpected body element. It does not run for a body over
// the size limit, which is not read in full. The slice must not be kept
// after fn returns.
//
// A function already in ctx still runs, after fn, so a caller's hook and
// one added further down the call stack both see the body.
func WithResponseBody(ctx context.Context, fn func(body []byte)) context.Context {
	if fn == nil {
		return ctx
	}
	if prev, ok := ctx.Value(responseBodyKey{}).(func([]byte)); ok && prev != nil {
		inner := fn
		fn = func(body []byte) {
			inner(body)
			prev(body)
		}
	}
	return context.WithValue(ctx, responseBodyKey{}, fn)
}

func responseBody(ctx context.Context, body []byte) {
	if fn, ok := ctx.Value(responseBodyKey{}).(func([]byte)); ok && fn != nil {
		fn(body)
	}
}
