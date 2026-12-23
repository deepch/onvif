package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/deepch/onvif"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/mp4"
	"github.com/pion/rtp"
)

type replayServer struct {
	stream *gortsplib.ServerStream
	plays  chan base.Header
}

func (s *replayServer) OnDescribe(*gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return &base.Response{StatusCode: base.StatusOK}, s.stream, nil
}
func (s *replayServer) OnSetup(*gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return &base.Response{StatusCode: base.StatusOK}, s.stream, nil
}
func (s *replayServer) OnPlay(c *gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	s.plays <- c.Request.Header
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func startReplayServer(t *testing.T, codec h264parser.CodecData) (string, *replayServer, *description.Media, *description.Media) {
	t.Helper()
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	h := &replayServer{plays: make(chan base.Header, 8)}
	s := &gortsplib.Server{Handler: h, RTSPAddress: l.Addr().String(), Listen: func(string, string) (net.Listener, error) { return l, nil }}
	if e = s.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	generic := &format.Generic{PayloadTyp: 97, RTPMa: "vnd.onvif.metadata/90000"}
	if e = generic.Init(); e != nil {
		t.Fatal(e)
	}
	video := &description.Media{Type: description.MediaTypeVideo, Formats: []format.Format{&format.H264{PayloadTyp: 96, SPS: codec.SPS(), PPS: codec.PPS(), PacketizationMode: 1}}}
	meta := &description.Media{Type: description.MediaTypeApplication, Formats: []format.Format{generic}}
	h.stream = &gortsplib.ServerStream{Server: s, Desc: &description.Session{Medias: []*description.Media{video, meta}}}
	if e = h.stream.Initialize(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(h.stream.Close)
	return "rtsp://" + l.Addr().String() + "/fixture", h, video, meta
}

func TestLoopbackTracks(t *testing.T) {
	raw, h, _, _ := startReplayServer(t, testAVC(t))
	for _, start := range []time.Time{time.Now().UTC().Truncate(time.Second), {}} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		done := make(chan struct{})
		go func() { defer close(done); readTrack(ctx, raw, start, make(chan trackFrame, 3)) }()
		select {
		case header := <-h.plays:
			if !start.IsZero() && (header["Require"][0] != "onvif-replay" || header["Range"][0] != "clock="+start.Format("20060102T150405Z")+"-") {
				t.Error(header)
			}
		case <-ctx.Done():
			t.Error("no PLAY")
		case <-done:
			t.Error("RTSP setup failed")
		}
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("reader not stopped")
		}
	}
}
func TestArchiveBrowser(t *testing.T) {
	dir := os.Getenv("CODEC_FIXTURES")
	if dir == "" {
		t.Skip("requires FFmpeg and Playwright")
	}
	f, e := os.Open(filepath.Join(dir, "320.mp4"))
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	d := mp4.NewDemuxer(f)
	streams, e := d.Streams()
	if e != nil {
		t.Fatal(e)
	}
	raw, h, video, meta := startReplayServer(t, streams[0].(h264parser.CodecData))
	enc, e := video.Formats[0].(*format.H264).CreateEncoder()
	if e != nil {
		t.Fatal(e)
	}
	var frames [][]*rtp.Packet
	for {
		pkt, e := d.ReadPacket()
		if e != nil {
			break
		}
		if pkt.Idx != 0 {
			continue
		}
		au, _ := h264parser.SplitNALUs(pkt.Data)
		packets, e := enc.Encode(au)
		if e != nil {
			t.Fatal(e)
		}
		frames = append(frames, packets)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 24*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		var seq uint16
		ticker := time.NewTicker(time.Second / 15)
		defer ticker.Stop()
		for i := 0; ; i++ {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			for _, pkt := range frames[i%len(frames)] {
				p := *pkt
				p.Timestamp = uint32(i * 6000)
				p.SequenceNumber = seq
				seq++
				h.stream.WritePacketRTP(video, &p)
			}
			for j, v := range []string{"<MetadataStream><Event><NotificationMessage><Topic>tns:Test/", "Motion</Topic></NotificationMessage></Event></MetadataStream>"} {
				h.stream.WritePacketRTP(meta, &rtp.Packet{Header: rtp.Header{Version: 2, SSRC: 22, SequenceNumber: uint16(i*2 + j), Timestamp: uint32(i * 6000), PayloadType: 97, Marker: j == 1}, Payload: []byte(v)})
			}
		}
	}()
	defer func() { cancel(); <-stopped }()
	cam := newFakeCam(t, fakeProfile{Token: "p", Name: "Main", URI: raw})
	cam.services = []string{nsDevice, nsMedia2, onvif.NamespaceSearch, onvif.NamespaceReplay}
	a := newApp()
	server := testServer(t, a)
	connectTo(t, server.URL, cam)
	cmd := exec.CommandContext(ctx, "node", "testdata/archive.cjs", server.URL)
	b, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("%v %s", e, b)
	}
	t.Log(string(b))
	select {
	case headers := <-h.plays:
		if headers["Range"][0] != "clock=20260102T031000Z-" {
			t.Fatal(headers)
		}
	default:
		t.Fatal("missing replay")
	}
}
