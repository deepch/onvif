# Architecture

Decisions for `github.com/deepch/onvif`. This revision implements the SOAP codec, generated bindings, discovery, authentication, the media facade, pull-point events, and the session profile cache.

## Language and module

The module path is `github.com/deepch/onvif`. The license is MIT, in `LICENSE`. The Go version is 1.26.0. The library `go.mod` has no third-party requirements. The generator lives in `tools/gen` as its own module, so generator dependencies never enter the library module.

The library is one module and one root import path, `github.com/deepch/onvif`. Packages under that path, including `svc/<service>`, belong to this module. There is no second library module.

The library does not use cgo. It builds with `CGO_ENABLED=0`.

TLS verification stays on unless the caller passes a config that disables it. The default transport verifies certificates.

Source, comments, errors, and documents are English only.

There is no CLI in this module.

`tools/ui` is a developer program in its own module. It may depend on `github.com/deepch/vdk`. The library module still has no CLI and no third-party requirements.

## What a complete client is

A complete client is generated bindings for every operation in the ONVIF 26.06 WSDL set (25 service files, 614 portType operations, plus 13 notification portType operations) plus a hand-written runtime. Profile conformance is a slice of that surface, not a second implementation.

Profiles in scope are S, G, T, C, A, D, and M. Q is deprecated. Profile V stays out until ONVIF publishes it. Cloud Integration and storage-renewal YAML stay out of this module until they are read. Deprecated device operations may be generated later and are not required.

## Packages

| Path | Role |
| --- | --- |
| `onvif` | Public facade: `Session`, `Discover`, `Media`, `Subscription`, `Report`, and sentinel errors. |
| `svc/<service>` | Generated clients, one package per WSDL file. |
| `schema` | Generated types for the `tt` namespace (`http://www.onvif.org/ver10/schema`). |
| `internal/soap` | SOAP decoding. Lenient fields, strict document. |
| `internal/auth` | Authentication ladder. |
| `internal/discover` | WS-Discovery. |
| `internal/cam` | Hand-written per-camera runtime. Not implemented yet. |

`svc` and `schema` are generated. `internal/auth` and `internal/discover` are implemented. `internal/cam` is not created yet.

Root-package sentinels:

- `ErrNotImplemented` is a sentinel. Implemented session, discovery, media, and event calls do not return it.
- `ErrNotAuthorized` is returned when the authentication ladder is exhausted.
- `ErrActionNotSupported` is the fault that lets a media call fall through. Any other fault is hard and stops the ladder.

## Session

`Open` does not touch the network. `Connect` does.

`Connect` order:

1. Call `GetSystemDateAndTime` with no authentication. If that demands authentication, run the ladder and repeat `GetSystemDateAndTime`.
2. Call `GetServices` with `IncludeCapability` true. Do not retry that call.
3. Call `GetCapabilities`.
4. Bind each advertised namespace.

A bad optional XAddr does not fail the camera. The authentication mode that worked is remembered.

`Session` has no `CallMethod`. It does not guess an `/onvif/media_service` path. Service URLs come from the device.

`Connect` does not subscribe to events.

`Profiles` returns the media profile list. A successful list is cached, and a later `Profiles` returns a copy without another request. A failed fetch is not cached. `RefreshProfiles` fetches once and replaces the cache. A failed refresh leaves the previous list in place. `Stream` asks `GetStreamUri` for one profile and does not call `GetProfiles`. `Connect` does not call `GetProfiles`.

## Media

The facade uses Media2 when `GetServices` lists `http://www.onvif.org/ver20/media/wsdl`. Otherwise it uses Media (`http://www.onvif.org/ver10/media/wsdl`).

Tokens stay on the service that issued them. The result records which service answered. A hard fault stops the ladder. `ActionNotSupported` falls through to the next service.

## Events

Events are an explicit pull-point subscription: create, pull, renew, and unsubscribe. A gap is visible after recovery. Do not hide it by silently stitching a new subscription over missed notifications.

