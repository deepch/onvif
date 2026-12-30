# Camera SDK and interoperability

The client targets the [ONVIF 26.06 interfaces](https://www.onvif.org/profiles/specifications/). This guide records implemented workflows and test boundaries. No profile certification or hardware qualification is claimed.

## Version and scope

This matrix describes `main`. For [v0.6.0](https://github.com/deepch/onvif/releases/tag/v0.6.0), use the [release matrix](https://github.com/deepch/onvif/blob/v0.6.0/docs/coverage.md). The root SDK requests media URIs and controls devices. Diagnostics opens RTSP connections and renders video. The separate `rtc` and `uplink` packages handle device-initiated connections.

## Client requirements and evidence

This is a selection of client requirements from the [ONVIF comparison workbook v2.7](https://www.onvif.org/wp-content/uploads/2026/12/onvif-profile-feature-overview-v2-7.xlsx) dated 23 December 2026. M means mandatory and C means conditional when the relevant functionality is supported. A tested operation covers only the scenario shown. Consult each linked specification for the complete conditions and alternatives. All six current workbook profiles require Digest and service capability queries.

| Client | M examples | C examples | Implemented and exercised locally | Remaining limits |
|---|---|---|---|---|
| [T 1.0](https://www.onvif.org/wp-content/uploads/2018/09/ONVIF_Profile_T_Specification_v1-0.pdf) | H.264 and H.265, encoder and imaging settings, absolute and continuous PTZ, PullPoint, motion and tampering | Audio, PTZ presets, relays | Media1 and Media2 URI selection, encoder readback, generic PTZ moves, event subscription, Diagnostics playback | Browser HEVC support varies. Alarm semantics and talkback need separate verification. |
| [G 1.1](https://www.onvif.org/wp-content/uploads/2025/11/ONVIF-Profile-G-Specification-v1-1.pdf) | Recording and event search, replay of H.264, MPEG-4 Part 2 and MJPEG | Recording control and configurable timeout | Paged searches, EndSearch on failure, existing job activation and state readback, UTC PLAY with onvif-replay, JPEG output from RTP fixtures | Diagnostics plays forward video only. [SDK replay](playback.md) exposes encoded audio, RTP timing and speed requests. Reverse support depends on the device. |
| [M 1.1](https://www.onvif.org/wp-content/uploads/2024/04/onvif-profile-m-specification-v1-1.pdf) | Supported metadata, ready profile and metadata reception | MQTT, rule processing, video | SupportedMetadata, Analytics, XML and gzip assembly, PullPoint, broker configuration and JSON delivery | No EXI, RTP reordering or comprehensive object classification tests. |
| [S 1.3](https://www.onvif.org/wp-content/uploads/2019/12/ONVIF_Profile_-S_Specification_v1-3.pdf) | Media1 streaming and MJPEG | H.264 and PTZ | URI selection, MJPEG packet decoding and PTZ | Legacy profile removed from v2.7. [Deprecation timetable](https://www.onvif.org/profiles/profile-s/). |
| [A 1.0](https://www.onvif.org/wp-content/uploads/2017/06/ONVIF_Profile_A_Specification_v1-0.pdf) | Access profiles, credentials, schedules and change events | Special days and anti-passback reset | Paged inventory, profile and schedule writes | Credential writes and change-event semantics need device validation. |
| [C 1.0](https://www.onvif.org/wp-content/uploads/2017/01/2013_12_ONVIF_Profile_C_Specification_v1-0.pdf) | Doors, points, areas, door control and access decisions | External authorization events, duress | Inventory, state reads, lock, unlock, timed access and explicit authorization | No end-to-end controller or area-state verification. |
| [D 1.0](https://www.onvif.org/wp-content/uploads/2021/06/onvif-profile-d-specification-v1-0.pdf) | Door and point state, decisions and door configuration events | Credential lists and door management | Door and access point requests against SOAP fixtures | No peripheral hardware or complete notification sequence. |

Run `python3 tools/check_profiles.py` from the repository root with Go and FFmpeg installed. Pass letters to select scenarios, for example `python3 tools/check_profiles.py T G M S`. The script runs selected tests across the SDK, Diagnostics and MQTT modules and fails on skips or missing tests. Run `go test -count=1 -run TestUplink .` and `go test -count=1 ./rtc` separately for the [device and cloud roles](uplink.md). It checks selected client workflows. Only the [ONVIF product register](https://www.onvif.org/conformant-products/) establishes listed product conformance.

### Transport and replay

`Session.StreamWithTransport` and `Session.ReplayWithTransport` return URIs. The existing Stream and ReplayURI methods retain TCP defaults. In Diagnostics choose the transport before opening video, metadata or an archive. The main preview is unchanged.

| Option | Media1 and replay | Media2 | Diagnostics reader |
|---|---|---|---|
| TransportTCP | RTSP | RTSP | Interleaved TCP |
| TransportUDP | UDP | RtspUnicast | RTP/UDP unicast |
| TransportHTTP | HTTP | RtspOverHttp | RTSP and RTP tunneled over HTTP |

T and M accept UDP or HTTP tunneling. TestMetadataTransports receives actual metadata packets over all three transports. TestLegacyVideo decodes synthetic RTP frames. MJPEG uses RFC 2435 with standard Huffman tables. MPEG-4 Part 2 needs a trusted FFmpeg executable on PATH. It reads a local pipe and emits JPEG frames. H.264 and H.265 use the existing browser media pipeline.

For an established interleaved RTSP session, see [replay control and packet handling](playback.md).

AbsoluteMove uses generic pan and tilt coordinates from -1 to 1 and zoom from 0 to 1. Check advertised position spaces first. FindEvents accepts a bounded interval in either direction, a search scope, an event filter, a start-state flag and a limit of 1 to 1000. Both archive searches can return partial results with an error.

### MQTT and physical access

Use EventBrokers, ConfigureBroker and RemoveBroker for camera-side configuration. Check the broker destination before sending credentials. To receive [Core section 9.12.6](https://www.onvif.org/specs/core/ONVIF-Core-Specification.pdf) JSON events independently, run `cd tools/mqtt` then `go run . -broker ssl://broker.example:8883 -prefix gate`. The command subscribes to gate/onvif-ej/# and reads MQTT_USERNAME and MQTT_PASSWORD only for ssl or wss. It exits on connection loss. Topic paths may identify people or devices. ParseMQTTEvent preserves nested JSON values.

Doors, AccessPoints, Areas, AccessProfiles, Credentials and Schedules follow opaque page references and accept limits from 1 to 10000. List errors can return partial data. Use DoorState and AccessPointState for current state. LockDoor, UnlockDoor, AccessDoor, ExternalAuthorization and the Set methods change physical access or stored policy. Only invoke them for authorized targets. Tests use loopback services.

### Cloud and storage

The cloud package follows the public 25.12 [Cloud Integration](https://www.onvif.org/yaml/cloudintegration.yaml) and [Storage Configuration Renewal](https://www.onvif.org/yaml/storagerenewal.yaml) OpenAPI files. Give cloud.Client an HTTPS BaseURL and an authenticated HTTP client per service. It refuses redirects and caps replies at 1 MiB. StartDeviceSharing, DeviceSharingCompleted, AvailableFWImages and RenewStorage have local TLS tests. Keep returned temporary credentials private, validate storage destinations separately and schedule renewal before expiration. Authentication provisioning, firmware installation and storage uploads remain application responsibilities. [Profile V RC2](https://www.onvif.org/profiles/profile-v/) and its member-only security add-on are outside the public matrix. The cloud checks exercise only the four published HTTP operations. See [Uplink and WebRTC](uplink.md) for separate checks of reverse HTTP/2, live video, event delivery and recording control.

The generator consumes 25 service WSDLs. Its 614 service operations and 13 notification operations include low-level calls that can alter camera state. The UI full test restricts operations to selected reads. Test doubles do not prove that a particular camera implements an operation it advertises.

## Connection policy

Keep credential and destination policy separate. By default the SDK can contact advertised HTTP destinations anonymously. WithDestinationPolicy runs before SOAP, image requests and redirects. A custom predicate should check scheme, host, userinfo and permitted ports. An application accepting arbitrary endpoints should also restrict dialing at the transport layer. Address validation alone does not pin DNS. The UI restricts calls to the camera hostname and disallows HTTPS to HTTP downgrade for SOAP and snapshots. RTSP credentials are only added for the same hostname. Each session has a separate TLS configuration. A separate NVR host requires a deliberate application policy.

```go
cfg := onvif.Config{Endpoint: endpoint}
base, err := url.Parse(cfg.Endpoint)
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

Reconnect retries Connect with backoff and refreshes the service map. It never retries movements or configuration writes. A successful Connect invalidates cached profiles. If a concurrent read returns ErrServicesChanged, request a new list. WithProfileLimit limits the returned list after decoding. WithMaxResponseSize limits SOAP bytes. WithSnapshotLimit can only lower the 8 MiB cap. A Content-Type is a hint. Decode and validate the image in applications that require a specific format or pixel limit.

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

Run the checks from the repository root with Go 1.26 or newer. The svc test generates twice in a temporary directory. The profile checks require FFmpeg.

```sh
for dir in . tools/gen tools/ui tools/mqtt; do
    (cd "$dir" && go vet ./... && go test ./... && go test -race ./...) || exit 1
done
python3 tools/check_profiles.py
```

For the browser test, install a compatible browser and FFmpeg, install playwright-core 1.66.1 outside the checkout and run the following in tools/ui.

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

## Repeat the compatibility checks

```sh
go test -count=1 -v -run '^Example|^TestAPIEntries$|^TestSnapshotOperations$' .
ONVIF_API_BASE=latest go test -count=1 -v -run '^TestReleaseAPI$' .
ONVIF_SPEC_CHECK=1 go test -count=1 -v -run '^TestPublicSpecifications$' .
```

The [executable examples](../example_test.go) include discovery, events, snapshots, transport selection and RTP metadata across sequence wrap. The ordinary suite runs these examples and offline fixtures. Live checks are opt-in so a network outage cannot break offline builds.

The [API check](../release_api_test.go) resolves the latest module through Go or accepts an explicit tag such as `ONVIF_API_BASE=v0.6.0`. It reads compiler exports for both trees with workspace mode disabled. It flags missing or changed public declarations, constants, exported struct fields and tags, and value and pointer methods. New package symbols are allowed. Parameter renames and added fields can require manual review. This compares the current build platform and excludes commands and internal packages. It cannot verify behavior or every downstream build.

The [specification check](../public_specs_test.go) compares [release history](https://www.onvif.org/profiles/specifications/specification-history/) with [the pinned version](../spec/VERSION), both public cloud YAML versions with 25.12 and the listed service WSDLs with local namespaces, port types and operation names. The baseline has 25 services and 614 operations. Network or page-format errors also fail this check. Review schema changes, profile workbooks and normative PDF text separately. The check never updates the snapshot.
