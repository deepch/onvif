# Architecture

Decisions for `github.com/deepch/onvif`. This revision implements the SOAP codec, generated bindings, discovery, authentication, the media facade, pull-point events, snapshots, and the session profile cache.

## Language and module

The module path is `github.com/deepch/onvif`. The license is MIT, in `LICENSE`. The Go version is 1.26.0. The root SOAP package uses the standard library. The optional `uplink` and `rtc` packages use external WebSocket, HTTP/2 and WebRTC modules. See [device-initiated connections](docs/uplink.md). The generator lives in `tools/gen` as its own module, so generator dependencies never enter the library module.

The library is one module and one root import path, `github.com/deepch/onvif`. Packages under that path, including `svc/<service>`, belong to this module. There is no second library module.

The library does not use cgo. It builds with `CGO_ENABLED=0`.

TLS verification stays on unless the caller passes a config that disables it. The default transport verifies certificates. The WSS dialer always requires certificate and hostname verification.

Source, comments and errors use English. Localized guides live under docs.

There is no CLI in this module.

`tools/ui` is a developer program in its own module. It may depend on `github.com/deepch/vdk`. `tools/ui` uses only the public library API; it imports no `internal` package and relies on the session for routing.

## What a complete client is

A complete client is generated bindings for every operation in the ONVIF 26.06 WSDL set (25 service files, 614 portType operations, plus 13 notification portType operations) plus a hand-written runtime. Profile conformance is a slice of that surface, not a second implementation.

Profiles in scope are S, G, T, C, A, D, and M. Q is deprecated. Profile V stays out until ONVIF publishes it. Cloud Integration and storage-renewal YAML stay out of this module until they are read. Deprecated device operations may be generated later and are not required.

## Packages

| Path | Role |
| --- | --- |
| `onvif` | Public facade: `Session`, `Discover`, `Media`, `Subscription`, `Report`, the `Operation`, `Caller`, and `Fault` types, and sentinel errors. |
| `svc/<service>` | Generated clients, one package per WSDL file. |
| `schema` | Generated types for the `tt` namespace (`http://www.onvif.org/ver10/schema`). |
| `internal/soap` | SOAP encoding, decoding, faults, and the HTTP transport. Lenient fields, strict document. |
| `internal/auth` | Authentication ladder. |
| `internal/discover` | WS-Discovery. |
| `internal/cam` | Hand-written per-camera runtime. Not implemented yet. |

`svc` and `schema` are generated. `internal/auth` and `internal/discover` are implemented. `internal/cam` is not created yet.

Root-package sentinels:

- `ErrNotImplemented` is a sentinel. Implemented session, discovery, media, and event calls do not return it.
- `ErrNotAuthorized` matches a `NotAuthorized` SOAP fault, HTTP 401, and an exhausted authentication ladder.
- `ErrActionNotSupported` matches an `ActionNotSupported` SOAP fault. It is the fault that lets a media call fall through. Any other fault is hard and stops the ladder.
- `ErrClosed` is returned by a call on a closed session. `ErrNoService` is returned when the camera did not advertise the service an operation belongs to.
- `ErrEmptyStreamURI` is returned when `GetStreamUri` answers with an empty URI.
- `ErrNotImage` and `ErrSnapshotTooLarge` are returned by `Session.Snapshot`.

A SOAP fault is returned as `*onvif.Fault` (SOAP 1.2 or SOAP 1.1), so a caller can read the code, subcodes, reason, and detail with `errors.As`. The sentinels match through `errors.Is`: the fault code, any subcode, or the last dotted part of a SOAP 1.1 faultcode is compared by local name. An HTTP error whose body is not a fault is `*onvif.HTTPStatusError`.

## Session

`Open` does not touch the network. `Connect` does.

`Open` takes options: `WithTimeout` (default `DefaultTimeout`, 30 seconds, applied to a call whose context has no deadline), `WithHTTPClient`, `WithAuth` (an explicit authentication mode), and `WithXAddr` (an address for one service namespace, which replaces the advertised one). `Close` cancels calls in flight, releases idle connections, and makes later calls return `ErrClosed`.

`Connect` order:

1. Call `GetSystemDateAndTime` with no authentication. If that demands authentication, run the ladder and repeat `GetSystemDateAndTime`. When the anonymous call answered and credentials are set, ask once more with the credentials and keep that time.
2. Call `GetServices` with `IncludeCapability` true. Do not retry that call.
3. Call `GetCapabilities`.
4. Bind each advertised namespace from `GetServices`, then add the `GetCapabilities` XAddrs for namespaces it left out.

If GetServices returns ActionNotSupported, Connect uses GetCapabilities. Advertised services remain usable when GetCapabilities returns ActionNotSupported. Other failures propagate. Successful binding increments the cache generation. A profile read from an older generation returns ErrServicesChanged.

