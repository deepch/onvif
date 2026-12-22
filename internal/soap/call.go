package soap

import (
	"context"
	"encoding/xml"
	"strings"
)

// Operation describes one WSDL operation as the generator read it.
//
// Service is the namespace of the ONVIF service that hosts the operation.
// It is the routing key: a caller looks up the address the camera
// advertised for that service. It is usually the WSDL target namespace,
// but an operation whose input element belongs to another service, such
// as the two DeviceIO operations whose elements are in the device
// namespace, names that other service.
//
// Input is the SOAP body element, taken from the WSDL input message. It
// is never derived from Action.
//
// Action is the SOAP action from the WSDL binding. It is sent as given in
// the Content-Type action parameter and in the WS-Addressing Action header
// when one is written.
//
// Output is the SOAP body element of the reply, taken from the WSDL
// output message. When it is set, a reply whose body element has another
// local name fails with an *UnexpectedElementError instead of decoding
// into an empty value. An empty Output is not checked.
//
// Endpoint, when set, is the address the call is posted to. It is sent as
// given and is not rerouted. An empty Endpoint is routed by Service.
//
// Alias is the spelling the camera uses for Service, when it differs from
// the WSDL spelling. The encoder writes Alias wherever the WSDL namespace
// Service would appear, so the camera reads the namespace it advertised.
//
// Header holds the SOAP header blocks of this call.
type Operation struct {
	Service  string
	Name     string
	Action   string
	Input    xml.Name
	Output   xml.Name
	Endpoint string
	Alias    string
	Header   Header
}

// Header is the SOAP header of one call. The WS-Security header is added
// by the sender, because the authentication mode is chosen per attempt.
type Header struct {
	// Addressing writes WS-Addressing 1.0 Action and To blocks and the
	// reference parameters of the endpoint reference. Nil writes none.
	Addressing *Addressing

	// Blocks are extra header blocks. Each is one or more complete XML
	// elements that declare every prefix they use.
	Blocks []Any
}

// Addressing is the WS-Addressing 1.0 header of one call.
type Addressing struct {
	// Action is the wsa:Action value. Empty uses Operation.Action.
	Action string

	// To is the wsa:To value. Empty uses the address the call is posted to.
	To string

	// ReferenceParameters are the children of the endpoint reference's
	// ReferenceParameters element, as the device returned them. Each top
	// level element is sent as its own header block, marked with
	// wsa:IsReferenceParameter.
	ReferenceParameters Any
}

// Caller sends one SOAP call.
//
// op describes the operation. request is the operation value. response
// is a pointer to the value that receives the reply.
type Caller interface {
	Call(ctx context.Context, op Operation, request, response any) error
}

// At returns a caller that posts every call to endpoint. The endpoint is
// sent as given. A call that already names an endpoint keeps it.
func At(next Caller, endpoint string) Caller {
	return With(next, func(op *Operation) {
		if op.Endpoint == "" {
			op.Endpoint = endpoint
		}
	})
}

// With returns a caller that lets edit change each operation before next
// sends it.
func With(next Caller, edit func(*Operation)) Caller {
	return editCaller{next: next, edit: edit}
}

type editCaller struct {
	next Caller
	edit func(*Operation)
}

func (c editCaller) Call(ctx context.Context, op Operation, request, response any) error {
	if c.edit != nil {
		c.edit(&op)
	}
	return c.next.Call(ctx, op, request, response)
}

// SameNamespace reports whether a camera's spelling of a namespace names
// the same service as the WSDL spelling. The comparison ignores case and
// one trailing slash, and it accepts the known aliases below.
func SameNamespace(camera, wsdl string) bool {
	a := canonicalNamespace(camera)
	b := canonicalNamespace(wsdl)
	return a != "" && a == b
}

// namespaceAliases maps a lower-case namespace spelling some cameras use
// to the lower-case WSDL spelling.
var namespaceAliases = map[string]string{
	"http://www.onvif.org/ver10/device/io/wsdl": "http://www.onvif.org/ver10/deviceio/wsdl",
	"http://www.onvif.org/ver10/event/wsdl":     "http://www.onvif.org/ver10/events/wsdl",
}

func canonicalNamespace(ns string) string {
	ns = strings.ToLower(strings.TrimSpace(ns))
	ns = strings.TrimSuffix(ns, "/")
	if ns == "" {
		return ""
	}
	if alias, ok := namespaceAliases[ns]; ok {
		return alias
	}
	return ns
}
