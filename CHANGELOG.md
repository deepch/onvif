# Changelog

## v0.4.0 (unreleased)

### Behaviour changes

- **Reply element check, on by default.** A reply whose first SOAP Body element is not the operation's WSDL output element now fails with `ErrUnexpectedResponse` (`*UnexpectedResponseError` gives the operation, the expected element, and the element that arrived). Before, such a reply decoded into an empty value and the call succeeded. Only local names are compared, so another spelling of the namespace still passes, and the operation name followed by `Response` is accepted too. SOAP faults and HTTP error statuses are reported as before.
  - Opt out for a session with `WithoutResponseCheck()`, or for chosen calls with `onvif.Unchecked(caller)`.
  - Test doubles that answer every call with one generic element, such as `<Reply/>`, now fail. Answer with the operation's response element, or open the session with `WithoutResponseCheck()`.
  - The `GetSystemDateAndTime` read of `Connect` stays best effort: a misnamed answer leaves the device time unknown and does not fail `Connect`.
- **4 MiB response cap on every read.** The SOAP transport already stopped at 4 MiB. The authentication ladder read whole answers without a limit; it now stops at the same cap. A longer body fails with `ErrResponseTooLarge`, or with `HTTPStatusError` when the status is 400 or higher. `WithMaxResponseSize(n)` sets another cap, and `math.MaxInt64` sets none. The decoder's caps of 65,536 elements and depth 64 are unchanged. Snapshot images keep their own 8 MiB limit.

### Added

- `WithResponseBody(ctx, fn)`: passes the raw body of each SOAP response to `fn` before it is decoded. Hooks chain, so a hook set by the caller also sees the answers of `Subscription.Pull`.
- `WithoutTimestamp()`: leaves `wsu:Timestamp` out of the WS-Security header of a PasswordDigest request, for cameras with a skewed clock that reject it. The UsernameToken and its digest are unchanged.
- `WithMaxResponseSize`, `DefaultMaxResponseSize`, `ErrResponseTooLarge`.
- `ErrUnexpectedResponse`, `UnexpectedResponseError`, `WithoutResponseCheck`, `Unchecked`.
- `Operation.Output`: the WSDL output element, generated for every operation that has one (625 of 627; the two one-way `Notify` operations have none). An empty `Output` is not checked.

### Documented

- `WithHTTPClient` and redirects: the session refuses a redirect to another scheme or host first; the client's own `CheckRedirect` then runs and can refuse more, but cannot allow one the session refuses.
