package rtc

import (
	"bytes"
	"compress/gzip"
	"io"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/internal/soap"
	"github.com/pion/webrtc/v4"
)

// One reader per ordered data channel. gzip reads each byte once, even
// when a peer sends many tiny fragments. Keep the next header on recovery.
type fragments struct {
	closed   <-chan struct{}
	messages <-chan webrtc.DataChannelMessage
	current  bytes.Reader
	pending  []byte
	size     int
}

func (f *fragments) Read(p []byte) (int, error) {
	if f.current.Len() == 0 {
		m, ok := f.next()
		if !ok {
			return 0, io.ErrUnexpectedEOF
		}
		if m.IsString || len(m.Data) == 0 {
			return 0, errProtocol
		}
		if bytes.HasPrefix(m.Data, []byte{31, 139, 8}) {
			f.pending = m.Data
			return 0, io.ErrUnexpectedEOF
		}
		if len(m.Data) > soap.MaxDocumentBytes-f.size {
			return 0, soap.ErrDocumentTooLarge
		}
		f.size += len(m.Data)
		f.current.Reset(m.Data)
	}
	return f.current.Read(p)
}

func (f *fragments) ReadByte() (byte, error) {
	if f.current.Len() > 0 {
		return f.current.ReadByte()
	}
	var b [1]byte
	_, err := f.Read(b[:])
	return b[0], err
}

func (f *fragments) decode(data []byte) (onvif.Metadata, error) {
	if len(data) > soap.MaxDocumentBytes {
		return onvif.Metadata{}, soap.ErrDocumentTooLarge
	}
	f.current.Reset(data)
	f.size = len(data)
	r, err := gzip.NewReader(f)
	if err != nil {
		return onvif.Metadata{}, err
	}
	defer r.Close()
	r.Multistream(false)
	xml, err := io.ReadAll(io.LimitReader(r, soap.MaxDocumentBytes+1))
	if err != nil {
		return onvif.Metadata{}, err
	}
	if f.current.Len() != 0 {
		return onvif.Metadata{}, errProtocol
	}
	return onvif.ParseMetadata(xml)
}

func (f *fragments) run(report func(onvif.Metadata, error)) {
	for {
		data := f.pending
		f.pending = nil
		if data == nil {
			m, ok := f.next()
			if !ok {
				return
			}
			if m.IsString || len(m.Data) == 0 || m.Data[0] != 31 {
				report(onvif.Metadata{}, errProtocol)
				continue
			}
			data = m.Data
		}
		doc, err := f.decode(data)
		f.current.Reset(nil)
		report(doc, err)
	}
}

func (f *fragments) next() (webrtc.DataChannelMessage, bool) {
	select {
	case <-f.closed:
		return webrtc.DataChannelMessage{}, false
	case m, ok := <-f.messages:
		return m, ok
	}
}