A bad optional XAddr does not fail the camera. The authentication mode that worked is remembered.

`Session` has no `CallMethod`. It does not guess an `/onvif/media_service` path. Service URLs come from the device.

### Routing

Each generated operation is an `onvif.Operation`: the service namespace, the operation name, the SOAP action, the WSDL input element, the WSDL output element, and an optional endpoint. The service is the namespace of the input element when that element belongs to another service. The two DeviceIO relay operations whose input elements are `tds` elements therefore go to the device service.

`Session.Call` routes an operation with no endpoint to the address bound for its service. The lookup takes an exact namespace match first, then a spelling that differs only by case, a trailing slash, or a known alias (`deviceIO`, `deviceio`, and `device/io`; `events` and `event`). When the camera advertised another spelling, the request declares the camera's spelling for that service's prefix. The device service falls back to the `Open` endpoint. Any other service that is missing returns `ErrNoService` and sends nothing. An operation with an endpoint, such as one wrapped with `onvif.At`, is sent to that address unchanged. `onvif.SameNamespace` exposes the spelling rule.

### Trusted hosts

Credentials go only to the scheme and host name of the `Open` endpoint and of the `WithXAddr` addresses. The port is ignored. A service address on another host, or another scheme, receives the call without credentials. A redirect to another scheme or host is not followed. A client given with `WithHTTPClient` is copied; its own `CheckRedirect` runs after that rule, so it can refuse more redirects but not allow one the rule refuses.

### Snapshots

`Session.Snapshot` downloads a still from a snapshot URI. It reads at most `SnapshotLimit` (8 MiB). It sends no credentials first, then HTTP Digest on HTTP 401. HTTP Basic is tried only over HTTPS, or when the session was opened with `WithAuth(AuthHTTPBasic)`. Credentials follow the trusted-host rule; user information in the URI is used for that URI. An answer that is not an image (or is SVG) returns `ErrNotImage`.

`Connect` does not subscribe to events.

`Profiles` returns the media profile list. A successful list is cached, and a later `Profiles` returns a copy without another request. A failed fetch is not cached. `RefreshProfiles` fetches once and replaces the cache. A failed refresh leaves the previous list in place. `Stream` asks `GetStreamUri` for one profile and does not call `GetProfiles`. `Connect` does not call `GetProfiles`.

## Media

The facade uses Media2 when `GetServices` lists `http://www.onvif.org/ver20/media/wsdl`. If absent or GetProfiles returns ActionNotSupported, it tries Media (`http://www.onvif.org/ver10/media/wsdl`).

Tokens stay on the service that issued them. The result records which service answered. A hard fault stops the ladder. An `ActionNotSupported` fault from the camera falls through to the next service. Decode issues from the answer stay on the result. An empty stream URI is `ErrEmptyStreamURI`, not a success.

## Events

Events are an explicit pull-point subscription: create, pull, renew, and unsubscribe. A gap is visible after recovery. Do not hide it by silently stitching a new subscription over missed notifications.

Do not subscribe inside `Connect`.

When the device shortens a relative termination, the client switches that subscription to an absolute time.

The HTTP client timeout is longer than the pull timeout, so the long poll is not cancelled by the client while the device is still holding it.

Pull is limited to four attempts within one HTTP budget. PullWithRenewal runs Renew at half the negotiated lifetime during long polls. WatchEvents recreates a failed pull point with backoff.

A PullMessages fault for an illegal timeout or message limit is retried on the same pull point. PullMessagesFault carries MaxTimeout and MaxMessageLimit; those are used, capped to the timeout and limit that were asked. A camera that returns InvalidParameter and no limits is tried at five seconds and one message, then one second and one message. The pair that succeeds is stored. A pull the device accepts is not retried. Pull does not open a new subscription. Any other fault is returned.

An endpoint keeps its percent escapes as the device wrote them, so `%2F` stays `%2F`. An escape of a control character, and a percent sign not followed by two hex digits, is sent as `%25`: `%14` in `PullSubManager_2026-12-08%14:43:55` is not turned into a control character.

The SOAP body element is the WSDL input element. The Content-Type action stays the full action URI. `CreatePullPointSubscription` and `PullMessages` are elements in `http://www.onvif.org/ver10/events/wsdl`. `Renew` and `Unsubscribe` are elements in `http://docs.oasis-open.org/wsn/b-2`. `CreatePullPointSubscription` routes to the bound events address. `PullMessages`, `Renew`, and `Unsubscribe` go to the pull-point address and carry WS-Addressing `Action`, `To`, and the reference parameters from the subscription reference in the SOAP header.

