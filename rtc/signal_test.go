package rtc

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func TestVideoExchange(t *testing.T) {
	for _, name := range []string{"video", "denied", "fanout"} {
		allow := name != "denied"
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			peers := make(chan *Endpoint, 2)
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				id := r.URL.Path[1:]
				endpoint, e := Accept(w, r, id, func(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer "+id })
				if e != nil {
					t.Error(e)
					return
				}
				peers <- endpoint
			}))
			defer srv.Close()
			var settings webrtc.SettingEngine
			settings.SetIncludeLoopbackCandidate(true)
			settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
			settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
			config := func(id string) Signaling {
				return Signaling{URL: "wss" + srv.URL[5:] + "/" + id, Token: id, TLS: srv.Client().Transport.(*http.Transport).TLSClientConfig, API: webrtc.NewAPI(webrtc.WithSettingEngine(settings))}
			}
			track, e := H264Track()
			if e != nil {
				t.Fatal(e)
			}
			// A single black 16x16 baseline frame, including SPS and PPS.
			frame, _ := base64.StdEncoding.DecodeString("AAAAAWdCwArZHsBEAAADAAQAAAMAyDxImSAAAAABaMuDyyAAAAFliIQK8mKAAKe+")
			done := make(chan error, 3)
			var source RTPFanout
			ready := make(chan struct{})
			go func() {
				if name == "fanout" {
					close(ready)
					done <- source.PublishH264(ctx, config("camera"), "main", nil)
					return
				}
				done <- config("camera").Publish(ctx, "main", track, func(sender *webrtc.RTPSender) { go ReadFeedback(sender, nil); close(ready) })
			}()
			next := func() *Endpoint {
				select {
				case peer := <-peers:
					t.Cleanup(func() { peer.Close() })
					return peer
				case e := <-done:
					t.Fatal(e)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				return nil
			}
			device := next()
			got := make(chan byte, 1)
			go func() {
				done <- config("viewer").View(ctx, "camera", "main", func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
					for {
						p, _, e := remote.ReadRTP()
						if e != nil {
							return
						}
						if p.Marker && len(p.Payload) > 0 {
							got <- p.Payload[0] & 31
							return
						}
					}
				})
			}()
			viewer := next()
			go func() {
				done <- Relay(ctx, device, viewer, nil, func(v, d, p, tok string) bool {
					return allow && v == "viewer" && d == "camera" && p == "main" && tok == "viewer"
				})
			}()
			if allow {
				select {
				case <-ready:
				case e := <-done:
					t.Fatal(e)
				case <-ctx.Done():
					t.Fatal("not connected")
				}
				tick := time.NewTicker(50 * time.Millisecond)
				defer tick.Stop()
				var seq uint16
			receiving:
				for {
					select {
					case <-tick.C:
						if name == "fanout" {
							seq++
							if err := source.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, Marker: true, SequenceNumber: seq, Timestamp: uint32(seq) * 4500}, Payload: frame[len(frame)-10:]}); err != nil {
								t.Fatal(err)
							}
							continue
						}
						if e := track.WriteSample(media.Sample{Data: frame, Duration: 50 * time.Millisecond}); e != nil {
							t.Fatal(e)
						}
					case typ := <-got:
						if typ != 5 {
							t.Fatal("expected IDR", typ)
						}
						break receiving
					case e := <-done:
						t.Fatal(e)
					case <-ctx.Done():
						t.Fatal("missing H264")
					}
				}
				cancel()
			}
			denied := false
			for range 3 {
				select {
				case e := <-done:
					if e == nil {
						t.Fatal("missing termination error")
					}
					if e.Error() == "rtc: signaling error 403" {
						denied = true
					}
				case <-time.After(3 * time.Second):
					t.Fatal("session did not close")
				}
			}
			waitViewers(t, &source, 0)
			if !allow && !denied {
				t.Fatal("authorization failure not propagated")
			}
		})
	}
}
func TestInvalidSignaling(t *testing.T) {
	s := Signaling{URL: "ws://device.invalid", Token: "secret"}
	if e := s.View(t.Context(), "camera", "", func(*webrtc.TrackRemote, *webrtc.RTPReceiver) {}); e == nil {
		t.Fatal("accepted plaintext")
	}
	if !errors.Is(Relay(t.Context(), nil, nil, nil, nil), errProtocol) {
		t.Error("empty pair")
	}
}

func TestPublisherReconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		endpoint, e := Accept(w, r, "camera", func(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer refreshed" })
		if e != nil {
			t.Error(e)
			return
		}
		endpoint.Close()
	}))
	defer srv.Close()
	count := 0
	s := Signaling{URL: "wss" + srv.URL[5:], TLS: srv.Client().Transport.(*http.Transport).TLSClientConfig, Registered: func(id string) {
		count++
		if count == 2 {
			cancel()
		}
	}}
	track, e := H264Track()
	if e != nil {
		t.Fatal(e)
	}
	e = s.MaintainPublisher(ctx, "main", track, nil, func(context.Context) (string, error) { return "refreshed", nil }, nil)
	if count != 2 || !errors.Is(e, context.Canceled) {
		t.Fatal(count, e)
	}
}

func TestSignalingProtocolErrors(t *testing.T) {
	for _, scenario := range []string{"wrong session", "expired", "bad SDP", "missing session"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				endpoint, e := Accept(w, r, "viewer", func(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer viewer" })
				if e != nil {
					t.Error(e)
					return
				}
				defer endpoint.Close()
				c := endpoint.conn
				m, e := c.read()
				if e != nil || m.Method != "connect" {
					t.Error("missing connect")
					return
				}
				result := params{Session: "s1"}
				switch scenario {
				case "expired":
					zero := 0
					result.Expiry = &zero
				case "missing session":
					result.Session = ""
				}
				if e = c.send(message{ID: m.ID, Result: &result}); e != nil {
					t.Error(e)
					return
				}
				switch scenario {
				case "wrong session":
					_ = c.request("", "trickle", params{Session: "other", Candidate: &webrtc.ICECandidateInit{}})
				case "bad SDP":
					_ = c.request("3", "invite", params{Session: "s1", Offer: "broken"})
				}
			}))
			defer srv.Close()
			s := Signaling{URL: "wss" + srv.URL[5:], Token: "viewer", TLS: srv.Client().Transport.(*http.Transport).TLSClientConfig}
			e := s.View(ctx, "camera", "main", func(*webrtc.TrackRemote, *webrtc.RTPReceiver) { t.Error("unexpected media") })
			if e == nil || ctx.Err() != nil || scenario != "bad SDP" && !errors.Is(e, errProtocol) {
				t.Fatal(e)
			}
		})
	}
}
