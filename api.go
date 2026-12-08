package onvif

import "github.com/deepch/onvif/internal/soap"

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

// DecodeIssue is one malformed field of a response. The call still
// succeeded; the field was left unset.
type DecodeIssue = soap.Issue

// AnyXML is xs:any content kept as XML.
type AnyXML = soap.Any

// At returns a caller that sends every call to endpoint as given.
func At(next Caller, endpoint string) Caller {
	return soap.At(next, endpoint)
}

// SameNamespace reports whether two spellings of a service namespace
// name the same service. It ignores case and a trailing slash and
// accepts the known aliases some cameras send, such as deviceIO for
// deviceio.
func SameNamespace(a, b string) bool {
	return soap.SameNamespace(a, b)
}