Do not subscribe inside `Connect`.

When the device shortens a relative termination, the client switches that subscription to an absolute time.

The HTTP client timeout is longer than the pull timeout, so the long poll is not cancelled by the client while the device is still holding it.

A PullMessages fault for an illegal timeout or message limit is retried on the same pull point. PullMessagesFault carries MaxTimeout and MaxMessageLimit; those are used, capped to the timeout and limit that were asked. A camera that returns InvalidParameter and no limits is tried at five seconds and one message, then one second and one message. The pair that succeeds is stored. A pull the device accepts is not retried. Pull does not open a new subscription. Any other fault is returned.

A pull-point address that contains a literal percent sign is sent so the device still sees that percent. `%14` in `PullSubManager_2026-12-08%14:43:55` is not turned into a control character.

The SOAP body element is the WSDL input element. The Content-Type action stays the full action URI. `CreatePullPointSubscription` and `PullMessages` are elements in `http://www.onvif.org/ver10/events/wsdl`. `Renew` and `Unsubscribe` are elements in `http://docs.oasis-open.org/wsn/b-2`. An action that contains `EventPortType` or `PullPointSubscription` routes to the bound events address for that events namespace.

## Discovery

Discovery is WS-Discovery April 2005, SOAP 1.2, and WS-Addressing 2004/08. `mustUnderstand` is set on Action and To.

Probe `dn:NetworkVideoTransmitter` and `tds:Device`. Listen for Hello and Bye. Directed unicast sends to one address.

A subnet sweep exists only as an option and is off by default.

Rewrite loopback and empty hosts to the address that answered. Leave other hosts as the camera wrote them unless the caller opts into NAT rewrite.

## Authentication

The ladder tries one mode at a time, in this order. A later call that receives HTTP 401 still starts this ladder when credentials were set, including after an anonymous GetSystemDateAndTime.

1. UsernameToken PasswordDigest. The digest is SHA-1 over the raw nonce bytes, the exact Created string, and the password. The nonce input is the raw nonce, not its base64 form. Created is the exact string placed in the Created element.
2. HTTP Digest, with MD5 offered first.
3. PasswordText.
4. HTTP Basic.

`auto` is the default. It remembers the mode that worked and uses that mode on later calls.

The clock offset comes from one `GetSystemDateAndTime`. A PasswordDigest request carries the device time twice in the same Security header: in the UsernameToken `wsu:Created` and in a `wsu:Timestamp` with `wsu:Created` and `wsu:Expires`. Both Created values are the same string, the local clock plus that offset written in UTC with whole seconds. Expires is five minutes after Created, the freshness guideline of the UsernameToken profile. The digest hashes only the UsernameToken Created string; the Timestamp does not change the digest input. PasswordText, HTTP Digest, and HTTP Basic carry no Created or Timestamp.

A request does not send HTTP Digest and a UsernameToken as two competing defaults at once. The ladder tries the next mode on HTTP 401 or `NotAuthorized`.

The authentication client holds its lock only while it reads or changes the remembered mode, the digest challenge, and the nonce count. HTTP exchanges run at the same time, so an open `PullMessages` long poll does not delay a media or PTZ call to the same device.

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
- The SOAP codec in `internal/soap`.
- The ONVIF 26.06 WSDL snapshot in `spec/`.
- Generated bindings: 614 service operations in the 25 service WSDLs, plus 13 notification operations.
- The generator in `tools/gen`.
- `Session.Open` and `Session.Connect`, with the authentication ladder.
- `Discover.Probe`.
- The media facade and the session profile cache.
- Pull-point subscriptions: create, pull, renew, and unsubscribe.
- `internal/auth` and `internal/discover`.
- The developer program in `tools/ui`, in its own module.

Absent until a later change:

- `internal/cam`.
- A CLI in this module.

v0.1.0 is the published module tag. Names can change before v1.0.0.
