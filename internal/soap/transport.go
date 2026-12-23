package soap

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
)

// Transport posts one SOAP 1.2 call and decodes the reply with Decode.
//
// The action is sent in the Content-Type action parameter. A call with no
// endpoint is resolved with Resolve. Nil HTTP uses http.DefaultClient,
// which verifies TLS certificates.
type Transport struct {
	HTTP *http.Client

	// Resolve fills Endpoint, and Alias when the camera spells the service
	// namespace another way, for a call that names no endpoint.
	Resolve func(op Operation) (Operation, error)

	// Send posts one request. Nil posts it with HTTP and no WS-Security
	// header.
	Send func(ctx context.Context, req *Request) (*http.Response, error)

	// MaxResponseBytes caps the response body Call reads. A longer body
	// fails the call with ErrResponseTooLarge, or with a StatusError when
	// the HTTP status is 400 or higher. Zero or less uses
	// DefaultMaxResponseBytes.
	MaxResponseBytes int64

	// SkipElementCheck decodes a reply whatever its body element is. By
	// default a reply whose body element is not Operation.Output fails
	// with an *UnexpectedElementError.
	SkipElementCheck bool
}

// Request is one call ready to post.
type Request struct {
	// URL is the address the request is posted to.
	URL *url.URL

	// ContentType is the SOAP 1.2 media type with the action parameter.
	ContentType string

	// Operation is the call being sent, after routing.
	Operation Operation

	envelope envelope
}

// Body returns the request document. security, when not empty, is a
// complete WS-Security header block placed first in the SOAP header.
func (r *Request) Body(security string) []byte {
	return r.envelope.build(security)
}

// HTTP returns a POST request for the document Body(security) returns.
func (r *Request) HTTP(ctx context.Context, security string) (*http.Request, error) {
	body := r.Body(security)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	// NewRequest parses the string form again; keep the exact URL.
	req.URL = cloneURL(r.URL)
	req.Host = ""
	req.Header.Set("Content-Type", r.ContentType)
	return req, nil
}

func cloneURL(u *url.URL) *url.URL {
	c := *u
	if u.User != nil {
		user := *u.User
		c.User = &user
	}
	return &c
}

