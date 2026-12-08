package main

import (
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h265parser"
)

// H.265 parameter sets from vdk's format/fmp4/testdata/test.h265.
const (
	testVPS = "40010c01ffff01600000030090000003000003001eba0240"
	testSPS = "42010101600000030090000003000003001ea014206165ba4a4c2f016808000003000800000300c840"
	testPPS = "4401c073c189"
)

func testHEVC(t *testing.T) h265parser.CodecData {
	t.Helper()
	unhex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cd, err := h265parser.NewCodecDataFromVPSAndSPSAndPPS(unhex(testVPS), unhex(testSPS), unhex(testPPS))
	if err != nil {
		t.Fatal(err)
	}
	return cd
}

// testFrame is one length-prefixed H.265 slice NAL unit.
func testFrame(key bool, n int) []byte {
	typ := byte(1) // TRAIL_R
	if key {
		typ = 19 // IDR_W_RADL
	}
	nalu := []byte{typ << 1, 0x01, 0xaf, byte(n)}
	b := binary.BigEndian.AppendUint32(nil, uint32(len(nalu)))
	return append(b, nalu...)
}

// mp4Box walks the boxes in b and calls fn with each type and payload.
func mp4Box(t *testing.T, b []byte, fn func(typ string, body []byte)) {
	t.Helper()
	for len(b) > 0 {
		if len(b) < 8 {
			t.Fatalf("short box header %x", b)
		}
		size := int(binary.BigEndian.Uint32(b))
		if size < 8 || size > len(b) {
			t.Fatalf("box %q size %d of %d", b[4:8], size, len(b))
		}
		fn(string(b[4:8]), b[8:size])
		b = b[size:]
	}
}

func findBox(t *testing.T, b []byte, path ...string) []byte {
	t.Helper()
	var out []byte
	mp4Box(t, b, func(typ string, body []byte) {
		if out == nil && typ == path[0] {
			out = body
		}
	})
	if out == nil {
		t.Fatalf("no %s box", path[0])
	}
	if len(path) == 1 {
		return out
	}
	return findBox(t, out, path[1:]...)
}

// fragSample is one sample of a media segment as a browser reads it.
type fragSample struct {
	dts      uint64
	duration uint32
	sync     bool
}

// readFragment resolves sample times and sync flags from tfdt, trun,
// tfhd and the trex default flags of the init segment.
func readFragment(t *testing.T, init, frag []byte) []fragSample {
	t.Helper()
	trex := findBox(t, init, "moov", "mvex", "trex")
	trexDuration := binary.BigEndian.Uint32(trex[12:])
	trexFlags := binary.BigEndian.Uint32(trex[20:])

	if string(frag[4:8]) != "moof" {
		t.Fatalf("media segment starts with %q, not moof", frag[4:8])
	}
	traf := findBox(t, frag, "moof", "traf")
	tfhd := findBox(t, traf, "tfhd")
	tfhdFlags := binary.BigEndian.Uint32(tfhd) & 0xffffff
	defDuration, defFlags := trexDuration, trexFlags
	p := 8
	if tfhdFlags&0x01 != 0 {
		p += 8
	}
	if tfhdFlags&0x02 != 0 {
		p += 4
	}
	if tfhdFlags&0x08 != 0 {
		defDuration = binary.BigEndian.Uint32(tfhd[p:])
		p += 4
	}
	if tfhdFlags&0x10 != 0 {
		p += 4
	}
	if tfhdFlags&0x20 != 0 {
		defFlags = binary.BigEndian.Uint32(tfhd[p:])
	}

	tfdt := findBox(t, traf, "tfdt")
	var dts uint64
	if tfdt[0] == 1 {
		dts = binary.BigEndian.Uint64(tfdt[4:])
	} else {
		dts = uint64(binary.BigEndian.Uint32(tfdt[4:]))
	}

	trun := findBox(t, traf, "trun")
	trunFlags := binary.BigEndian.Uint32(trun) & 0xffffff
	count := int(binary.BigEndian.Uint32(trun[4:]))
	p = 8
	if trunFlags&0x01 != 0 {
		p += 4
	}
	first, hasFirst := uint32(0), trunFlags&0x04 != 0
	if hasFirst {
		first = binary.BigEndian.Uint32(trun[p:])
		p += 4
	}
	var out []fragSample
	for i := 0; i < count; i++ {
		d, f := defDuration, defFlags
		if trunFlags&0x100 != 0 {
			d = binary.BigEndian.Uint32(trun[p:])
			p += 4
		}
		if trunFlags&0x200 != 0 {
			p += 4
		}
		if trunFlags&0x400 != 0 {
			f = binary.BigEndian.Uint32(trun[p:])
			p += 4
		} else if i == 0 && hasFirst {
			f = first
		}
		if trunFlags&0x800 != 0 {
			p += 4
		}
		out = append(out, fragSample{dts: dts, duration: d, sync: f&0x10000 == 0})
		dts += uint64(d)
	}
	return out
}

