# onvif

**English** · [Русский](docs/ru/README.md) · [简体中文](docs/zh/README.md) · [Español](docs/es/README.md) · [Português (Brasil)](docs/pt/README.md) · [Deutsch](docs/de/README.md) · [Français](docs/fr/README.md) · [हिन्दी](docs/hi/README.md) · [العربية](docs/ar/README.md) · [বাংলা](docs/bn/README.md) · [اردو](docs/ur/README.md)

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/onvif.svg)](https://pkg.go.dev/github.com/deepch/onvif)
[v0.7.0](https://github.com/deepch/onvif/releases/tag/v0.7.0) · [MIT](LICENSE)

A Go library for ONVIF cameras and access control. Use the SDK to discover devices, configure media, control PTZ, work with recordings and receive events. The optional local program provides a browser interface for camera diagnostics.

[Quick start](#quick-start) · [SDK](#use-the-library) · [Sessions](#session) · [Events](#events) · [API coverage](docs/coverage.md) · [UI](tools/ui) · [Tests](#local-tests)

**Version guide.** The table compares two published versions. For an exact match to your binary, see the [v0.7.0 release notes](https://github.com/deepch/onvif/releases/tag/v0.7.0) and [API matrix](https://github.com/deepch/onvif/blob/v0.7.0/docs/coverage.md). This page follows `main`.

| Available in v0.6.0 | Added in v0.7.0 |
|---|---|
| Media profiles, RTSP URIs, snapshots and continuous PTZ | UDP and HTTP transport selection, absolute PTZ and additional replay codecs in Diagnostics |
| Recording search, replay URIs, PullPoint and metadata assembly | Archived event search, recording job control, analytics and MQTT events |
| Generated access control and Uplink SOAP calls | Paged access resources, door commands, cloud and storage HTTP clients, reverse WSS and WebRTC video |

<p align="center">
  <img src="doc/img/devices.png" alt="Local virtual camera with a snapshot, video and motion events" width="96%">
</p>
<p align="center">
  <img src="doc/img/live.png" alt="Live H.264 playback" width="48%">
  &nbsp;
  <img src="doc/img/section.png" alt="Media2 service" width="48%">
</p>

Observatory is a local virtual camera showing a synthetic landscape.

- Generated bindings for the ONVIF 26.06 WSDL set: 614 service operations and 13 notification operations.
- One session: `Open`, `Connect`, cached profiles, stream URIs, Media2 with a Media fallback.
- WS-Discovery on a socket you pass in, and pull-point events.
- `onvif-ui`: a local program in [`tools/ui`](tools/ui) for macOS, Windows, and Linux.
  - Search the local network, or open a host by address.
  - A still of the main profile next to the device list.
  - Live H.264 and H.265 in the browser. AAC-LC audio is opt-in.
  - Square PTZ buttons, zoom, and the camera's presets on the picture.
  - One section per service from `GetServices`, with profile data and a video encoder editor. The editor keeps the current codec, verifies camera limits and reads back confirmed changes. See [workflow limits](docs/coverage.md).
  - Live events, a debug log of the SOAP calls, and a full test with a report.
- Pure Go. The release builds use `CGO_ENABLED=0`.

| Guide | Library |
|---|---|
| [Quick start](#quick-start) | [Session](#session) · [Responses](#responses) · [Profiles](#profiles) · [Discovery](#discovery) · [Events](#events) |

See [Client profile matrix, transport options, access control, MQTT and cloud workflows](docs/coverage.md) for camera information, bounded PTZ moves, snapshots, recording search, replay URIs, metadata and event recovery.

**Diagnostics** compares capabilities against a baseline kept in this tab. The summary export includes only flags and counts. Select a UTC time in **Recording archive** and press **Play archive** for recorded video. **Watch profile metadata** shows event topics and analytics counts from a live RTSP track. Image edits require confirmation, validate the selected value against each source and apply once per shared source. A batch stops on the first write failure and shows how many writes succeeded. Check the camera before retrying. For two to eight cameras, use **Multiple cameras** in Diagnostics. Add each camera separately, preview the selected setting and confirm within one minute. Check the per-camera readback results. Partial changes cannot be rolled back automatically. Full reports and raw event XML can still contain identifying information.

## Device-initiated connections

The library implements public parts of [ONVIF Uplink and WebRTC 26.06](docs/uplink.md). A camera can connect to a cloud endpoint over WSS or [native HTTPS](docs/native-uplink.md) and serve HTTP/2 requests back through that connection. A separate signaling connection negotiates H.264 media, optional duplex encoded audio and gzip metadata. [Share one RTP source with multiple viewers](docs/uplink.md#share-one-rtp-source-with-several-viewers) using one authorized signaling pair per viewer. The examples below run on loopback with temporary credentials.

```sh
go test -count=1 -v -run '^TestUplink' .
go test -count=1 -v -run 'TestVideoExchange|TestPublisherReconnect|TestDuplexPairs|TestFanout' ./rtc
```

The first command exercises service discovery, motion events, recording job control, cancellation and reconnection. The second tests signaling, concurrent viewers, slow consumers and a local UDP TURN relay. These checks cover selected public operations. The Profile V release candidate and its security add-on have additional requirements.

See the [virtual camera](docs/virtual.md) for a loopback SOAP and RTSP demo, session recovery and capability checks. See [replay controls](docs/playback.md) for playback speed, direction and interleaved audio and metadata.

## Quick start

### Run the program

Download the archive for your system from [Releases](https://github.com/deepch/onvif/releases), unpack it, and run it.

| System | Archive |
|---|---|
| macOS, arm64 | `onvif-ui_<version>_darwin_arm64.tar.gz` |
| macOS, amd64 | `onvif-ui_<version>_darwin_amd64.tar.gz` |
| Linux | `onvif-ui_<version>_linux_amd64.tar.gz`, `_linux_arm64`, `_linux_arm` |
| Windows | `onvif-ui_<version>_windows_amd64.zip`, `_windows_arm64.zip` |

```
./onvif-ui
http://127.0.0.1:8787
```

Open the printed address. Enter the camera login, press **Search**, and pick a camera. To open a camera by address, type it, for example `127.0.0.1:8080`, and press **Open**. The program listens on loopback only. `-addr` picks another loopback port. Ctrl+C stops it.

The last search results and the last login a camera accepted are saved on this computer, in `onvif-ui/saved.json` under the user config directory (for example `~/Library/Application Support` on macOS), with mode 0600. The next start fills them in, the password as dots, and opens that camera, so its still shows without a click. Only a page on the loopback address can read them back. `-saved ""` turns saving off.

On macOS, a downloaded binary may be quarantined. `xattr -d com.apple.quarantine onvif-ui` clears it.

### Mac app

The current release includes macOS tar archives. To create a local DMG, use the build command below and drag ONVIF to Applications. ONVIF opens the program in a window sized to the screen: it starts `onvif-ui` on 127.0.0.1:8787 and stops it when you quit. If something already listens on that address, the window shows it and leaves it running. The app is signed ad hoc and not notarized, so the first launch can need a right-click and **Open**.

To build it yourself, with Xcode command line tools and a darwin `onvif-ui` binary:

```
tools/app/build.sh -v 0.0.0-dev -ui path/to/onvif-ui -o dist -dmg
```

### Run from source

Go 1.26.0 or newer.

```
git clone https://github.com/deepch/onvif
cd onvif/tools/ui
go run .
```

A static binary:

```
cd tools/ui
CGO_ENABLED=0 go build -o onvif-ui .
```

### Use the library

To use v0.7.0, run this inside your Go module.

```
go get github.com/deepch/onvif@v0.7.0
```

To test the development branch, use the following command. Go records the resolved revision in your module.

```sh
go get github.com/deepch/onvif@main
```

Changes between releases are listed in [CHANGELOG.md](CHANGELOG.md).

The license is MIT.

## Session

`Open` stores the device endpoint and does not dial. `Connect` authenticates when the device asks, then binds the service addresses from `GetServices`. Empty credentials stay anonymous.

```go
session, err := onvif.Open(onvif.Config{
    Endpoint: endpoint,
    Username: username,
    Password: password,
})
if err != nil {
    return err
}
defer session.Close()
if err := session.Connect(ctx); err != nil {
    return err
}
```

Runnable `Example` functions in [example_test.go](example_test.go) show `Connect`, `GetDeviceInformation` through the session, transport selection, MQTT payload parsing, profiles and a snapshot, one pulled event, and PTZ status and presets. `go test` runs them against a scripted camera on loopback. They do not dial a camera and do not bind UDP 3702.

`examples/connect` reads `-addr`, `-username`, and `-password`, calls `Open` and `Connect`, and prints the bound services, the cached profiles, and one stream URI.

## Responses

A reply whose SOAP Body holds another element than the operation's WSDL output element fails with `ErrUnexpectedResponse`, instead of decoding into an empty value. Only the local name is compared, so a camera that answers in another spelling of the namespace still works. The operation name followed by `Response` is accepted as well; it differs from the WSDL output only for media2 `SetEQPreset`, whose output the WSDL names `SetEQPresetConfigurationResponse`. `errors.As` with `*onvif.UnexpectedResponseError` gives the operation, the expected element, and the element that arrived. A SOAP fault is still a `*onvif.Fault`. `WithoutResponseCheck` turns the check off for a session, and `onvif.Unchecked(session)` for the calls made through it. The device clock read in `Connect` stays best effort: a misnamed answer there leaves the time unknown and does not fail `Connect`.

Every SOAP response body is capped at 4 MiB (`DefaultMaxResponseSize`), also on the authentication ladder. `WithMaxResponseSize` sets another cap; `math.MaxInt64` sets none. A longer body fails with `ErrResponseTooLarge`, or with an `*onvif.HTTPStatusError` when the status is 400 or higher. The decoder's caps of 65,536 elements and depth 64 still apply to every reply, whatever the size cap.

`WithResponseBody` hands the raw response to a function before it is decoded, without wrapping the HTTP transport:

```go
ctx = onvif.WithResponseBody(ctx, func(body []byte) {
    log.Printf("response size %d bytes", len(body)) // raw XML can contain secrets
})
info, err := device.GetDeviceInformation(ctx, session, device.GetDeviceInformationRequest{})
if errors.Is(err, onvif.ErrUnexpectedResponse) {
    // inspect a redacted copy if needed
}
```

A PasswordDigest request carries a `wsu:Timestamp` with Created and Expires. `WithoutTimestamp` leaves it out for a camera that rejects it; the UsernameToken and its digest stay the same.

Redirects stay on the scheme and host they came from, so credentials do not leave the configured hosts. A client given with `WithHTTPClient` keeps its transport, timeout, and `CheckRedirect`. That `CheckRedirect` runs after the session rule, so it can refuse more, for example every redirect with `http.ErrUseLastResponse`, but cannot follow one to another host.

```go
session, err := onvif.Open(cfg,
    onvif.WithHTTPClient(client),
    onvif.WithMaxResponseSize(1<<20),
    onvif.WithoutTimestamp(),
)
```

## Profiles

`Profiles` fetches the media list once and caches it. A later `Profiles` call does not send `GetProfiles`. `RefreshProfiles` fetches again. `Stream` asks `GetStreamUri` for a profile the caller already has.

Media2 (`http://www.onvif.org/ver20/media/wsdl`) is used when that namespace is bound. If Media2 is absent or GetProfiles returns ErrActionNotSupported, the facade tries Media (`http://www.onvif.org/ver10/media/wsdl`). A token stays on the service that issued it.

Use `session.StreamWithTransport(ctx, profile, onvif.TransportUDP)` to request a unicast UDP stream URI. Configure the receiving player for the same transport. `TransportHTTP` selects RTSP over HTTP. The default `Stream` method retains TCP. See [transport and replay](docs/coverage.md#transport-and-replay) for Media1 and Media2 mappings.

## Discovery

`Discover.Probe` is the public discovery call. It uses a packet connection the caller supplies. The subnet sweep stays off unless the caller sets it.

```go
conn, err := net.ListenPacket("udp4", ":0")
if err != nil {
    return err
}
defer conn.Close()

devices, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{})
```

`examples/discover` is that call. It does not bind UDP 3702.

## Events

Events are an explicit pull-point: create, pull, renew, unsubscribe. `Connect` does not subscribe.

```go
sub, err := onvif.NewSubscription(session, onvif.SubscriptionConfig{
    Endpoint: eventXAddr,
})
if err != nil {
    return err
}
if _, err := sub.Create(ctx); err != nil {
    return err
}
defer func() {
    cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
    defer cancel()
    if err := sub.Unsubscribe(cleanup); err != nil {
        log.Printf("subscription cleanup failed")
    }
}()
if _, err := sub.Pull(ctx); err != nil {
    return err
}
if err := sub.Renew(ctx); err != nil {
    return err
}
```

`examples/events` runs that sequence on a connected session.

Each `PullResult.Notifications` entry has the topic, the `tt:Message` time, `PropertyOperation`, the `Source`, `Key`, and `Data` items, and the raw `NotificationMessage` XML as the camera sent it.

## Local tests

From the repository root, run the SDK examples and the virtual camera test. For a one-minute demo, run the second command and copy the printed SOAP URL into **Open** in the UI. Leave the login blank. The RTSP fixture provides two seconds of H.264 over TCP. Start a fresh demo if the endpoint expires. For details, see [virtual cameras](docs/virtual.md).

```sh
go test -count=1 -run '^Example|^TestLoopbackCamera$' . ./virtual
ONVIF_DEMO=1 go test -count=1 -v -run '^TestLoopbackCamera$' ./virtual
```

The UI is a separate module. Start it in another terminal with `(cd tools/ui && go run . -saved "")`. If port 8787 is occupied, add `-addr 127.0.0.1:8788`. The SDK returns media URIs. For a browser relay, see [RTSPtoWeb](https://github.com/deepch/RTSPtoWeb) or [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC).

## Translations

The guides use v0.7.0 for installation. See [the changelog](CHANGELOG.md) for later changes.

- [English](README.md)
- [German](docs/de/README.md)
- [Simplified Chinese](docs/zh/README.md)
- [Hindi](docs/hi/README.md)
- [Spanish](docs/es/README.md)
- [French](docs/fr/README.md)
- [Arabic](docs/ar/README.md)
- [Bengali](docs/bn/README.md)
- [Brazilian Portuguese](docs/pt/README.md)
- [Russian](docs/ru/README.md)
- [Urdu](docs/ur/README.md)