`SubscriptionConfig.Filter` is sent as the `wsnt:Filter` content; `TopicFilter` builds a concrete-set topic expression. Each pulled notification is also read as a `tt:Message` into `PullResult.Events`: topic, `UtcTime`, `PropertyOperation`, and the `Source`, `Key`, and `Data` simple items. The message content stays as XML on `PullResult.Messages`. `PullResult.Notifications` reads the same messages from the response body as sent, with the raw `wsnt:NotificationMessage` element. A time without a zone is read as UTC.

The subscription lock guards only its state. No network call runs under it. `Renew` and `Unsubscribe` do not wait for a pull in flight. `Unsubscribe` and a new subscription cancel the pulls of the old one, and a pull that finishes for an old subscription does not change the current one.

## Discovery

Discovery is WS-Discovery April 2005, SOAP 1.2, and WS-Addressing 2004/08. `mustUnderstand` is set on Action and To.

Probe `dn:NetworkVideoTransmitter` and `tds:Device`. Listen for Hello and Bye. Directed unicast sends to one address.

A subnet sweep exists only as an option and is off by default.

Rewrite loopback and empty hosts to the address that answered. Leave other hosts as the camera wrote them unless the caller opts into NAT rewrite.

## Authentication

The ladder tries one mode at a time, in this order. A later call that receives HTTP 401 still starts this ladder when credentials were set, including after an anonymous GetSystemDateAndTime.

1. UsernameToken PasswordDigest. The digest is SHA-1 over the raw nonce bytes, the exact Created string, and the password. The nonce input is the raw nonce, not its base64 form. Created is the exact string placed in the Created element.
2. HTTP Digest, with MD5 offered first.
3. PasswordText, only over HTTPS.
4. HTTP Basic, only over HTTPS.

`auto` is the default. Over plain HTTP it never sends a cleartext password, whatever the camera answers and whatever the clock offset is. PasswordText and HTTP Basic stay available over HTTP when the caller chooses that mode with `WithAuth`.

`auto` remembers the mode that worked and uses that mode on later calls. A remembered mode weaker than PasswordDigest is dropped after five minutes, or when a new device time is set, and the ladder starts again from the top.

The security header is built by the SOAP encoder as the first header block. The ladder never edits the request bytes.

The clock offset comes from `GetSystemDateAndTime`; an authenticated answer replaces an anonymous one. A PasswordDigest request carries the device time twice in the same Security header: in the UsernameToken `wsu:Created` and in a `wsu:Timestamp` with `wsu:Created` and `wsu:Expires`. Both Created values are the same string, the local clock plus that offset written in UTC with whole seconds. Expires is five minutes after Created, the freshness guideline of the UsernameToken profile. `WithoutTimestamp` leaves the `wsu:Timestamp` out; the UsernameToken, its Created, Nonce, and digest are unchanged. The digest hashes only the UsernameToken Created string; the Timestamp does not change the digest input. PasswordText, HTTP Digest, and HTTP Basic carry no Created or Timestamp.

A request does not send HTTP Digest and a UsernameToken as two competing defaults at once. The ladder tries the next mode on HTTP 401 or `NotAuthorized`.

The authentication client holds its lock only while it reads or changes the remembered mode, the digest challenge, and the nonce count. HTTP exchanges run at the same time, so an open `PullMessages` long poll does not delay a media or PTZ call to the same device.

## SOAP requests

Requests are SOAP 1.2. The encoder takes the namespace of each element from its schema, through the `ns=<prefix>` tag option; an element without it inherits its parent namespace, and an empty prefix is unqualified. `wsa:Address` goes out as `wsa:Address`. Every prefix used is declared once on the envelope.

An optional element, a choice member, and an optional attribute are pointer fields. A nil pointer is omitted. A value field and a non-nil pointer are always written, so a set zero is sent: `AbsoluteMove` to 0,0 carries its position, a pan-only move can leave `y` nil, a PTZ `Stop` sends `PanTilt` and `Zoom` only when set, and an empty required element such as the `FindRecordings` scope is sent.

A field tagged `,chardata` holds simple or mixed content. A `soap.Any` (`onvif.AnyXML`) field tagged `,any` holds `xs:any` content as XML: it is written as given (after a well-formedness check) and filled on decode with the original elements and their in-scope namespace declarations.

A request header is structured: `soap.Header` carries WS-Addressing (`Action`, `To` with `mustUnderstand`, and reference parameters marked `IsReferenceParameter`) and extra blocks. The transport does not splice headers into the bytes.

