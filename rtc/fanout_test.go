package rtc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"
)

func waitViewers(t *testing.T, f *RTPFanout, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		f.mu.Lock()
		n := len(f.viewers)
		f.mu.Unlock()
		if n == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %d viewers, want %d", n, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestFanoutSlowViewer(t *testing.T) {
	var f RTPFanout
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if f.WriteRTP(nil) == nil || f.WriteRTP(&rtp.Packet{Payload: make([]byte, 65536)}) == nil || f.Forward(ctx, nil) == nil {
		t.Fatal("invalid input accepted")
	}
	slow, fast := make(chan error, 1), make(chan error, 1)
	busy, release := make(chan struct{}, 1), make(chan struct{})
	go func() {
		slow <- f.Forward(ctx, func(p *rtp.Packet) error {
			p.Payload[0] = 255
			busy <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil
		})
	}()
	got := make(chan byte, 1)
	go func() {
		fast <- f.Forward(ctx, func(p *rtp.Packet) error {
			got <- p.Payload[0]
			if p.Payload[0] == viewerQueue+2 {
				return io.ErrClosedPipe
			}
			return nil
		})
	}()
	waitViewers(t, &f, 2)
	p := &rtp.Packet{Payload: []byte{0}}
	for i := range viewerQueue + 3 {
		p.Payload[0] = byte(i)
		if err := f.WriteRTP(p); err != nil {
			t.Fatal(err)
		}
		p.Payload[0] = 254
		if i == 0 {
			select {
			case <-busy:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		select {
		case b := <-got:
			if b != byte(i) {
				t.Fatal(b, i)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	waitViewers(t, &f, 0)
	close(release)
	if !errors.Is(<-slow, ErrSlowViewer) || !errors.Is(<-fast, io.ErrClosedPipe) {
		t.Fatal("unexpected disconnect reason")
	}
}

// Block incoming UDP datagrams only after the final media check to
// exercise TURN expiry when the zero-lifetime refresh cannot arrive.
type relaySocket struct {
	net.PacketConn
	offline atomic.Bool
}

func (s *relaySocket) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		n, addr, err := s.PacketConn.ReadFrom(p)
		if err != nil || !s.offline.Load() {
			return n, addr, err
		}
	}
}

func localTURN(t *testing.T) (*turn.Server, webrtc.Configuration, *relaySocket) {
	t.Helper()
	sock, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	socket := &relaySocket{PacketConn: sock}
	server, err := turn.NewServer(turn.ServerConfig{
		AllocationLifetime: 6 * time.Second,
		Realm:              "test.local",
		AuthHandler: func(r *turn.RequestAttributes) (string, []byte, bool) {
			return r.Username, turn.GenerateAuthKey("viewer", "test.local", "secret"), r.Username == "viewer"
		},
		PacketConnConfigs: []turn.PacketConnConfig{{
			PacketConn:            socket,
			PermissionHandler:     func(_ net.Addr, ip net.IP) bool { return ip.IsLoopback() },
			RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{RelayAddress: net.IPv4(127, 0, 0, 1), Address: "127.0.0.1"},
		}},
	})
	if err != nil {
		sock.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	return server, webrtc.Configuration{ICETransportPolicy: webrtc.ICETransportPolicyRelay, ICEServers: []webrtc.ICEServer{{URLs: []string{"turn:" + sock.LocalAddr().String() + "?transport=udp"}, Username: "viewer", Credential: "secret"}}}, socket
}

func TestFanoutTURN(t *testing.T) {
	fanoutTURN(t, false)
}

func TestFanoutTURNLostClose(t *testing.T) {
	fanoutTURN(t, true)
}

func fanoutTURN(t *testing.T, loseClose bool) {
	server, cfg, socket := localTURN(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var f RTPFanout
	var se webrtc.SettingEngine
	se.SetIncludeLoopbackCandidate(true)
	se.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	api := webrtc.NewAPI(webrtc.WithSettingEngine(se))
	peer := func() *webrtc.PeerConnection {
		pc, err := api.NewPeerConnection(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pc.Close() })
		return pc
	}
	connect := func(from, to *webrtc.PeerConnection, sdp webrtc.SessionDescription, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		complete := webrtc.GatheringCompletePromise(from)
		if err := from.SetLocalDescription(sdp); err != nil {
			t.Fatal(err)
		}
		select {
		case <-complete:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if err := to.SetRemoteDescription(*from.LocalDescription()); err != nil {
			t.Fatal(err)
		}
	}
	var got [2]chan *rtp.Packet
	var stop [2]func()
	for i := range 2 {
		src, dst := peer(), peer()
		track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "video", fmt.Sprint(i))
		if err != nil {
			t.Fatal(err)
		}
		sender, err := src.AddTrack(track)
		if err != nil {
			t.Fatal(err)
		}
		go ReadFeedback(sender, nil)
		got[i] = make(chan *rtp.Packet, 4)
		dst.OnTrack(func(r *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
			for {
				p, _, e := r.ReadRTP()
				if e != nil {
					return
				}
				select {
				case got[i] <- p:
				case <-ctx.Done():
					return
				}
			}
		})
		offer, e := src.CreateOffer(nil)
		connect(src, dst, offer, e)
		answer, e := dst.CreateAnswer(nil)
		connect(dst, src, answer, e)
		sub, leave := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- f.Forward(sub, track.WriteRTP) }()
		stop[i] = func() {
			leave()
			if err := src.GracefulClose(); err != nil {
				t.Error(err)
			}
			if err := dst.GracefulClose(); err != nil {
				t.Error(err)
			}
			select {
			case e := <-done:
				if !errors.Is(e, context.Canceled) {
					t.Error(e)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	waitViewers(t, &f, 2)
	if server.AllocationCount() < 4 {
		t.Fatalf("only %d TURN allocations", server.AllocationCount())
	}
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	payload := []byte{0x65, 0x88, 0x84, 0x0a, 0xf2, 0x62, 0x80, 0x0a, 0x7b, 0xde}
	var seq uint16
	send := func() {
		seq++
		err := f.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, Marker: true, SequenceNumber: seq, Timestamp: uint32(seq) * 3600}, Payload: payload})
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(packet *rtp.Packet) uint16 {
		t.Helper()
		if !bytes.Equal(packet.Payload, payload) || packet.Timestamp != uint32(packet.SequenceNumber)*3600 || !packet.Marker {
			t.Fatal("RTP changed")
		}
		return packet.SequenceNumber
	}
	var first, second uint16
	for first == 0 || first != second {
		select {
		case <-ctx.Done():
			t.Fatal("viewers did not receive a common packet")
		case <-tick.C:
			send()
		case p := <-got[0]:
			first = check(p)
		case p := <-got[1]:
			second = check(p)
		}
	}
	stop[0]()
	waitViewers(t, &f, 1)
	last := seq
	for second <= last {
		select {
		case <-ctx.Done():
			t.Fatal("remaining viewer stopped")
		case <-tick.C:
			send()
		case p := <-got[1]:
			second = check(p)
		}
	}
	socket.offline.Store(loseClose)
	stop[1]()
	waitViewers(t, &f, 0)
	if loseClose && server.AllocationCount() == 0 {
		t.Fatal("missing active leases during simulated disconnection")
	}
	start := time.Now()
	for server.AllocationCount() != 0 {
		select {
		case <-ctx.Done():
			t.Fatalf("%d TURN allocations remain", server.AllocationCount())
		case <-tick.C:
		}
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Logf("TURN lease cleanup took %v", elapsed)
	}
}

// TestLocalViewerSoak repeats complete connections so every round checks
// release of all relay allocations, including after a viewer disconnect.
func TestLocalViewerSoak(t *testing.T) {
	if os.Getenv("ONVIF_VIEWER_SOAK") != "1" {
		t.Skip("set ONVIF_VIEWER_SOAK=1 for two hours of TURN sessions")
	}
	start := time.Now()
	sample := func(n int) {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		fd := -1
		for _, path := range []string{"/proc/self/fd", "/dev/fd"} {
			if files, err := os.ReadDir(path); err == nil {
				fd = len(files)
				break
			}
		}
		t.Logf("elapsed=%d rounds=%d heap=%d goroutines=%d fd=%d", int(time.Since(start).Seconds()), n, m.HeapAlloc, runtime.NumGoroutine(), fd)
	}
	n := 0
	sample(n)
	for time.Since(start) < 2*time.Hour {
		n++
		if !t.Run("viewers", TestFanoutTURN) || !t.Run("overload", TestFanoutSlowViewer) {
			return
		}
		if n%10 == 0 {
			sample(n)
		}
		time.Sleep(time.Second)
	}
	sample(n)
}
