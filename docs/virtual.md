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

## Run a loopback camera

Run `ONVIF_DEMO=1 go test -count=1 -v -run '^TestLoopbackCamera$' ./virtual`.
The [example](../virtual/network_test.go) prints temporary SOAP and RTSP URLs and stays available for one minute. It connects through the SDK, obtains the advertised stream URI and checks the first six interleaved RTP packets. Each RTSP client receives two seconds of synthetic 16×16 black H.264 video at 25 frames per second over TCP. No encoder or external player is required. This anonymous loopback fixture supports a single video track and fixed interleaving. It has no RTCP, audio, UDP or production session management. The ordinary suite runs the same exchange without the one-minute wait.

## Reproduce network measurements

```sh
ONVIF_LOAD=1 ONVIF_SOAK=1 go test -timeout 4m -v -count=1 -race ./virtual -run 'TestNetworkLoad|TestRecoverySoak'
```

[Network tests](../virtual/load_test.go) keep 100 or 1000 distinct loopback HTTP listeners open and limit simultaneous clients to 32. The load test probes socket capacity first and skips a batch if it cannot reserve the listener count plus 128. Timing covers Connect, Diagnose and Close across the batch. It excludes listener setup and shutdown. One local run with race detection took 92 ms and 495 ms respectively. Both returned to three goroutines and six descriptors. These are control requests, with no simultaneous video streams.

The two-minute soak uses eight clients on one TLS server, rotates credentials every second and drops connections every other second. One run saw 960 session opens, 952 gap notifications and 12,442 callbacks. After shutdown the process returned to two goroutines and six descriptors. Live heap after GC went from 1,357,624 to 1,513,792 bytes. Measurements vary by host. A descriptor count of -1 indicates unavailable instrumentation. The test allows five extra goroutines and descriptors after settling and logs heap samples without a fixed memory threshold.

## Firmware regression fixtures

Run `go test -count=1 -run 'TestDeviceIOSpellings|TestPull' .`. The [namespace tests](../arch_test.go) cover DeviceIO casing. The [subscription fixtures](../subscription_pull_test.go) check a literal percent in a subscription path across timeout fallback, renewal and unsubscribe, device-supplied PullMessages limits, and terminal authorization faults. These synthetic regressions reproduce cases recorded in the repository. They do not establish compatibility with a specific firmware build.

For a longer recovery run set `ONVIF_SOAK_DURATION` to a Go duration of at least two minutes and allow time for shutdown. For example, run `ONVIF_SOAK=1 ONVIF_SOAK_DURATION=2h go test -timeout 125m -race -v -count=1 -run '^TestRecoverySoak$' ./virtual`. The process logs heap after GC, goroutines and file descriptors every 20 seconds. Run on a machine that will stay awake. A recovery gap indicates possible event loss.
