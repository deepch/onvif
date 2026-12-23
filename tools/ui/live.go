package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"strings"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format/fmp4"
)

// liveMuxer turns RTSP video packets into the fMP4 the page appends to
// one MediaSource SourceBuffer.
//
// It uses vdk's format/fmp4 and not format/mp4f (behind format/mse).
// mp4f cuts a fragment every six frames whatever their type, flags the
// first sample of each fragment as a sync sample and every other sample
// as non-sync. P-frames are then flagged as sync and the camera's real
// key frames, which fall inside a fragment, as non-sync. Safari trusts
// those flags: it starts decoding, and restarts after every seek, on a
// P-frame that has no reference picture, shows one frame and stops.
// format/fmp4 flags key frames, and only key frames, as sync samples.
//
// A camera stream joined mid-GOP opens with P-frames. They are dropped
// until the first key frame, and timestamps are moved so that key frame
// decodes at time 0. The first buffered range then starts where the
// playhead already is, on a frame Safari can decode.
//
// Each packet is sent as soon as the next one gives its duration, so a
// fragment holds one frame and the picture lags by one frame interval.
type liveMuxer struct {
	frag      *fmp4.MovieFragmenter
	video     int
	audio     int
	lastAudio time.Duration
	started   bool
	base      time.Duration
	last      time.Duration
}

var errNoVideo = errors.New("the stream has no H.264 or H.265 video track")

// newLiveMuxer picks the first H.264 or H.265 stream. The first AAC-LC track
// is included when available. It returns the codec string for addSourceBuffer and the
// init segment.
func newLiveMuxer(streams []av.CodecData) (*liveMuxer, string, []byte, error) {
	for i, cd := range streams {
		codec, ok := codecString(cd)
		if !ok {
			continue
		}
		tracks := []av.CodecData{cd}
		audio := -1
		for j, other := range streams {
			if ac, ok := other.(aacparser.CodecData); ok && ac.Config.ObjectType == 2 {
				audio = j
				tracks = append(tracks, other)
				codec += ",mp4a.40.2"
				break
			}
		}
		frag, err := fmp4.NewMovie(tracks)
		if err != nil {
			return nil, "", nil, err
		}
		_, _, init := frag.MovieHeader()
		return &liveMuxer{frag: frag, video: i, audio: audio, lastAudio: -1}, codec, init, nil
	}
	return nil, "", nil, errNoVideo
}

// write queues pkt and returns the fragment for the packet before it,
// or nil when there is nothing to send yet.
func (m *liveMuxer) write(pkt av.Packet) ([]byte, error) {
	if m.audio >= 0 && int(pkt.Idx) == m.audio {
		if !m.started || pkt.Time < m.base || pkt.Time <= m.lastAudio {
			return nil, nil
		}
		m.lastAudio = pkt.Time
		pkt.Time -= m.base
		pkt.Idx = 1
		return nil, m.frag.WritePacket(pkt)
	}
	if int(pkt.Idx) != m.video {
		return nil, nil
	}
	if !m.started {
		if !pkt.IsKeyFrame {
			return nil, nil
		}
		m.started = true
		m.base = pkt.Time
	} else if pkt.Time <= m.last {
		// A sample needs a positive duration. A repeated or backwards
		// timestamp would wrap the duration of the previous sample.
		return nil, nil
	}
	m.last = pkt.Time
	pkt.Idx = 0
	pkt.Time -= m.base
	if err := m.frag.WritePacket(pkt); err != nil {
		return nil, err
	}
	f, err := m.frag.Fragment()
	if err != nil || f.Length == 0 {
		return nil, err
	}
	return stripSegmentType(f.Bytes), nil
}

// stripSegmentType drops the styp box format/fmp4 puts before the first
// moof. A MediaSource media segment is moof and mdat.
func stripSegmentType(b []byte) []byte {
	if len(b) >= 8 && string(b[4:8]) == "styp" {
		if n := int(binary.BigEndian.Uint32(b)); n >= 8 && n <= len(b) {
			return b[n:]
		}
	}
	return b
}

// codecString is the RFC 6381 codec for addSourceBuffer. It must name
// the sample entry in the init segment: format/fmp4 writes avc1 and hvc1.
func codecString(cd av.CodecData) (string, bool) {
	switch c := cd.(type) {
	case h264parser.CodecData:
		r := c.RecordInfo
		return fmt.Sprintf("avc1.%02X%02X%02X", r.AVCProfileIndication, r.ProfileCompatibility, r.AVCLevelIndication), true
	case h265parser.CodecData:
		return hevcCodec(c.AVCDecoderConfRecordBytes()), true
	}
	return "", false
}

// hevcCodec builds hvc1.<profile>.<compat>.<tier><level>[.<constraints>]
// from an HEVCDecoderConfigurationRecord (ISO/IEC 14496-15 E.3).
func hevcCodec(record []byte) string {
	if len(record) < 13 {
		return "hvc1.1.6.L93.B0"
	}
	space := []string{"", "A", "B", "C"}[record[1]>>6]
	tier := "L"
	if record[1]&0x20 != 0 {
		tier = "H"
	}
	profile := record[1] & 0x1f
	compat := bits.Reverse32(binary.BigEndian.Uint32(record[2:6]))
	constraints := record[6:12]
	n := len(constraints)
	// Trailing zero bytes are left out, but one is kept: WebKit and
	// Chromium both read hvc1.1.6.L150.0, and not every parser takes
	// a string that ends at the level.
	for n > 1 && constraints[n-1] == 0 {
		n--
	}
	var b strings.Builder
	fmt.Fprintf(&b, "hvc1.%s%d.%X.%s%d", space, profile, compat, tier, record[12])
	for _, c := range constraints[:n] {
		fmt.Fprintf(&b, ".%X", c)
	}
	return b.String()
}
