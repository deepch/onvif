# Native HTTPS and tunneled RTSP

[Uplink 26.06 sections 5.1.1.1 and 5.4.2](https://www.onvif.org/specs/srv/uplink/ONVIF-Uplink-Spec.pdf) describe the two layers. The outer connection uses a verified TLS server with HTTP/1.1 upgrade. The inner HTTP/2 connection carries the device services and optional RTSP traffic.

Use the [device and cloud example](uplink.md#device-and-cloud-roles) with an https URL for native h2c-reverse or wss for binary WebSocket transport. Both require the same authorization checks. The listener must allow HTTP/1.1 hijacking. The device does not follow redirects. Native upgrade headers are bounded and the handshake has a ten-second deadline.

For RTSP, mount a separate uplink.RTSPHandler per authorized device on the selected HTTP path. Its Serve callback reads decoded requests from an io.Reader and writes raw responses or interleaved frames to an io.Writer. Return promptly on EOF or cancellation. The handler waits up to ten seconds for a matching POST and permits at most 128 unmatched GET requests.

On the cloud side pass the accepted connection to uplink.OpenRTSP. Use an HTTP endpoint on that device and write each complete RTSP request or interleaved frame in one call. Close the returned stream on exit. The upload uses a large fixed content length and separately padded base64 messages. The write limit is 4 MiB. This is a byte tunnel. RTSP authentication, media selection, session keepalive, transport negotiation and codec handling remain with the RTSP peers. RFC 8441 extended CONNECT is outside this implementation.

Run `go test -race -v -run TestTunneledRTSP ./uplink` for the [loopback example](../uplink/native_test.go). It exchanges five OPTIONS transactions over each outer transport, closes the tunnel and verifies shutdown.
