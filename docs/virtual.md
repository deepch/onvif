# Virtual camera and session recovery

Run `go test -v ./virtual` for the [runnable example](../virtual/camera_test.go) and a credential rotation test. The handler implements a small subset of [Core 26.06](https://www.onvif.org/specs/core/ONVIF-Core-Specification.pdf) and [Media2](https://www.onvif.org/specs/srv/media/ONVIF-Media2-Service-Spec.pdf) with test data.

```go
server := httptest.NewServer(virtual.Camera{Model: "Lab"}.Handler())
defer server.Close()
session, err := onvif.Open(onvif.Config{Endpoint: server.URL + "/onvif/device_service"})
if err != nil {
    return err
}
defer session.Close()
if err := session.Connect(ctx); err != nil {
    return err
}
summary, err := session.Diagnose(ctx)
if err != nil {
    return err
}
fmt.Println(summary.Media2, summary.Events, summary.Profiles)
```

Import `github.com/deepch/onvif/virtual` and use the standard HTTP test server. The handler itself never opens a listener. It uses the incoming host for device and service addresses. Use it only with trusted hosts in isolated tests. Anonymous access is the default. Camera.Authorize runs on every request and can require credentials over TLS. The handler exposes a device clock, service list, device information, one profile per media service, a configurable stream URI and a repeating motion notification. There is no media encoder, discovery responder or durable subscription store. SOAP requests have a 1 MiB limit.

Diagnose reports bound services and refreshes the profile cache. Only the profile read tests media availability. The summary omits endpoints, tokens and credentials. A bound service may still reject an operation.

Use Session.WatchEvents for one session. For endpoint or credential rotation use onvif.FollowEvents with a factory that obtains the current credentials and returns a fresh session from onvif.Open. The watcher calls Connect, creates a pull point, renews it and attempts bounded unsubscribe before closing each session. Leave SubscriptionConfig.Endpoint empty to use the newly advertised service. A gap on the first batch after recovery means the application should refresh its state. Events can be lost or repeated.

The retry delay grows from 250 milliseconds to 30 seconds. Set a deadline and limit credential refresh attempts in the factory. Returning onvif.ErrDestination stops retries. Callback errors stop immediately. No recording, access control or movement commands are retried.

For repeatable measurements use `go test ./virtual -run '^$' -bench BenchmarkCameras -benchmem`. Each iteration sends one GetServices request to each of 100 or 1000 in-memory handlers, sequentially. This excludes network and TLS costs. Run `go test ./virtual -run TestSessionCleanup -count=100` for repeated connection and shutdown checks.
