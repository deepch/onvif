package soap

import "context"

// Caller sends one SOAP call.
//
// endpoint is the service address. action is the SOAP action URI.
// request is the operation value. response is a pointer to the value
// that receives the reply.
//
// Generated operations pass the action and an empty endpoint.
// Transport posts the call. The session routes an empty endpoint
// to the service URL bound for that action.
type Caller interface {
	Call(ctx context.Context, endpoint, action string, request, response any) error
}
