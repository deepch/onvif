package onvif

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"

	"github.com/deepch/onvif/internal/soap"
)

// ErrMetadataGap reports a missing or out-of-order RTP packet.
var ErrMetadataGap = errors.New("onvif: metadata sequence gap")

// MetadataAssembler reassembles ordered ONVIF RTP payloads for one SSRC.
// Start with the zero value and use a single reader. Pass the RTP payload
// after removing headers, extensions and padding. XML and gzip documents
// are capped at 4 MiB both before and after decompression.
type MetadataAssembler struct {
	data    []byte
	next    uint16
	started bool
	discard bool
}

// Push returns a parsed document at a marker, or nil while accumulating.
// After loss, the rest of the damaged document is discarded through its marker.
func (a *MetadataAssembler) Push(sequence uint16, marker bool, payload []byte) (*Metadata, error) {
	gap := a.started && sequence != a.next
	a.started = true
	a.next = sequence + 1
	if gap || a.discard {
		a.data = nil
		a.discard = !marker
		if gap {
			return nil, ErrMetadataGap
		}
		return nil, nil
	}
	if len(payload) > soap.MaxDocumentBytes-len(a.data) {
		a.data = nil
		a.discard = !marker
		return nil, soap.ErrDocumentTooLarge
	}
	a.data = append(a.data, payload...)
	if !marker {
		return nil, nil
	}
	raw := a.data
	a.data = nil
	if bytes.HasPrefix(raw, []byte{0x1f, 0x8b}) {
		reader, e := gzip.NewReader(bytes.NewReader(raw))
		if e != nil {
			return nil, e
		}
		defer reader.Close()
		raw, e = io.ReadAll(io.LimitReader(reader, soap.MaxDocumentBytes+1))
		if e != nil {
			return nil, e
		}
	}
	m, e := ParseMetadata(raw)
	if e != nil {
		return nil, e
	}
	return &m, nil
}
