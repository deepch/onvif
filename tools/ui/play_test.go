package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/rtsp"
	"github.com/gobwas/ws"
)

// scriptClient is one RTSP client the play loop can read without a camera.
// packets are returned in order. next is the client HandleCodecDataChange
// returns.
type scriptClient struct {
	raw       *rtsp.Client
	packets   []av.Packet
	errAt     int
	readErr   error
	reads     int
	streams   []av.CodecData
	next      playClient
	changeErr error
	changes   int
}

func (s *scriptClient) ReadPacket() (av.Packet, error) {
	n := s.reads
	s.reads++
	// errAt fires once. A later read must not report the same error, or a
	// loop that keeps the old client would spin on ErrCodecDataChange.
	if s.readErr != nil && n == s.errAt {
		return av.Packet{}, s.readErr
	}
	if n >= len(s.packets) {
		return av.Packet{}, io.EOF
	}
	return s.packets[n], nil
}

func (s *scriptClient) Streams() ([]av.CodecData, error) {
	return s.streams, nil
}

func (s *scriptClient) HandleCodecDataChange() (playClient, error) {
	s.changes++
	if s.changeErr != nil {
		return nil, s.changeErr
	}
	return s.next, nil
}

func (s *scriptClient) rtsp() *rtsp.Client { return s.raw }

func testAVC(t *testing.T) h264parser.CodecData {
	t.Helper()
	sps := []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	pps := []byte{0x68, 0xce, 0x3c, 0x80}
	cd, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	return cd
}

func serverFrames(t *testing.T, b []byte) []ws.Frame {
	t.Helper()
	r := bytes.NewReader(b)
	var out []ws.Frame
	for r.Len() > 0 {
		h, err := ws.ReadHeader(r)
		if err != nil {
			t.Fatal(err)
		}
		payload := make([]byte, h.Length)
		if _, err := io.ReadFull(r, payload); err != nil {
			t.Fatal(err)
		}
		if h.Masked {
			t.Fatal("server frame was masked")
		}
		out = append(out, ws.NewFrame(h.OpCode, true, payload))
	}
	return out
}

func lastLog(t *testing.T, a *app, operation string) logEntry {
	t.Helper()
	log := a.logCopy()
	if len(log) == 0 {
		t.Fatal("empty log")
	}
	last := log[len(log)-1]
	if last.Operation != operation {
		t.Fatalf("last operation %q, log %+v", last.Operation, log)
	}
	for _, entry := range log {
		if entry.Error != "" && (bytes.Contains([]byte(entry.Error), []byte(testPassword)) || bytes.Contains([]byte(entry.Result), []byte(testPassword))) {
			t.Fatal("log contains the password")
		}
	}
	return last
}