The answer is read as SOAP 1.2 or SOAP 1.1. The envelope has exactly one `Body`; a second `Body` fails the call. A fault comes first, then an HTTP status of 400 or higher. After that, the first `Body` element must be the operation's output element, compared by local name; the operation name followed by `Response`, the conventional spelling, is accepted as well. The two differ for one generated operation only: the WSDL names the output of media2 `SetEQPreset` `SetEQPresetConfigurationResponse`, and `SetEQPresetResponse` is accepted too. Another element fails with `UnexpectedResponseError` (`ErrUnexpectedResponse`) and the destination is not written. An operation with no output element, such as a hand-written one, is not checked; `WithoutResponseCheck` turns the check off for a session and `Unchecked` for the calls through one caller. The `GetSystemDateAndTime` read of `Connect` is best effort: a misnamed answer leaves the device time unknown, as an answer without a UTC time does.

The transport reads at most the response limit, 4 MiB unless `WithMaxResponseSize` sets another, from every response, including each answer the authentication ladder reads. A longer body fails with `ErrResponseTooLarge`; with a status of 400 or higher it is dropped and the call fails with the status, on the authentication ladder as well, and the response hook does not run. `math.MaxInt64` reads without a limit. The element and depth caps below still apply. `WithResponseBody` passes the body that is decoded to the caller's functions, innermost first; a hook added inside a call, such as the one `Subscription.Pull` adds, does not hide the caller's. Bytes that are not UTF-8 are read as Latin-1 when the HTTP charset or the XML declaration names it, and otherwise each invalid byte becomes U+FFFD; an unknown charset does not fail the call.

## XML: lenient fields, strict document

`internal/soap` implements this contract. `Decode` writes into a pointer to a struct that embeds `soap.Issues`. Issues sit on that value. They are not stored in a package global and they are not stored on the session.

Field tags name the XML name and the schema type: `soap:"Width,xs:int"` for an element, `soap:"fixed,attr,xs:boolean"` for an attribute. Unknown elements and unknown attributes are ignored. A value that fits the Go type is kept even when an XSD facet would reject it. String-derived types keep the character data as received. `xs:anySimpleType`, `xs:anyType`, `xs:duration`, `xs:hexBinary`, and `xs:base64Binary`, and the `xsd:` aliases of each, are stored like `xs:string`: a string field keeps the raw lexical value, `DecodeIssues` stays empty, and the value is not skipped. Duration is not parsed, and hex and base64 are not decoded. A non-string field is an error that names the schema type. `xs:decimal` stays unsupported. Boolean and numeric types collapse whitespace before the lexical check, because that is how their literals are read.

`xs:boolean`, after whitespace collapse, accepts only `1`, `true`, `0`, and `false`. The caller sees the bool. `DecodeIssues` is empty, so a success does not say which spelling arrived. `TRUE`, `yes`, `t`, and an empty element are not booleans. They are malformed fields. `strconv.ParseBool` is the wrong parser: it accepts spellings that `xs:boolean` rejects.

One malformed field is reported and does not fail the rest of the response. The call returns a nil error. The bad field is left unset. `DecodeIssues` has one issue: the field path, the schema type, and a short copy of that field's raw text. An element path is local names joined by `/`, for example `Profile/Resolution/Width`. An attribute path ends in `@` and the attribute local name, for example `Profile@fixed`. The raw copy is the camera's text, not the collapsed form. It is truncated to at most 64 bytes on a UTF-8 boundary, and it never includes a security header. A path that goes through a `Security` element stores an empty copy. Security-header markup inside a field's text is removed before truncation.

A zero bool and no issue is a real false. A zero bool plus an issue is a field the camera mangled.

The document is strict. Repeating elements past the element cap, nesting past the depth cap, or exceeding the byte cap fails the whole call. `Decode` returns an error and leaves the destination unchanged, even when the body also contains a valid field such as `fixed="1"`. The caps are 4 MiB, depth 64, and 65,536 elements. The root element is depth 1. A document that lands on a cap is accepted. A document past a cap is rejected. XML that is not well-formed fails the whole call the same way.

## Reference client

ODM, the owner's reference client, uses `XmlConvert.ToBoolean`, which accepts only `1`, `0`, `true`, and `false` and throws on anything else, failing that response. Match the four literals. Do not match the throw: one bad field must not fail the rest of the response. Do not copy ODM source. It is GPLv2.

## This revision

Present:

- This document.
- The SOAP codec and transport in `internal/soap`.
- The ONVIF 26.06 WSDL snapshot in `spec/`.
- Generated bindings: 614 service operations in the 25 service WSDLs, plus 13 notification operations.
- The generator in `tools/gen`.
- `Session.Open` and `Session.Connect`, with the authentication ladder.
- `Discover.Probe`.
- The media facade and the session profile cache.
- Pull-point subscriptions: create, pull, renew, and unsubscribe, with parsed events.
- `Session.Snapshot`.
- `internal/auth` and `internal/discover`.
- The developer program in `tools/ui`, in its own module.

Absent until a later change:

- `internal/cam`.
- A CLI in this module.

v0.1.0 is the published module tag. Names can change before v1.0.0.
