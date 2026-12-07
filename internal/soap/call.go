package soap

import "context"

// Caller sends one SOAP call.
//
// endpoint is the service address. action is the SOAP action URI.
// request is the operation value. response is a pointer to the value
// that receives the reply.
//
// Generated operations pass the action and do not open a connection.
// This package does not implement the HTTP transport.
type Caller interface {
	Call(ctx context.Context, endpoint, action string, request, response any) error
}
