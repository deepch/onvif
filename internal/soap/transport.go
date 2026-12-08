package soap

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Transport posts one SOAP 1.2 call and decodes the reply with Decode.
//
// The action is sent in the Content-Type action parameter. An empty
// endpoint is resolved with Resolve. Nil HTTP uses http.DefaultClient,
// which verifies TLS certificates.
type Transport struct {
	HTTP *http.Client

	// Resolve returns the service URL when Call is given an empty endpoint.
	// Generated operations pass an empty endpoint.
	Resolve func(action string) (string, error)
}

// StatusError is an HTTP response whose status is 400 or higher
// and whose body is not a SOAP fault.
type StatusError struct {
	StatusCode int
}

func (e *StatusError) Error() string {
	if e == nil {
		return "soap: HTTP error"
	}
	return fmt.Sprintf("soap: HTTP %d", e.StatusCode)
}

// FaultError is a SOAP fault. Status is the HTTP status, which may be 200.
// Detail is the inner XML of the SOAP Detail element, or empty when the
// fault has none. PullMessagesFault puts MaxTimeout and MaxMessageLimit there.
type FaultError struct {
	Status   int
	Code     string
	Subcodes []string
	Reason   string
	Detail   string
}

func (e *FaultError) Error() string {
	if e == nil {
		return "soap: fault"
	}
	var b strings.Builder
	b.WriteString("soap: fault")
	if e.Status != 0 {
		fmt.Fprintf(&b, " HTTP %d", e.Status)
	}
	if e.Code != "" {
		b.WriteByte(' ')
		b.WriteString(e.Code)
	}
	for _, sub := range e.Subcodes {
		b.WriteByte(' ')
		b.WriteString(sub)
	}
	if e.Reason != "" {
		b.WriteString(": ")
		b.WriteString(e.Reason)
	}
	return b.String()
}

// NotAuthorized reports the ONVIF NotAuthorized fault code.
func (e *FaultError) NotAuthorized() bool {
	if e == nil {
		return false
	}
	if xmlLocal(e.Code) == "NotAuthorized" {
		return true
	}
	for _, sub := range e.Subcodes {
		if xmlLocal(sub) == "NotAuthorized" {
			return true
		}
	}
	return false
}

func xmlLocal(qname string) string {
	qname = strings.TrimSpace(qname)
	if i := strings.LastIndex(qname, ":"); i >= 0 {
		return qname[i+1:]
	}
	return qname
}

// Call implements Caller. It POSTs a SOAP 1.2 envelope. A SOAP fault,
// or an HTTP status of 400 or higher, returns an error. The response
// body is decoded with Decode.
func (t *Transport) Call(ctx context.Context, endpoint, action string, request, response any) error {
	if t == nil {
		return errors.New("soap: nil transport")
	}
	if ctx == nil {
		return errors.New("soap: nil context")
	}
	if action == "" {
		return errors.New("soap: SOAP action is required")
	}
	if response == nil {
		return errors.New("soap: response is nil")
	}
	if endpoint == "" {
		if t.Resolve == nil {
			return errors.New("soap: endpoint is required")
		}
		resolved, err := t.Resolve(action)
		if err != nil {
			return err
		}
		endpoint = resolved
	}
	if endpoint == "" {
		return errors.New("soap: endpoint is required")
	}
	payload, err := encodeEnvelope(action, request)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType(action))
	client := t.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := readLimited(resp.Body)
	if err != nil {
		if errors.Is(err, ErrDocumentTooLarge) && resp.StatusCode >= 400 {
			return &StatusError{StatusCode: resp.StatusCode}
		}
		return err
	}
	responseBody(ctx, data)
	return decodeResponse(resp.StatusCode, data, response)
}

// contentType is the SOAP 1.2 HTTP binding. The action parameter is
// the SOAP action URI.
func contentType(action string) string {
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

func readLimited(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, int64(MaxDocumentBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxDocumentBytes {
		return nil, ErrDocumentTooLarge
	}
	return data, nil
}

func decodeResponse(status int, data []byte, response any) error {
	if len(bytes.TrimSpace(data)) == 0 {
		if status >= 400 {
			return &StatusError{StatusCode: status}
		}
		return errors.New("soap: empty response")
	}
	inner, err := bodyInner(data)
	if err != nil {
		if status >= 400 {
			return &StatusError{StatusCode: status}
		}
		return err
	}
	if len(bytes.TrimSpace(inner)) == 0 {
		if status >= 400 {
			return &StatusError{StatusCode: status}
		}
		return errors.New("soap: response has an empty body")
	}
	local, err := rootLocal(inner)
	if err != nil {
		if status >= 400 {
			return &StatusError{StatusCode: status}
		}
		return err
	}
	if local == "Fault" {
		fault, ferr := parseFault(inner)
		if ferr != nil {
			if status >= 400 {
				return &StatusError{StatusCode: status}
			}
			return ferr
		}
		fault.Status = status
		return fault
	}
	if status >= 400 {
		return &StatusError{StatusCode: status}
	}
	return Decode(inner, response)
}

func bodyInner(data []byte) ([]byte, error) {
	var env struct {
		Body *struct {
			Inner []byte `xml:",innerxml"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("soap: response: %w", err)
	}
	if env.Body == nil {
		return nil, errors.New("soap: response has no SOAP body")
	}
	return env.Body.Inner, nil
}

func rootLocal(data []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				return "", errors.New("soap: response body is empty")
			}
			return "", err
		}
		start, ok := tok.(xml.StartElement)
		if ok {
			return start.Name.Local, nil
		}
	}
}

type faultSub struct {
	Value   string    `xml:"Value"`
	Subcode *faultSub `xml:"Subcode"`
}

func parseFault(data []byte) (*FaultError, error) {
	var raw struct {
		Code struct {
			Value   string    `xml:"Value"`
			Subcode *faultSub `xml:"Subcode"`
		} `xml:"Code"`
		Reason struct {
			Text string `xml:"Text"`
		} `xml:"Reason"`
		Detail struct {
			Inner []byte `xml:",innerxml"`
		} `xml:"Detail"`
	}
	if err := xml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("soap: fault: %w", err)
	}
	return &FaultError{
		Code:     strings.TrimSpace(raw.Code.Value),
		Subcodes: faultSubcodes(raw.Code.Subcode),
		Reason:   strings.TrimSpace(raw.Reason.Text),
		Detail:   strings.TrimSpace(string(raw.Detail.Inner)),
	}, nil
}

func faultSubcodes(s *faultSub) []string {
	var out []string
	for s != nil {
		if text := strings.TrimSpace(s.Value); text != "" {
			out = append(out, text)
		}
		s = s.Subcode
	}
	return out
}

var _ Caller = (*Transport)(nil)
