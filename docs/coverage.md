# Camera SDK and interoperability

The client targets the [ONVIF 26.06 interfaces](https://www.onvif.org/profiles/specifications/). This guide records implemented workflows and test boundaries. No profile certification or hardware qualification is claimed.

| Client use case | Implemented | Outside the tested scope |
|---|---|---|
| [T](https://www.onvif.org/profiles/profile-t/) live video | Media2 or Media1 profiles, RTSP URI, JPEG retrieval, PTZ, imaging options, PullPoint. Browser playback with H.264 or H.265 and optional AAC-LC. | Browser HEVC support varies. No talkback, G.711 transcoding or comprehensive profile conformance run. |
| [G](https://www.onvif.org/profiles/profile-g/) recordings | Search scope, paged results, bounded token cleanup, replay URI, archive list and masked address in Diagnostics. | The consuming RTSP player must implement absolute time ranges and replay controls. No archive timeline player in the UI. |
| [M](https://www.onvif.org/profiles/profile-m/) metadata | Parse reassembled MetadataStream documents, typed analytics, PTZ and event fields, original XML, normalized topic paths, event gaps. | RTP metadata transport, vendor extension semantics and MQTT delivery require separate integration. |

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

The script generates H.264 and AAC, passes packets through the Go playback loop and sends the resulting frames to a mocked browser WebSocket. It checks 320, 480 and 640 pixel widths, decoded audio, reconnect, Stop during backoff, diagnostics and canceled edits. SOAP tests use local scripted cameras. Physical PTZ limits, slow devices, network loss and real RTSP servers require a separate authorized lab.
