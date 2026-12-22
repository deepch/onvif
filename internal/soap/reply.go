package soap

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
)

// DefaultMaxResponseBytes is the response body limit of a Transport whose
// MaxResponseBytes is zero or less. It equals MaxDocumentBytes, 4 MiB.
const DefaultMaxResponseBytes = MaxDocumentBytes

var (
	// ErrUnexpectedElement matches an *UnexpectedElementError: a reply
	// whose SOAP Body holds another element than the operation's output
	// element. Use errors.Is.
	ErrUnexpectedElement = errors.New("soap: unexpected response element")

	// ErrResponseTooLarge is returned when a response body is longer than
	// the response size limit. The body is not decoded. Use errors.Is.
	ErrResponseTooLarge = errors.New("soap: response body exceeds the size limit")
)

// UnexpectedElementError is a reply whose first SOAP Body element is not
// the output element of the operation. A SOAP fault is a FaultError, not
// this error.
//
// Only the local names are compared, because the decoder matches fields
// by local name and some cameras answer in another spelling of the
// service namespace. The operation name followed by "Response", the
// conventional spelling, is accepted as well. It differs from the WSDL
// output for one operation: the WSDL names the output of media2
// SetEQPreset SetEQPresetConfigurationResponse. Got keeps the namespace
// the camera sent.
type UnexpectedElementError struct {
	Operation string
	Expected  xml.Name
	Got       xml.Name
}

func (e *UnexpectedElementError) Error() string {
	if e == nil {
		return ErrUnexpectedElement.Error()
	}
	return fmt.Sprintf("soap: %s: response body element is %s, expected %s",
		e.Operation, formatName(e.Got), formatName(e.Expected))
}

// Is matches ErrUnexpectedElement.
func (e *UnexpectedElementError) Is(target error) bool {
	return target == ErrUnexpectedElement
}

func formatName(n xml.Name) string {
	if n.Space == "" {
		return n.Local
	}
	return "{" + n.Space + "}" + n.Local
}

// ResponseLimit returns limit, or DefaultMaxResponseBytes when limit is
// zero or less.
func ResponseLimit(limit int64) int64 {
	if limit <= 0 {
		return DefaultMaxResponseBytes
	}
	return limit
}

// ReadLimited reads all of r, at most limit bytes. A body of exactly
// limit bytes is accepted. A longer body returns an error that matches
// ErrResponseTooLarge. A limit of zero or less uses
// DefaultMaxResponseBytes; math.MaxInt64 reads the whole body.
func ReadLimited(r io.Reader, limit int64) ([]byte, error) {
	limit = ResponseLimit(limit)
	if limit == math.MaxInt64 {
		// limit+1 would overflow; no body can be longer anyway.
		return io.ReadAll(r)
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w (limit %d bytes)", ErrResponseTooLarge, limit)
	}
	return data, nil
}
