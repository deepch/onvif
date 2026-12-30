# Device-initiated HTTP and live H.264

Use [v0.7.0](../README.md#use-the-library) with Go 1.26.0 or newer. The [v0.6.0 release](https://github.com/deepch/onvif/releases/tag/v0.6.0) includes generated [Uplink service bindings](../svc/uplink/) for device configuration. The reverse connection in [uplink](../uplink/), the signaling and media helpers in [rtc](../rtc/) and the [recording job helpers](../recording_job.go) were added after that release.

When both features are enabled, the device opens two independent outbound WSS connections. The first carries HTTP/2 requests from a cloud client back to the device. It can also use [native HTTPS](native-uplink.md) in place of WSS. The second carries signaling messages for a media session. A viewer also connects to the signaling service. The video travels over the negotiated WebRTC connection.

| Public ONVIF source | Scope |
|---|---|
| [Uplink 26.06](https://www.onvif.org/specs/srv/uplink/ONVIF-Uplink-Spec.pdf), sections 5.1–5.4 | HTTPS or WSS h2c-reverse, reverse HTTP/2, connection health, authentication and RTSP over HTTP |
| [WebRTC 26.06](https://www.onvif.org/specs/stream/ONVIF-WebRTC-Spec.pdf), sections 5 and 6 | webrtc.onvif.org, JSON-RPC 2.0, register, connect, invite, trickle and H.264 |
| [Core 26.06](https://www.onvif.org/specs/core/ONVIF-Core-Specification.pdf), section 9 | PullPoint event delivery and subscription cleanup |
| [Recording Control 26.06](https://www.onvif.org/specs/srv/rec/ONVIF-RecordingControl-Service-Spec.pdf), sections 5.18–5.19 | Change the mode of an existing recording job and check its actual state |

The [Profile V release candidate](https://www.onvif.org/profiles/profile-v/) and mandatory security add-on are available to eligible members. This implementation uses only the public specifications. These tests establish interoperability between local endpoints for the workflows below.

## Run the examples locally

From the repository root, run the following tests. They use ephemeral ports, a test certificate and an emulated device. They do not need a camera, external broker or ICE service.

```sh
go test -count=1 -v -run '^TestUplink' .
go test -count=1 -v ./rtc
```

[The camera fixture](../uplink_test.go) checks the inner HTTP version, token isolation, an event and unsubscribe, recording job transitions, multi-frame bodies, a canceled request on a reusable connection, reconnect and mutual TLS. [The video fixture](../rtc/signal_test.go) sends a black 16×16 H.264 sample over loopback ICE and checks receipt of an IDR packet. It also checks denied access, malformed signaling and re-registration.

## Device and cloud roles

Use the module imports `github.com/deepch/onvif` and `github.com/deepch/onvif/uplink`. The device supplies its own HTTP handler and token provider. Run one Device.Run loop per configured uplink. Bind that handler to the configured Uplink UserLevel. Expose only the authorized SOAP services. Never forward arbitrary destinations or expose a general-purpose administrative mux.

```go
func serveCamera(ctx context.Context, address string, services http.Handler,
    token func(context.Context) (string, error)) error {
    d := uplink.Device{URL: address, Token: token, Handler: services}
    return d.Run(ctx, nil)
}
```

Use a WSS address with a trusted server certificate. The library requires TLS 1.2 or newer and verifies the hostname. For mutual TLS set Device.TLS with the device certificate and key and omit Token. Require and verify client certificates on the TLS listener, then authorize the verified identity in the upgrade callback. For Bearer authentication the callback must verify the access token, expiry, audience and permissions. Never log tokens or SDP.

On the cloud side, install the following handler on a TLS listener supporting HTTP/1.1 upgrade. The application supplies the verifier, logical device service URL and a function that uses the session. HTTP requests stay on the accepted connection. The inner logical URL may use HTTP because the outer channel is already secured. The library does not open a new connection to the advertised hostname.

```go
func cloudHandler(endpoint string, verify func(*http.Request) bool,
    use func(context.Context, *onvif.Session) error,
    report func(error)) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        conn, err := uplink.Accept(w, r, verify)
        if err != nil {
            report(err)
            return
        }
        defer conn.Close()
        ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
        defer cancel()
        s, err := onvif.Open(onvif.Config{Endpoint: endpoint},
            onvif.WithHTTPClient(&http.Client{Transport: conn}))
        if err != nil {
            report(err)
            return
        }
        defer s.Close()
        if err = s.Connect(ctx); err == nil {
            err = use(ctx, s)
        }
        if err != nil {
            report(err)
        }
    })
}
```

The one-minute deadline bounds this example. The device reconnects when the handler returns and closes the socket. For a persistent connection, use an application lifetime context and explicit shutdown. The caller owns the upgraded connection. Close it when replacing a device session. Device.Run refreshes the token on each attempt and retries with increasing randomized delays capped at 30 seconds. HTTP/2 sends a health probe after 15 idle seconds and waits 10 seconds for a response. Device.Serve makes one attempt. Recreate subscriptions when a replacement connection arrives. Avoid replaying state changes after an ambiguous failure.

Use Session.WatchEvents as shown in [event recovery](coverage.md#event-recovery). For an authorized existing job the following callback starts recording and reads back the observed state. Pass false to request Idle. State may lag the requested mode.

```go
func setJob(ctx context.Context, s *onvif.Session, job string, active bool) error {
    if err := s.SetRecordingActive(ctx, job, active); err != nil {
        return err
    }
    state, err := s.RecordingJobState(ctx, job)
    if err == nil {
        fmt.Println(state.State)
    }
    return err
}
```

## WebRTC roles

Import `github.com/deepch/onvif/rtc`, `github.com/pion/webrtc/v4` and `github.com/pion/webrtc/v4/pkg/media`. Give the publisher and viewer separate rtc.Signaling values with a trusted WSS URL and their respective tokens. Registered receives the endpoint ID. Distribute the camera ID to authorized viewers out of band.

```go
func publish(ctx context.Context, signal rtc.Signaling, samples <-chan media.Sample,
    requestKeyframe func()) error {
    track, err := rtc.H264Track()
    if err != nil {
        return err
    }
    ctx, cancel := context.WithCancel(ctx)
    defer cancel()
    done := make(chan error, 1)
    go func() {
        done <- signal.Publish(ctx, "main", track, func(sender *webrtc.RTPSender) {
            go rtc.ReadFeedback(sender, requestKeyframe)
            requestKeyframe()
        })
    }()
    for {
        select {
        case err := <-done:
            return err
        case sample, ok := <-samples:
            if !ok {
                cancel()
                return <-done
            }
            if err := track.WriteSample(sample); err != nil {
                cancel()
                <-done
                return err
            }
        }
    }
}

func view(ctx context.Context, signal rtc.Signaling, cameraID string,
    consume func([]byte)) error {
    return signal.View(ctx, cameraID, "main",
        func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
            for {
                packet, _, err := track.ReadRTP()
                if err != nil {
                    return
                }
                consume(packet.Payload)
            }
        })
}
```

Pass a non-nil requestKeyframe callback that returns promptly. Supply paced Annex B samples with duration and parameter sets on keyframes. The viewer callback receives RTP payloads, which can contain partial or aggregated NAL units. The application handles depacketization, decoding and encoder response to PLI or FIR. MaintainPublisher re-registers after disconnect and can obtain a fresh token. Cancel the context to stop. Use an application deadline for all sessions.

A signaling service calls rtc.Accept once per authenticated upgrade with a server-assigned identity. Store each returned Endpoint only until it is paired or times out. Close unmatched endpoints. To start one session, call `rtc.Relay(ctx, device, viewer, iceServers, authorize)`. The callback must authorize the viewer, device, requested profile and connect token together. Relay owns both endpoints and closes them on exit. Supply trusted ICE servers for networks requiring STUN or TURN. Restrict addresses through Signaling.API when necessary. The local test permits only loopback candidates.

## Boundaries

- HTTPS and WSS support reverse HTTP/2. RTSP uses paired GET and POST streams. Extended CONNECT is unsupported. Each WebSocket message is limited to 1 MiB. HTTP bodies can span messages.
- Signaling supports independent pairs. It requires one registration per side per pair and an open signaling socket throughout playback. Concurrent viewers can share an encoded RTP source as described below. Session extension, renegotiation and adaptive bitrate control are unsupported. External TURN and passive TCP ICE have not been tested.
- Recording commands control an existing job on the device. The emulator verifies SOAP state transitions. It does not persist video or test remote storage uploads. Cloud configuration and renewal are documented [separately](coverage.md#cloud-and-storage).
- Identity provisioning, token issuance, role policy, session registry and media codecs belong to the embedding application. No commercial endpoint or physical camera was used.

## Concurrent pairs, audio and metadata

Use one rtc.Hub for multiple independent pairs. Set Hub.Authorize to check the viewer, device, profile and token. After rtc.Accept, register each device with Hub.Register using a lifetime context that survives the HTTP handler. Pass viewer endpoints to Hub.ServeViewer with a session deadline. An authorized viewer consumes one registration. Duplicate waiting IDs are rejected. Close endpoints yourself if registration fails. The application must bound pending registrations and choose their expiry.

Run `go test -race -v -run TestDuplexPairs ./rtc` for the [three-pair loopback example](../rtc/media_test.go). Signaling.Call takes rtc.Media with Video on the sending device and Peer on the viewer. For duplex audio, set Audio and Receive on both sides. Receive also handles incoming video. Branch on TrackRemote.Kind and read RTP until closure.

Create a track with rtc.AudioTrack using pcma, pcmu or opus. Both ends must supply compatible pre-encoded samples, durations and pacing. The G.711 clock is 8 kHz, the Opus clock is 48 kHz. No audio encoding, transcoding or echo suppression is provided. Handle feedback and cancellation as in the video example.

For [WebRTC 26.06 sections 6.6 and 6.7](https://www.onvif.org/specs/stream/ONVIF-WebRTC-Spec.pdf), set MetadataReady on the device and Metadata on the viewer. The viewer opens the negotiated vnd.onvif.metadata+gzip channel. The send callback takes one complete MetadataStream XML document. Supply metadata for the selected profile. The sender serializes documents and splits gzip output into ordered binary messages of at most 16 KiB. Section 6.7.2 allows fragmentation. The receiver streams fragments through one decoder per channel and checks the gzip trailer before delivering XML. A new message starting with the gzip signature and compression method (1f 8b 08) interrupts an incomplete document and starts recovery. Keep that prefix together at document boundaries. Text messages and multiple documents packed into a single message are rejected. Both compressed and expanded documents are limited to 4 MiB. Metadata callbacks should return promptly. EXI is unsupported.

Run `go test -race -count=1 ./rtc -run 'TestDuplexPairs|TestFragments'` for three independent loopback pairs, a large fragmented document, corrupt input and recovery. Each viewer needs a separate pair. The separate RTP test below uses a shared source and a local relay.

## Share one RTP source with several viewers

Feed ordered, already encoded packets from one camera track to a zero-value `rtc.RTPFanout` using `source.WriteRTP(packet)`. Use a separate source per track. Each viewer needs a separate authorized signaling pair, context and outgoing WebRTC track. The following function connects one H.264 viewer. Run it once per viewer with the same source, a unique registration and a deadline.

```go
func publishViewer(ctx context.Context, signal rtc.Signaling, source *rtc.RTPFanout, keyframe func()) error {
    return source.PublishH264(ctx, signal, "main", keyframe)
}
```

Import `context` and `github.com/deepch/onvif/rtc`. Supply a concurrency-safe keyframe request callback or nil. Keep sending parameter sets and periodic keyframes so new viewers can start. The outgoing track assigns the negotiated payload type and SSRC. Only forward extensions compatible with the receiver. The application controls the maximum number of viewers and cancels all viewer contexts when the source ends.

Each viewer receives private packet copies in a 64-packet queue. A full queue removes that viewer. Forward returns ErrSlowViewer after any outstanding write finishes. PublishH264 uses Forward internally and cancels that signaling pair on failure. Closing the peer must interrupt blocked network writes. Write errors and cancellation affect that viewer alone. There is no catch-up buffer, transcoding, bitrate adaptation or shared signaling session.

Run `go test -race -count=1 -run '^TestFanout' ./rtc` for the [loopback tests](../rtc/fanout_test.go). One test blocks a writer and verifies ordered delivery to a healthy viewer. The other forces two peer pairs through authenticated UDP TURN on loopback, checks matching H.264 payloads, disconnects one viewer and checks continued reception and allocation cleanup. It negotiates the test peers locally. External NAT traversal, public relays and TURN over TCP or TLS remain untested.

For a two-hour race run use `ONVIF_VIEWER_SOAK=1 go test -timeout 130m -race -v -count=1 -run '^TestLocalViewerSoak$' ./rtc`. Each cycle creates new connections and a local relay and repeats the slow writer test. The log shows heap after GC, goroutines and file descriptor counts every ten cycles. A descriptor count of -1 means the platform does not expose it. The [TLS subscription soak](virtual.md#reproduce-network-measurements) runs separately.

TURN allocations have a server-side lifetime. A peer can send a zero-lifetime refresh on close, but UDP delivery is not guaranteed. The loopback server grants six-second leases. `TestFanoutTURNLostClose` cuts incoming datagrams after media delivery and checks that outstanding allocations expire without shutting down the server. Normal teardown waits for both peers, verifies the fanout has no viewers left and checks the relay allocation count. The six-second setting is specific to the test server. An external relay may retain its allocation longer.