// TestPlayReadError is the play loop after the MSE header has been sent.
//
// A codec-data error must call HandleCodecDataChange and keep reading the
// client that call returns. The fragmenter already created for that header
// is the one whose init changes. An unchanged init is not sent again.
// Any other ReadPacket error stops the loop and must not ask for a new client.
func TestPlayReadError(t *testing.T) {
	hevc := testHEVC(t)
	avc := testAVC(t)
	_, hevcCodec, hevcInit, err := newLiveMuxer([]av.CodecData{hevc})
	if err != nil {
		t.Fatal(err)
	}
	_, avcCodec, avcInit, err := newLiveMuxer([]av.CodecData{avc})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(hevcInit, avcInit) || hevcCodec == avcCodec {
		t.Fatal("fixture inits do not differ")
	}
	probe, _, probeInit, err := newLiveMuxer([]av.CodecData{hevc})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(probeInit, hevcInit) {
		t.Fatal("same codec data produced a different init")
	}
	if err := probe.frag.SetCodecData([]av.CodecData{hevc}); err != nil {
		t.Fatal(err)
	}
	if _, _, same := probe.frag.MovieHeader(); !bytes.Equal(same, hevcInit) {
		t.Fatal("SetCodecData rebuilt an identical init")
	}
	if err := probe.frag.SetCodecData([]av.CodecData{avc}); err != nil {
		t.Fatal(err)
	}
	if _, _, switched := probe.frag.MovieHeader(); bytes.Equal(switched, hevcInit) || !bytes.Equal(switched, avcInit) {
		t.Fatal("SetCodecData did not replace the init with the new codec")
	}

	t.Run("codec change reads the returned client", func(t *testing.T) {
		const marker = "NEWFRAME"
		nextRaw := &rtsp.Client{}
		next := &scriptClient{
			raw:     nextRaw,
			streams: []av.CodecData{avc},
			packets: []av.Packet{
				{Idx: 0, IsKeyFrame: true, Time: 40 * time.Millisecond, Data: append(testFrame(true, 1), []byte(marker)...)},
				{Idx: 0, Time: 80 * time.Millisecond, Data: testFrame(false, 2)},
			},
			readErr: io.EOF,
			errAt:   2,
		}
		firstRaw := &rtsp.Client{}
		first := &scriptClient{
			raw:     firstRaw,
			readErr: rtsp.ErrCodecDataChange,
			next:    next,
			packets: []av.Packet{
				{},
				{Idx: 0, IsKeyFrame: true, Time: time.Second, Data: []byte("OLDFRAME-KEY")},
				{Idx: 0, Time: 2 * time.Second, Data: []byte("OLDFRAME-NEXT")},
			},
		}
		app := newApp()
		app.password = testPassword
		v := newViewer()
		v.attach(firstRaw)
		mux := playingMux(t, hevc, hevcInit)
		var buf bytes.Buffer
		app.playPackets(v, first, &buf, mux, append([]byte(nil), hevcInit...), testPassword, time.Now())

		if first.reads != 1 || first.changes != 1 {
			t.Fatalf("first client reads=%d changes=%d", first.reads, first.changes)
		}
		if next.reads != 3 {
			t.Fatalf("returned client reads=%d, want the key frame, the next frame, and the error", next.reads)
		}
		if v.client != nextRaw {
			t.Fatal("viewer did not attach the client HandleCodecDataChange returned")
		}
		frames := serverFrames(t, buf.Bytes())
		if len(frames) < 3 {
			t.Fatalf("frames %d, want codec, init, and a fragment", len(frames))
		}
		if frames[0].Header.OpCode != ws.OpText || string(frames[0].Payload) != avcCodec {
			t.Fatalf("first frame %+v %q", frames[0].Header.OpCode, frames[0].Payload)
		}
		_, _, got := mux.frag.MovieHeader()
		if bytes.Equal(got, hevcInit) {
			t.Fatal("existing fragmenter kept the init already sent")
		}
		if frames[1].Header.OpCode != ws.OpBinary || !bytes.Equal(frames[1].Payload, got) {
			t.Fatal("second frame is not the fragmenter's new init")
		}
		if !bytes.Contains(frames[2].Payload, []byte(marker)) {
			t.Fatal("fragment does not carry the returned client's key frame")
		}
		if bytes.Contains(buf.Bytes(), []byte("OLDFRAME")) {
			t.Fatal("loop read the client that reported the codec change")
		}
		last := lastLog(t, app, "RTSPRead")
		if last.Error != io.EOF.Error() {
			t.Fatalf("stopped on %q", last.Error)
		}
	})

	t.Run("same init records the original error", func(t *testing.T) {
		nextRaw := &rtsp.Client{}
		next := &scriptClient{
			raw:     nextRaw,
			streams: []av.CodecData{hevc},
			packets: []av.Packet{{Idx: 0, IsKeyFrame: true, Time: time.Second, Data: []byte("NEWFRAME")}},
		}
		firstRaw := &rtsp.Client{}
		first := &scriptClient{
			raw:     firstRaw,
			readErr: rtsp.ErrCodecDataChange,
			next:    next,
		}
		app := newApp()
		app.password = testPassword
		v := newViewer()
		v.attach(firstRaw)
		mux := playingMux(t, hevc, hevcInit)
		var buf bytes.Buffer
		app.playPackets(v, first, &buf, mux, append([]byte(nil), hevcInit...), testPassword, time.Now())

		if first.changes != 1 {
			t.Fatalf("HandleCodecDataChange calls=%d", first.changes)
		}
		if next.reads != 0 {
			t.Fatalf("returned client was read %d times", next.reads)
		}
		if buf.Len() != 0 {
			t.Fatalf("sent %d bytes after an unchanged init", buf.Len())
		}
		if v.client != nextRaw {
			t.Fatal("viewer did not attach the replacement client")
		}
		last := lastLog(t, app, "RTSPRead")
		if last.Error != rtsp.ErrCodecDataChange.Error() {
			t.Fatalf("RTSPRead error %q", last.Error)
		}
	})

	t.Run("codec change error stops", func(t *testing.T) {
		changeErr := errors.New("rtsp: parameter set rejected")
		next := &scriptClient{
			raw:     &rtsp.Client{},
			streams: []av.CodecData{avc},
			packets: []av.Packet{{Idx: 0, IsKeyFrame: true, Time: time.Second, Data: []byte("NEWFRAME")}},
		}
		firstRaw := &rtsp.Client{}
		first := &scriptClient{
			raw:       firstRaw,
			readErr:   rtsp.ErrCodecDataChange,
			next:      next,
			changeErr: changeErr,
		}
		app := newApp()
		app.password = testPassword
		v := newViewer()
		v.attach(firstRaw)
		mux := playingMux(t, hevc, hevcInit)
		var buf bytes.Buffer
		app.playPackets(v, first, &buf, mux, append([]byte(nil), hevcInit...), testPassword, time.Now())

		if first.changes != 1 || next.reads != 0 {
			t.Fatalf("changes=%d next reads=%d", first.changes, next.reads)
		}
		if buf.Len() != 0 {
			t.Fatal("wrote a frame after HandleCodecDataChange failed")
		}
		if v.client != firstRaw {
			t.Fatal("viewer attached a client after HandleCodecDataChange failed")
		}
		if _, _, got := mux.frag.MovieHeader(); !bytes.Equal(got, hevcInit) {
			t.Fatal("fragmenter init changed after HandleCodecDataChange failed")
		}
		last := lastLog(t, app, "RTSPRead")
		if last.Error != changeErr.Error() {
			t.Fatalf("RTSPRead error %q", last.Error)
		}
	})

	t.Run("other error skips HandleCodecDataChange", func(t *testing.T) {
		readErr := errors.New("rtsp: connection closed")
		next := &scriptClient{
			raw:     &rtsp.Client{},
			streams: []av.CodecData{avc},
			packets: []av.Packet{{Idx: 0, IsKeyFrame: true, Time: time.Second, Data: []byte("NEWFRAME")}},
		}
		firstRaw := &rtsp.Client{}
		first := &scriptClient{
			raw:     firstRaw,
			readErr: readErr,
			next:    next,
		}
		app := newApp()
		app.password = testPassword
		v := newViewer()
		v.attach(firstRaw)
		mux := playingMux(t, hevc, hevcInit)
		var buf bytes.Buffer
		app.playPackets(v, first, &buf, mux, append([]byte(nil), hevcInit...), testPassword, time.Now())

		if first.reads != 1 || first.changes != 0 {
			t.Fatalf("reads=%d changes=%d", first.reads, first.changes)
		}
		if next.reads != 0 {
			t.Fatal("HandleCodecDataChange ran for a different error")
		}
		if buf.Len() != 0 {
			t.Fatal("wrote a frame after a fatal read")
		}
		if v.client != firstRaw {
			t.Fatal("viewer replaced the client")
		}
		if _, _, got := mux.frag.MovieHeader(); !bytes.Equal(got, hevcInit) {
			t.Fatal("fragmenter init changed on a different read error")
		}
		last := lastLog(t, app, "RTSPRead")
		if last.Error != readErr.Error() {
			t.Fatalf("RTSPRead error %q", last.Error)
		}
	})

	t.Run("codec data count error stops", func(t *testing.T) {
		nextRaw := &rtsp.Client{}
		next := &scriptClient{
			raw:     nextRaw,
			streams: []av.CodecData{avc, hevc},
			packets: []av.Packet{{Idx: 0, IsKeyFrame: true, Time: time.Second, Data: []byte("NEWFRAME")}},
		}
		firstRaw := &rtsp.Client{}
		first := &scriptClient{
			raw:     firstRaw,
			readErr: rtsp.ErrCodecDataChange,
			next:    next,
		}
		app := newApp()
		app.password = testPassword
		v := newViewer()
		v.attach(firstRaw)
		mux := playingMux(t, hevc, hevcInit)
		var buf bytes.Buffer
		app.playPackets(v, first, &buf, mux, append([]byte(nil), hevcInit...), testPassword, time.Now())

		if first.changes != 1 || next.reads != 0 {
			t.Fatalf("changes=%d next reads=%d", first.changes, next.reads)
		}
		if buf.Len() != 0 {
			t.Fatal("wrote a frame after SetCodecData failed")
		}
		if v.client != nextRaw {
			t.Fatal("viewer did not attach the replacement client")
		}
		if _, _, got := mux.frag.MovieHeader(); !bytes.Equal(got, hevcInit) {
			t.Fatal("failed SetCodecData changed the init")
		}
		last := lastLog(t, app, "RTSPRead")
		if !strings.Contains(last.Error, "fmp4:") {
			t.Fatalf("RTSPRead error %q", last.Error)
		}
	})
}

// playingMux is the fragmenter the MSE header was already built from.
func playingMux(t *testing.T, cd av.CodecData, sent []byte) *liveMuxer {
	t.Helper()
	mux, _, init, err := newLiveMuxer([]av.CodecData{cd})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(init, sent) {
		t.Fatal("muxer init does not match the header already sent")
	}
	return mux
}
