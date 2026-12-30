# Replay requests and interleaved packets

The playback package implements parts of [Streaming 26.06 sections 6.2 through 6.6](https://www.onvif.org/specs/stream/ONVIF-Streaming-Spec.pdf). It uses the existing RTP parser. Run `go test -v ./playback` for the [in-memory RTSP exchange](../playback/reader_test.go). No external media process is involved.

1. Obtain the recording token and call Session.ReplayURI. Validate the returned destination. Your RTSP client handles authentication, DESCRIBE and SETUP. Preserve the SDP track references and the negotiated RTP channel numbers.
2. On the established connection call Play.Write with the aggregate control URI, session ID without timeout parameters and the next sequence number. Set Start to the seek time and Scale to 1 for normal playback. A positive scale of 2 requests double speed. A scale of -1 requests reverse playback. Supply an earlier End when using a bounded reverse range.
3. Give Consume the same stream, the channel map, the requested UTC time and a callback. It owns the stream and closes it when canceled or when the callback returns an error. For manual ownership use NewReader and Next. Keep any already buffered bytes. Use a single reader and serialize writes.

```go
func play(ctx context.Context, conn io.ReadWriteCloser, control, session string,
    next uint32, start time.Time, tracks map[byte]string,
    handle func(playback.Frame) error) error {
    request := playback.Play{Start: start, Scale: 1}
    if err := request.Write(conn, control, session, next); err != nil {
        conn.Close()
        return err
    }
    return playback.Consume(ctx, conn, tracks, start, handle)
}
```

Import `github.com/deepch/onvif/playback`. Give the initial write a deadline through the underlying transport. Map only RTP channels to encoding names such as H264, PCMU, PCMA, opus and vnd.onvif.metadata. Leave RTCP unmapped. For a response check Status and Headers, including CSeq and the actual negotiated scale. For a mapped RTP packet inspect Packet.Payload and Codec. Unmapped channels expose raw Body bytes. Audio stays encoded. Metadata packets are assembled into XML or gzip documents per channel and SSRC.

To change speed or seek, issue another PLAY with a new CSeq. Check Timing.CSeq against the low byte of the request number. The ONVIF 0xABAC header can be absent on continuation packets. Timing reports the UTC clock, clean point, recording gap, discontinuity and terminal flags. Use a reference within 68 years of the recording to select the NTP era. Unpaced mode requests Rate-Control no and only accepts scales 1 and -1.

The device decides which speeds and directions it supports. Reverse playback normally omits audio. The library does not reverse compressed frames, reorder GOPs, decode codecs, provide a playback clock, or change Diagnostics. Consume expects the underlying Close to unblock reads. Treat malformed framing as terminal and reopen the connection after a playback error.