// Call implements Caller. It POSTs a SOAP 1.2 envelope. A SOAP fault,
// or an HTTP status of 400 or higher, returns an error. A reply whose
// body element is not op.Output returns an *UnexpectedElementError,
// unless SkipElementCheck is set or op.Output is empty. The response
// body is decoded with Decode.
func (t *Transport) Call(ctx context.Context, op Operation, request, response any) error {
	if t == nil {
		return errors.New("soap: nil transport")
	}
	if ctx == nil {
		return errors.New("soap: nil context")
	}
	if response == nil {
		return errors.New("soap: response is nil")
	}
	if rv := reflect.ValueOf(response); rv.Kind() != reflect.Pointer || rv.IsNil() {
		return errors.New("soap: response must be a non-nil pointer")
	}
	if op.Endpoint == "" {
		if t.Resolve == nil {
			return errors.New("soap: endpoint is required")
		}
		resolved, err := t.Resolve(op)
		if err != nil {
			return err
		}
		op = resolved
	}
	if op.Endpoint == "" {
		return errors.New("soap: endpoint is required")
	}
	u, err := ParseEndpoint(op.Endpoint)
	if err != nil {
		return err
	}
	env, err := encodeEnvelope(op, op.Endpoint, request)
	if err != nil {
		return err
	}
	req := &Request{
		URL:         u,
		ContentType: contentType(op.Action),
		Operation:   op,
		envelope:    env,
	}
	resp, err := t.send(ctx, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := ReadLimited(resp.Body, t.MaxResponseBytes)
	if err != nil {
		if errors.Is(err, ErrResponseTooLarge) && resp.StatusCode >= 400 {
			return &StatusError{StatusCode: resp.StatusCode}
		}
		return err
	}
	responseBody(ctx, data)
	var expect *expectation
	if !t.SkipElementCheck && op.Output.Local != "" {
		expect = &expectation{operation: op.Name, name: op.Output}
	}
	return decodeResponse(resp.StatusCode, resp.Header.Get("Content-Type"), data, response, expect)
}

// expectation is the reply body element one call accepts.
type expectation struct {
	operation string
	name      xml.Name
}

// accepts reports whether got is the expected reply element. Only local
// names are compared. The operation name plus "Response", the
// conventional spelling, is accepted as well. For every generated
// operation but one it equals the WSDL output; the WSDL names the output
// of media2 SetEQPreset SetEQPresetConfigurationResponse, and
// SetEQPresetResponse is accepted too.
func (e *expectation) accepts(got xml.Name) bool {
	return got.Local == e.name.Local || (e.operation != "" && got.Local == e.operation+"Response")
}

func (t *Transport) send(ctx context.Context, req *Request) (*http.Response, error) {
	if t.Send != nil {
		resp, err := t.Send(ctx, req)
		if err != nil {
			return nil, err
		}
		if resp == nil || resp.Body == nil {
			return nil, errors.New("soap: sender returned no response")
		}
		return resp, nil
	}
	hreq, err := req.HTTP(ctx, "")
	if err != nil {
		return nil, err
	}
	client := t.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	return client.Do(hreq)
}

// ParseEndpoint parses a service address for posting.
//
// The path is sent as the device wrote it: an escape such as %2F stays
// %2F. A percent sign that does not start an escape, or that starts an
// escape of a control character, is a literal percent and is sent as
// %25, so a device that decodes the path once sees the percent it wrote.
// Pull-point addresses such as PullSubManager_2026-12-08%14:43:55 carry
// such a percent.
func ParseEndpoint(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	scheme := strings.Index(raw, "://")
	if scheme > 0 && strings.Contains(raw, "%") {
		rest := raw[scheme+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			raw = raw[:scheme+3+slash] + literalPercent(rest[slash:])
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("soap: endpoint: %w", err)
	}
	if !u.IsAbs() || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("soap: endpoint %q is not an absolute http or https URL", raw)
	}
	return u, nil
}

func literalPercent(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '%' {
			b.WriteByte(c)
			continue
		}
		if i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			v := unhex(s[i+1])<<4 | unhex(s[i+2])
			if v >= 0x20 && v != 0x7f {
				b.WriteString(s[i : i+3])
				i += 2
				continue
			}
		}
		b.WriteString("%25")
	}
	return b.String()
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func unhex(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}

// contentType is the SOAP 1.2 HTTP binding. The action parameter is
// the SOAP action URI, omitted when there is none.
func contentType(action string) string {
	if action == "" {
		return "application/soap+xml; charset=utf-8"
	}
	var b strings.Builder
	b.WriteString(`application/soap+xml; charset=utf-8; action="`)
	for _, r := range action {
		if r == '\\' || r == '"' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}

// DecodeResponse decodes one HTTP response body the way Call does, but
// without the body element check. contentType is the response
// Content-Type, used for its charset.
func DecodeResponse(status int, contentType string, data []byte, response any) error {
	return decodeResponse(status, contentType, data, response, nil)
}

func decodeResponse(status int, contentType string, data []byte, response any, expect *expectation) error {
	fail := func(err error) error {
		if status >= 400 {
			return &StatusError{StatusCode: status}
		}
		return err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return fail(errors.New("soap: empty response"))
	}
	data = toUTF8(data, contentType)
	body, err := locateBody(data)
	if err != nil {
		return fail(err)
	}
	if body.start.Name.Local == "Fault" {
		fault, ferr := parseFault(body.raw)
		if ferr != nil {
			return fail(ferr)
		}
		fault.Status = status
		return fault
	}
	if status >= 400 {
		return &StatusError{StatusCode: status}
	}
	if expect != nil && !expect.accepts(body.start.Name) {
		return &UnexpectedElementError{
			Operation: expect.operation,
			Expected:  expect.name,
			Got:       body.start.Name,
		}
	}
	return decodeScoped(body.raw, response, body.scope)
}

// decodeScoped is Decode with the namespace declarations in force at the
// root, so xs:any content copied from it stays self-contained.
func decodeScoped(data []byte, dst any, scope nsScope) error {
	rv := reflect.ValueOf(dst)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("soap: destination must be a non-nil pointer to a struct")
	}
	elem := rv.Elem()
	if findIssues(elem) == nil {
		return fmt.Errorf("soap: destination must embed soap.Issues")
	}
	tmp := reflect.New(elem.Type())
	return decodeDocument(data, elem, tmp, scope, findIssues(tmp.Elem()))
}