// The camera on this bench (H.265, one IDR every 4 s) is joined mid-GOP,
// so RTSP opens with about four seconds of P-frames. format/mse wrote
// them from decode time 0, flagged the first sample of every six-frame
// fragment as sync (a P-frame) and the key frames inside a fragment as
// non-sync, and Safari decoded one frame and froze. The media segments must start on
// the key frame at decode time 0 and flag only key frames as sync.
func TestLiveStreamStartsOnKeyFrameWithSyncFlags(t *testing.T) {
	const frame = 40 * time.Millisecond
	mux, codec, init, err := newLiveMuxer([]av.CodecData{testHEVC(t)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(codec, "hvc1.") {
		t.Fatalf("codec %q", codec)
	}
	stsd := findBox(t, init, "moov", "trak", "mdia", "minf", "stbl", "stsd")
	if entry := string(stsd[12:16]); entry != "hvc1" {
		t.Fatalf("sample entry %q does not match codec %q", entry, codec)
	}

	// 99 P-frames, then a 100-frame GOP, then the next key frame.
	var samples []fragSample
	for i := 0; i <= 200; i++ {
		key := i == 99 || i == 199
		pkt := av.Packet{Idx: 0, IsKeyFrame: key, Time: time.Duration(i+1) * frame, Data: testFrame(key, i)}
		frag, err := mux.write(pkt)
		if err != nil {
			t.Fatal(err)
		}
		if frag != nil {
			samples = append(samples, readFragment(t, init, frag)...)
		}
	}

	if len(samples) != 101 {
		t.Fatalf("%d samples sent, want the 101 from the first key frame on", len(samples))
	}
	if samples[0].dts != 0 {
		t.Fatalf("first sample decodes at %d, not 0, so the playhead starts before the buffered range", samples[0].dts)
	}
	tick := uint64(90000 * frame / time.Second)
	for i, s := range samples {
		if want := i == 0 || i == 100; s.sync != want {
			t.Fatalf("sample %d sync=%v, want %v", i, s.sync, want)
		}
		if s.dts != uint64(i)*tick || uint64(s.duration) != tick {
			t.Fatalf("sample %d dts=%d duration=%d, want %d and %d", i, s.dts, s.duration, uint64(i)*tick, tick)
		}
	}
}

func TestLiveStreamSkipsOtherTracksAndBadTimes(t *testing.T) {
	mux, _, init, err := newLiveMuxer([]av.CodecData{testHEVC(t)})
	if err != nil {
		t.Fatal(err)
	}
	var samples []fragSample
	for _, pkt := range []av.Packet{
		{Idx: 0, IsKeyFrame: true, Time: 1 * time.Second, Data: testFrame(true, 0)},
		{Idx: 1, Time: 1100 * time.Millisecond, Data: []byte{1, 2, 3}},
		{Idx: 0, Time: 1040 * time.Millisecond, Data: testFrame(false, 1)},
		{Idx: 0, Time: 1040 * time.Millisecond, Data: testFrame(false, 2)},
		{Idx: 0, Time: 1080 * time.Millisecond, Data: testFrame(false, 3)},
	} {
		frag, err := mux.write(pkt)
		if err != nil {
			t.Fatal(err)
		}
		if frag != nil {
			samples = append(samples, readFragment(t, init, frag)...)
		}
	}
	if len(samples) != 2 || samples[1].dts != 3600 || samples[0].duration != 3600 {
		t.Fatalf("samples %+v", samples)
	}
}

func TestNewLiveMuxerNeedsVideo(t *testing.T) {
	if _, _, _, err := newLiveMuxer(nil); err != errNoVideo {
		t.Fatalf("err %v", err)
	}
}

func TestHEVCCodecString(t *testing.T) {
	cd := testHEVC(t)
	if got := hevcCodec(cd.AVCDecoderConfRecordBytes()); got != "hvc1.1.6.L30.90" {
		t.Fatalf("codec %q", got)
	}
	main10High := []byte{1, 0x22, 0x20, 0, 0, 0, 0xb0, 0, 0, 0, 0, 0, 153}
	if got := hevcCodec(main10High); got != "hvc1.2.4.H153.B0" {
		t.Fatalf("codec %q", got)
	}
	noConstraints := []byte{1, 0x01, 0x60, 0, 0, 0, 0, 0, 0, 0, 0, 0, 150}
	if got := hevcCodec(noConstraints); got != "hvc1.1.6.L150.0" {
		t.Fatalf("codec %q", got)
	}
}
