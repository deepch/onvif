package onvif

import (
	"context"
	"encoding/xml"

	"github.com/deepch/onvif/internal/soap"
)

// Operation describes one generated WSDL operation: the service that
// hosts it, its SOAP action, and its body element. Generated functions
// pass it to a Caller.
type Operation = soap.Operation

// Caller sends one SOAP call. Session implements it, and every generated
// function in svc takes one.
type Caller = soap.Caller

// Fault is a SOAP fault from the camera, SOAP 1.2 or SOAP 1.1. Use
// errors.As to read the code, subcodes, reason, and detail of a call
// error. errors.Is matches ErrActionNotSupported and ErrNotAuthorized.
type Fault = soap.FaultError

// HTTPStatusError is an HTTP status of 400 or higher whose body is not a
// SOAP fault. errors.Is matches ErrNotAuthorized for HTTP 401.
type HTTPStatusError = soap.StatusError

// UnexpectedResponseError is a reply whose first SOAP Body element is not
// the operation's WSDL output element. Operation is the operation name,
// Expected the output element, and Got the element the camera sent. Only
// local names are compared. errors.Is matches ErrUnexpectedResponse.
type UnexpectedResponseError = soap.UnexpectedElementError

// DecodeIssue is one malformed field of a response. The call still
// succeeded; the field was left unset.
type DecodeIssue = soap.Issue

// AnyXML is xs:any content kept as XML.
type AnyXML = soap.Any

// At returns a caller that sends every call to endpoint as given.
func At(next Caller, endpoint string) Caller {
	return soap.At(next, endpoint)
}

// Unchecked returns a caller that decodes every reply whatever element
// its SOAP Body holds, like WithoutResponseCheck but for the calls made
// through it only. Use it for one operation a camera answers with a
// misnamed element:
//
//	resp, err := media.GetOSDs(ctx, onvif.Unchecked(session), req)
func Unchecked(next Caller) Caller {
	return soap.With(next, func(op *Operation) { op.Output = xml.Name{} })
}

// SameNamespace reports whether two spellings of a service namespace
// name the same service. It ignores case and a trailing slash and
// accepts the known aliases some cameras send, such as deviceIO for
// deviceio.
func SameNamespace(a, b string) bool {
	return soap.SameNamespace(a, b)
}

// WithResponseBody returns a context that passes the raw body of each
// SOAP response a call made with it reads to fn, before the body is
// decoded. Use it to log or keep what the camera sent without wrapping
// the HTTP transport.
//
// fn runs once per response the call decodes: also for a SOAP fault, an
// HTTP error status, and a reply with an unexpected body element. When
// the authentication ladder retries, fn sees the final response only. fn
// does not run for a body over the size limit, with or without
// authentication. The slice is only valid until fn returns, and fn must
// not change it: the call decodes the same bytes afterwards. Copy it to
// keep it. fn runs on the calling goroutine; calls that share ctx from
// several goroutines run fn concurrently. ctx must not be nil.
//
// A context may carry more than one function. Each runs, the innermost
// first, so a hook set by the caller still runs inside calls, such as
// Subscription.Pull, that add their own.
func WithResponseBody(ctx context.Context, fn func(body []byte)) context.Context {
	return soap.WithResponseBody(ctx, fn)
}