// DecodeValue reads a generated schema type without requiring an embedded issue list.
func DecodeValue(data []byte, dst any) ([]Issue, error) {
	if len(data) > MaxDocumentBytes {
		return nil, ErrDocumentTooLarge
	}
	rv := reflect.ValueOf(dst)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return nil, fmt.Errorf("soap: expected struct pointer")
	}
	elem := rv.Elem()
	var sink Issues
	err := decodeDocument(data, elem, reflect.New(elem.Type()), nil, &sink)
	return sink.DecodeIssues(), err
}
func decodeDocument(data []byte, elem, tmp reflect.Value, scope nsScope, sink *Issues) error {
	d := &decoder{dec: newXMLDecoder(data), data: data, sink: sink}
	rootDone := false
	for {
		tok, err := d.dec.Token()
		if err == io.EOF {
			if !rootDone {
				return fmt.Errorf("soap: XML has no element")
			}
			break
		}
		if err != nil {
			return err
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if err := d.enter(); err != nil {
			return err
		}
		if rootDone {
			return fmt.Errorf("soap: extra element after the document root")
		}
		if err := d.decodeStruct(start, tmp.Elem(), start.Name.Local, scope.push(start.Attr)); err != nil {
			return err
		}
		rootDone = true
	}
	elem.Set(tmp.Elem())
	return nil
}

type bodyChild struct {
	start xml.StartElement
	raw   []byte
	scope nsScope
}

// locateBody finds the first child of the one SOAP Body under the
// Envelope. A document with no Envelope, no Body, an empty Body, or more
// than one Body is an error. The whole document must be well-formed.
func locateBody(data []byte) (bodyChild, error) {
	dec := newXMLDecoder(data)
	var (
		out      bodyChild
		found    bool
		bodies   int
		depth    int
		envScope nsScope
		inBody   bool
	)
	for {
		off := int(dec.InputOffset())
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return bodyChild{}, fmt.Errorf("soap: response: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch {
			case depth == 1:
				if t.Name.Local != "Envelope" {
					return bodyChild{}, errors.New("soap: response has no SOAP envelope")
				}
				envScope = nsScope(nil).push(t.Attr)
			case depth == 2 && t.Name.Local == "Body":
				bodies++
				if bodies > 1 {
					return bodyChild{}, errors.New("soap: response has more than one SOAP body")
				}
				inBody = true
				envScope = envScope.push(t.Attr)
			case depth == 3 && inBody && !found:
				if err := dec.Skip(); err != nil {
					return bodyChild{}, fmt.Errorf("soap: response: %w", err)
				}
				depth--
				out = bodyChild{
					start: t.Copy(),
					raw:   data[off:dec.InputOffset()],
					scope: envScope,
				}
				found = true
			}
		case xml.EndElement:
			if depth == 2 && inBody {
				inBody = false
			}
			depth--
		}
	}
	if depth != 0 {
		return bodyChild{}, errors.New("soap: response is not well-formed")
	}
	if bodies == 0 {
		return bodyChild{}, errors.New("soap: response has no SOAP body")
	}
	if !found {
		return bodyChild{}, errors.New("soap: response has an empty body")
	}
	return out, nil
}

var _ Caller = (*Transport)(nil)
