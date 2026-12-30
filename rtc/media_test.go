package rtc

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/deepch/onvif"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func TestDuplexPairs(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	h := &Hub{Authorize: func(v, d, p, token string) bool { return v == "view-"+d && p == "main" && token == v }}
	registered := make(chan string, 3)
	done := make(chan error, 9)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Path[1:]
		ep, e := Accept(w, r, id, func(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer "+id })
		if e != nil {
			done <- e
			return
		}
		if strings.HasPrefix(id, "view-") {
			done <- h.ServeViewer(ctx, ep)
			return
		}
		if e = h.Register(ctx, ep); e != nil {
			ep.Close()
			done <- e
			return
		}
		registered <- id
	}))
	defer srv.Close()
	config := func(id string) Signaling {
		var se webrtc.SettingEngine
		se.SetIncludeLoopbackCandidate(true)
		se.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
		se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
		return Signaling{URL: "wss" + srv.URL[5:] + "/" + id, Token: id, TLS: srv.Client().Transport.(*http.Transport).TLSClientConfig, API: webrtc.NewAPI(webrtc.WithSettingEngine(se))}
	}
	received := make(chan string, 9)
	for _, codec := range []string{"pcma", "pcmu", "opus"} {
		video, e := H264Track()
		if e != nil {
			t.Fatal(e)
		}
		audio, e := AudioTrack(codec)
		if e != nil {
			t.Fatal(e)
		}
		back, e := AudioTrack(codec)
		if e != nil {
			t.Fatal(e)
		}
		sample := bytes.Repeat([]byte{0xff}, 160)
		if codec == "opus" {
			sample = []byte{0xf8, 0xff, 0xfe}
		}
		listen := func(side string) func(*webrtc.TrackRemote, *webrtc.RTPReceiver) {
			return func(r *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
				if r.Kind() != webrtc.RTPCodecTypeAudio {
					return
				}
				packet, _, err := r.ReadRTP()
				if err != nil || !strings.EqualFold(r.Codec().MimeType, "audio/"+codec) || !bytes.Equal(packet.Payload, sample) {
					done <- err
					return
				}
				received <- side + codec
			}
		}
		xml := "<MetadataStream/>"
		if codec == "opus" {
			data := make([]byte, 128<<10)
			rand.New(rand.NewSource(42)).Read(data)
			xml = fmt.Sprintf("<MetadataStream><!--%x--></MetadataStream>", data)
		}
		publisher := Media{Profile: "main", Video: video, Audio: audio, Receive: listen("device"), MetadataReady: func(send func([]byte) error) {
			if e := send([]byte(xml)); e != nil {
				done <- e
			}
		}}
		viewer := Media{Peer: codec, Profile: "main", Audio: back, Receive: listen("viewer"), Metadata: func(doc onvif.Metadata, e error) {
			if e != nil || doc.Raw != xml {
				done <- e
				return
			}
			received <- "metadata" + codec
		}}
		go func() { done <- config(codec).Call(ctx, publisher) }()
		select {
		case <-registered:
		case e := <-done:
			t.Fatal(e)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		go func() { done <- config("view-"+codec).Call(ctx, viewer) }()
		go func() {
			tick := time.NewTicker(20 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					for _, track := range []*webrtc.TrackLocalStaticSample{audio, back} {
						if e := track.WriteSample(media.Sample{Data: sample, Duration: 20 * time.Millisecond}); e != nil && ctx.Err() == nil {
							done <- e
							return
						}
					}
				}
			}
		}()
	}
	seen := map[string]bool{}
	for len(seen) < 9 {
		select {
		case v := <-received:
			seen[v] = true
		case e := <-done:
			t.Fatal(seen, e)
		case <-ctx.Done():
			t.Fatal(seen, ctx.Err())
		}
	}
	cancel()
	for range 9 {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("session leak")
		}
	}
}

func FuzzMessage(f *testing.F) {
	f.Add([]byte(`{"jsonrpc":"2.0","method":"connect","params":{"peer":"p"},"id":2}`))
	f.Add([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 1<<20 {
			return
		}
		m, e := parseMessage(b)
		if e == nil && (m.Version != "2.0" || (m.Result == nil) == (m.Params == nil)) {
			t.Fatal("invalid message accepted")
		}
	})
}

func BenchmarkRegistrations(b *testing.B) {
	for _, n := range []int{100, 1000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			requests := make([][]byte, n)
			for i := range requests {
				requests[i] = []byte(fmt.Sprintf(`{"jsonrpc":"2.0","method":"register","params":{"name":"camera%d"},"id":1}`, i))
			}
			b.ResetTimer()
			for range b.N {
				for _, request := range requests {
					if _, e := parseMessage(request); e != nil {
						b.Fatal(e)
					}
				}
			}
		})
	}
}
