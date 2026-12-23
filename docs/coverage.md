# Camera SDK and interoperability

The client targets the [ONVIF 26.06 interfaces](https://www.onvif.org/profiles/specifications/). This guide records implemented workflows and test boundaries. No profile certification or hardware qualification is claimed.

| Client use case | Implemented | Outside the tested scope |
|---|---|---|
| [T](https://www.onvif.org/profiles/profile-t/) live video | Media2 or Media1 profiles, RTSP URI, JPEG retrieval, PTZ, imaging options, confirmed multi-camera imaging edits, current-codec encoder updates with readback, PullPoint. Browser playback with H.264 or H.265 and optional AAC-LC. | Browser HEVC support varies. No talkback, G.711 transcoding or comprehensive profile conformance run. |
| [G](https://www.onvif.org/profiles/profile-g/) recordings | Search scope, paged results, bounded token cleanup, replay URI, archive list, masked address and UTC playback over RTSP/TCP in Diagnostics. | Forward H.264/H.265 video at normal speed with increasing timestamps. No reverse, audio, B-frame reordering or speed controls. |
| [M](https://www.onvif.org/profiles/profile-m/) metadata | Read live ONVIF metadata over interleaved RTSP, assemble ordered XML or gzip RTP payloads, parse MetadataStream documents, typed analytics, PTZ and event fields, original XML, normalized topic paths, event gaps. | EXI, RTP reordering, vendor extension semantics and MQTT delivery require separate integration. |

The generator consumes 25 service WSDLs. Its 614 service operations and 13 notification operations include low-level calls that can alter camera state. The UI full test restricts operations to selected reads. Test doubles do not prove that a particular camera implements an operation it advertises.

## Connection policy

Keep credential and destination policy separate. By default the SDK can contact advertised HTTP destinations anonymously. WithDestinationPolicy runs before SOAP, image requests and redirects. A custom predicate should check scheme, host, userinfo and permitted ports. An application accepting arbitrary endpoints should also restrict dialing at the transport layer. Address validation alone does not pin DNS. The UI restricts calls to the camera hostname and disallows HTTPS to HTTP downgrade for SOAP and snapshots. RTSP credentials are only added for the same hostname. Each session has a separate TLS configuration. A separate NVR host requires a deliberate application policy.

```go
base, err := url.Parse(endpoint)
if err != nil {
    return err
}
s, err := onvif.Open(cfg,
    onvif.WithProfileLimit(16),
    onvif.WithSnapshotLimit(2<<20),
    onvif.WithDestinationPolicy(func(u *url.URL) bool {
        return u.User == nil && u.Scheme == base.Scheme &&
            strings.EqualFold(u.Host, base.Host)
    }))
if err != nil {
    return err
}
defer s.Close()
if err := s.Reconnect(ctx, 3); err != nil {
    return err
}
```

Set cfg.Endpoint to endpoint. Reconnect retries Connect with backoff and refreshes the service map. It never retries movements or configuration writes. A successful Connect invalidates cached profiles. If a concurrent read returns ErrServicesChanged, request a new list. WithProfileLimit limits the returned list after decoding. WithMaxResponseSize limits SOAP bytes. WithSnapshotLimit can only lower the 8 MiB cap. A Content-Type is a hint. Decode and validate the image in applications that require a specific format or pixel limit.

## Camera operations

- Information reads manufacturer, model, serial, hardware ID and firmware. Treat these values as identifying information.
- Profiles and RefreshProfiles keep tokens tied to their issuer. Stream and SnapshotURI can return credential-bearing URLs. SnapshotForProfile requests and downloads a fresh image. Test failures with errors.Is against ErrEmptySnapshotURI, ErrInvalidSnapshotURI, ErrDestination, ErrNotImage and ErrSnapshotTooLarge.
- Move takes a profile token, pan, tilt and zoom in [-1,1] and a whole-second timeout from 1 to 60. Check supported ranges on the device before moving. Use Stop with a fresh short deadline after cancellation. Presets returns a token/name map. GotoPresetWithPresets returns the same map used to validate the requested token, including on ErrUnknownPreset.
- Recordings(ctx, schema.SearchScope{}, 100) retrieves up to 100 matches. The search budget is one minute. EndSearch gets a separate three-second cleanup budget. Inspect partial results and the error together. ReplayURI takes a recording token. Apply a destination policy before dialing the returned URI.
- ParseMetadata accepts one complete XML document. Inspect Issues and keep Raw private. NormalizedTopic removes prefixes only. Use Topic or Raw to distinguish vendor namespaces.

## Archive and metadata in Diagnostics

Use **Recording archive → Find recordings**, choose a UTC time inside the recording and select **Play archive**. Changing the time and pressing Play archive again opens a fresh session. The client sends PLAY with an absolute clock range at whole-second precision and the ONVIF replay requirement. Use **Stop track** or close Diagnostics to disconnect. The player uses a separate socket from live view. A camera may limit simultaneous sessions.

**Watch profile metadata** reads the selected live profile and shows event topic paths and analytics, PTZ and decode counts. It requires a metadata track in the SDP. The UI never submits a browser-provided stream address to the dialer. The new readers require the camera hostname and pin subsequent dials to the same host and port.

In the SDK, keep a separate zero-value MetadataAssembler for each SSRC. Push each ordered RTP sequence number, marker bit and payload. The marker closes a document. On ErrMetadataGap the reader discards the damaged document through the next marker. Both compressed and uncompressed XML have a 4 MiB limit. Full XML is available to the SDK caller. The UI sends only summaries.

## Event recovery

```go
return s.WatchEvents(ctx, onvif.SubscriptionConfig{}, func(batch onvif.PullResult) error {
    if batch.Gap {
        // Refresh application state after a missing interval.
    }
    for _, n := range batch.Notifications {
        consume(n.NormalizedTopic(), n.Time, n.Data)
    }
    return nil
})
```

The callback runs synchronously. Return an error to end the watcher and allow up to three seconds for cleanup. Use one reader. For manual lifecycle control, use Create, PullWithRenewal and Unsubscribe. Plain Pull remains available for applications that schedule Renew themselves. Explicitly cancel long-lived contexts before closing the session. A discovery caller owns the packet socket and must reset its read deadline before unrelated use.

## Local verification

Run vet, tests and race tests separately in the root, tools/gen and tools/ui. The svc test generates twice in a temporary directory. For the browser test, install Chrome and FFmpeg, install playwright-core 1.66.1 outside the checkout and run the following in tools/ui.

```sh
NODE_PATH=/path/to/node_modules sh testdata/codec.sh
```

The script generates H.264 and AAC, passes packets through the Go playback loop and sends the resulting frames to a mocked browser WebSocket. It checks 320, 480 and 640 pixel widths, decoded audio, reconnect, Stop during backoff, diagnostics and canceled edits. An additional Chrome test uses a loopback SOAP camera, an RTSP server carrying FFmpeg footage and split metadata packets, and the actual UI WebSocket. It verifies the requested UTC range, video decoding and a normalized event topic. Physical PTZ limits, slow devices, network loss and real RTSP servers require a separate authorized lab.

## Multiple cameras

In Diagnostics, expand Multiple cameras and add the active profile. Close the dialog, connect another camera and repeat. The local process keeps up to eight separate authenticated sessions for ten minutes. Clear the selection when done. A second tab cannot reuse the selection without its random owner key. Cameras need distinct addresses and serial numbers. Use a trusted network and verified HTTPS. Serial numbers help detect changes but cannot authenticate an HTTP device.

Preview one brightness, contrast or sharpness value across all selected sources. Review each host, source, current value and range. Confirmation consumes a one-minute preview. All serials, profile mappings, limits and values are read again before writing. A failed preflight prevents all writes. Writes run sequentially with immediate readback and stop on the first failure. There is no distributed transaction or rollback. Other clients can still change settings during the operation. Inspect unverified cameras before retrying. Chrome exercises cancellation and confirmation with two loopback cameras.

## Video encoders

Open Media or Media2, select a profile and review its encoder token. The editor keeps the current codec. Resolution, frame rate, bitrate and GOP length changes require matching options on the selected configuration. The server checks the connection generation, refreshes the profile mapping and options, then reads the encoder back before reporting success. A zero value keeps the previous setting. Media1 uses integer rates and persistent writes. Media2 checks exact frame rates within an advertised option set. Shared encoder tokens can affect other profiles.

The local suite covers a Media1 caller fixture and a Media2 SOAP emulator with Chrome, including cancellation, unsupported options, stale targets and a device that silently ignores a write. Re-read before retrying any failed write. Physical persistence across reboot, delayed application and vendor extensions remain unverified.
