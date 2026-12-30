package playback

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/deepch/onvif"
	"github.com/pion/rtp"
)

// Timing is the ONVIF 0xABAC extension on the first packet of an access unit.
type Timing struct {
	UTC                                 time.Time
	Clean, End, Discontinuity, Terminal bool
	CSeq                                byte
}

// Extension resolves the NTP era nearest reference, normally the requested
// recording time. A packet without the replay extension returns nil, nil.
func Extension(p *rtp.Packet, reference time.Time) (*Timing, error) {
	if !p.Extension || p.ExtensionProfile != 0xabac {
		return nil, nil
	}
	b := p.GetExtension(0)
	if len(b) < 12 || b[8]&15 != 0 || reference.IsZero() {
		return nil, errors.New("playback: invalid replay header or reference")
	}
	const epoch = 2208988800
	ref := reference.Unix() + epoch
	seconds := int64(binary.BigEndian.Uint32(b))
	seconds += ((ref - seconds + (1 << 31)) >> 32) << 32
	nanos := int64(uint64(binary.BigEndian.Uint32(b[4:])) * 1e9 >> 32)
	return &Timing{UTC: time.Unix(seconds-epoch, nanos).UTC(), Clean: b[8]&128 != 0, End: b[8]&64 != 0, Discontinuity: b[8]&32 != 0, Terminal: b[8]&16 != 0, CSeq: b[9]}, nil
}

// Frame contains either an RTSP response, an RTP packet or an unassigned
// interleaved channel (such as RTCP). Codec comes from the caller's SDP map.
type Frame struct {
	Status   int
	Headers  textproto.MIMEHeader
	Body     []byte
	Channel  byte
	Codec    string
	Packet   *rtp.Packet
	Timing   *Timing
	Metadata *onvif.Metadata
}

// Reader is single-consumer. Map each negotiated RTP channel to the encoding
// name from SDP, without clock rate. Leave RTCP channels unmapped.
type Reader struct {
	r         *bufio.Reader
	tracks    map[byte]string
	reference time.Time
	metadata  map[byte]*assembly
}
type assembly struct {
	ssrc    uint32
	decoder onvif.MetadataAssembler
}

func NewReader(r io.Reader, tracks map[byte]string, reference time.Time) *Reader {
	return &Reader{bufio.NewReader(r), tracks, reference, make(map[byte]*assembly)}
}

// Next reads one message. Treat framing errors as terminal.
func (r *Reader) Next() (Frame, error) {
	var f Frame
	lead, e := r.r.Peek(1)
	if e != nil {
		return f, e
	}
	if lead[0] != '$' {
		return response(r.r)
	}
	var head [4]byte
	if _, e = io.ReadFull(r.r, head[:]); e != nil {
		return f, e
	}
	f.Channel = head[1]
	f.Body = make([]byte, binary.BigEndian.Uint16(head[2:]))
	if _, e = io.ReadFull(r.r, f.Body); e != nil {
		return f, e
	}
	f.Codec = r.tracks[f.Channel]
	if f.Codec == "" {
		return f, nil
	}
	p := new(rtp.Packet)
	if e = p.Unmarshal(f.Body); e != nil {
		return f, e
	}
	if p.Version != 2 {
		return f, errors.New("playback: invalid RTP version")
	}
	f.Packet = p
	f.Timing, e = Extension(p, r.reference)
	if e != nil {
		return f, e
	}
	switch strings.ToLower(f.Codec) {
	case "vnd.onvif.metadata", "vnd.onvif.metadata+gzip":
		a := r.metadata[f.Channel]
		if a == nil || a.ssrc != p.SSRC || f.Timing != nil && f.Timing.Discontinuity {
			a = &assembly{ssrc: p.SSRC}
			r.metadata[f.Channel] = a
		}
		f.Metadata, e = a.decoder.Push(p.SequenceNumber, p.Marker, p.Payload)
	}
	return f, e
}

func response(r *bufio.Reader) (Frame, error) {
	var f Frame
	invalid := errors.New("playback: malformed RTSP response")
	line, e := r.ReadSlice('\n')
	if e != nil {
		return f, e
	}
	fields := strings.Fields(string(line))
	if len(fields) < 2 || fields[0] != "RTSP/1.0" {
		return f, invalid
	}
	f.Status, e = strconv.Atoi(fields[1])
	if e != nil || f.Status < 100 || f.Status > 599 {
		return f, invalid
	}
	var block bytes.Buffer
	for {
		line, e = r.ReadSlice('\n')
		if e != nil {
			return f, e
		}
		if block.Len()+len(line) > 64<<10 {
			return f, invalid
		}
		block.Write(line)
		if bytes.Equal(line, []byte("\r\n")) {
			break
		}
	}
	f.Headers, e = textproto.NewReader(bufio.NewReader(&block)).ReadMIMEHeader()
	if e != nil {
		return f, e
	}
	if values := f.Headers.Values("Content-Length"); len(values) > 0 {
		n, e := strconv.Atoi(values[0])
		if e != nil || len(values) != 1 || n < 0 || n > 1<<20 {
			return f, invalid
		}
		f.Body = make([]byte, n)
		if _, e = io.ReadFull(r, f.Body); e != nil {
			return f, e
		}
	}
	if f.Status >= 300 {
		return f, fmt.Errorf("playback: RTSP status %d", f.Status)
	}
	return f, nil
}

// Consume owns stream and closes it on cancellation or return. The callback
// runs synchronously. Return an error to stop or write another PLAY to seek.
func Consume(ctx context.Context, stream io.ReadCloser, tracks map[byte]string, reference time.Time, handle func(Frame) error) error {
	stop := context.AfterFunc(ctx, func() { stream.Close() })
	defer func() {
		if stop() {
			stream.Close()
		}
	}()
	if handle == nil {
		return errors.New("playback: missing callback")
	}
	r := NewReader(stream, tracks, reference)
	for {
		f, e := r.Next()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e != nil {
			return e
		}
		if e = handle(f); e != nil {
			return e
		}
	}
}
