package onvif_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/device"
	"github.com/deepch/onvif/svc/ptz"
)

// Each example runs against exampleCamera, a loopback stand-in for a
// camera (see example_camera_test.go). Against a real camera, set
// Endpoint to its device service URL, such as
// http://<camera-host>/onvif/device_service, and set Username and
// Password. Empty credentials stay anonymous.

// Open stores the endpoint and does not dial. Connect reads the device
// clock, authenticates when the camera asks, and binds the service
// addresses the camera advertises.
func ExampleSession_Connect() {
	camera := exampleCamera()
	defer camera.Close()

	session, err := onvif.Open(onvif.Config{
		Endpoint: camera.URL + exampleDevicePath,
	})
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close()

	ctx := context.Background()
	if err := session.Connect(ctx); err != nil {
		log.Fatal(err)
	}
	for _, svc := range session.Services() {
		fmt.Println(svc.Namespace)
	}
	// Output:
	// http://www.onvif.org/ver10/device/wsdl
	// http://www.onvif.org/ver10/media/wsdl
	// http://www.onvif.org/ver20/media/wsdl
}

// A Session is a Caller, so every generated function in svc takes it.
// The session routes the call to the address bound for the operation's
// service; here, the device service.
func ExampleSession_Call() {
	camera := exampleCamera()
	defer camera.Close()

	session, err := onvif.Open(onvif.Config{Endpoint: camera.URL + exampleDevicePath})
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close()

	ctx := context.Background()
	if err := session.Connect(ctx); err != nil {
		log.Fatal(err)
	}

	info, err := device.GetDeviceInformation(ctx, session, device.GetDeviceInformationRequest{})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("manufacturer:", info.Manufacturer)
	fmt.Println("model:", info.Model)
	fmt.Println("firmware:", info.FirmwareVersion)
	fmt.Println("serial:", info.SerialNumber)
	// Output:
	// manufacturer: Example Manufacturer
	// model: Scripted Camera
	// firmware: 1.0.0
	// serial: EXAMPLE-0001
}

// Profiles prefers Media2 when the camera advertises it and caches the
// list. Each profile keeps the service that issued its token.
//
// SnapshotForProfile requests the URI from the issuing service and downloads
// the image with the session credentials.
func ExampleSession_SnapshotForProfile() {
	camera := exampleCamera()
	defer camera.Close()

	session, err := onvif.Open(onvif.Config{Endpoint: camera.URL + exampleDevicePath})
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close()

	ctx := context.Background()
	if err := session.Connect(ctx); err != nil {
		log.Fatal(err)
	}
	profiles, err := session.Profiles(ctx)
	if err != nil {
		log.Fatal(err)
	}
	for _, p := range profiles.Profiles {
		fmt.Printf("%s %s %s\n", p.Name, p.Token, p.Service)
	}
	if len(profiles.Profiles) == 0 {
		log.Fatal("no profiles")
	}
	image, mediaType, err := session.SnapshotForProfile(ctx, profiles.Profiles[0])
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(mediaType, len(image) > 0)
	// Output:
	// Media2 media2-token http://www.onvif.org/ver20/media/wsdl
	// image/jpeg true
}

// Connect does not subscribe. Create opens a pull point on the event
// service, Pull asks for the messages waiting there, and Unsubscribe
// closes it. Read the event service address from the session; this
// example binds it with WithXAddr because the stand-in camera does not
// advertise it.
func ExampleSubscription_Pull() {
	camera := exampleCamera()
	defer camera.Close()

	session, err := onvif.Open(
		onvif.Config{Endpoint: camera.URL + exampleDevicePath},
		onvif.WithXAddr(onvif.NamespaceEvents, camera.URL+exampleEventPath),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close()

	ctx := context.Background()
	if err := session.Connect(ctx); err != nil {
		log.Fatal(err)
	}
	endpoint, ok := session.XAddr(onvif.NamespaceEvents)
	if !ok {
		log.Fatal(onvif.ErrNoService)
	}

	sub, err := onvif.NewSubscription(session, onvif.SubscriptionConfig{
		Endpoint:     endpoint,
		MessageLimit: 1,
	})
	if err != nil {
		log.Fatal(err)
	}
	if _, err := sub.Create(ctx); err != nil {
		log.Fatal(err)
	}
	defer sub.Unsubscribe(ctx)

	pulled, err := sub.Pull(ctx)
	if err != nil {
		log.Fatal(err)
	}
	for _, n := range pulled.Notifications {
		fmt.Println(n.Topic, n.PropertyOperation)
	}
	// Output:
	// tns1:VideoSource/MotionAlarm Changed
}

// GetStatus and GetPresets read the PTZ state of a media profile and do
// not move the camera. The PTZ calls take the profile token from Media.
// This example binds the PTZ service with WithXAddr because the stand-in
// camera does not advertise it; a real camera usually does.
func Example_ptzStatus() {
	camera := exampleCamera()
	defer camera.Close()

	session, err := onvif.Open(
		onvif.Config{Endpoint: camera.URL + exampleDevicePath},
		onvif.WithXAddr(onvif.NamespacePTZ, camera.URL+examplePTZPath),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close()

	ctx := context.Background()
	if err := session.Connect(ctx); err != nil {
		log.Fatal(err)
	}
	profiles, err := session.Profiles(ctx)
	if err != nil {
		log.Fatal(err)
	}
	token := schema.ReferenceToken(profiles.Profiles[0].Token)

	status, err := ptz.GetStatus(ctx, session, ptz.GetStatusRequest{ProfileToken: token})
	if err != nil {
		log.Fatal(err)
	}
	// Position, its parts, and MoveStatus are optional in the schema.
	if pos := status.PTZStatus.Position; pos != nil {
		if pt := pos.PanTilt; pt != nil && pt.X != nil && pt.Y != nil {
			fmt.Printf("pan %.2f tilt %.2f\n", *pt.X, *pt.Y)
		}
		if z := pos.Zoom; z != nil {
			fmt.Printf("zoom %.2f\n", z.X)
		}
	}
	if move := status.PTZStatus.MoveStatus; move != nil && move.PanTilt != nil {
		fmt.Println("pan/tilt", *move.PanTilt)
	}

	presets, err := ptz.GetPresets(ctx, session, ptz.GetPresetsRequest{ProfileToken: token})
	if err != nil {
		log.Fatal(err)
	}
	for _, p := range presets.Preset {
		var token, name string
		if p.Token != nil {
			token = string(*p.Token)
		}
		if p.Name != nil {
			name = string(*p.Name)
		}
		fmt.Println("preset", token, name)
	}
	// Output:
	// pan 0.25 tilt -0.50
	// zoom 0.10
	// pan/tilt IDLE
	// preset 1 Home
	// preset 2 Entrance
}

// WithResponseBody hands the raw SOAP answer to a function before it is
// decoded, for logging or debugging. WithMaxResponseSize bounds the
// answers the session reads.
func ExampleWithResponseBody() {
	camera := exampleCamera()
	defer camera.Close()

	session, err := onvif.Open(onvif.Config{Endpoint: camera.URL + exampleDevicePath},
		onvif.WithMaxResponseSize(1<<20),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close()

	var raw []byte
	ctx := onvif.WithResponseBody(context.Background(), func(body []byte) {
		raw = append(raw[:0], body...)
	})
	info, err := device.GetDeviceInformation(ctx, session, device.GetDeviceInformationRequest{})
	switch {
	case errors.Is(err, onvif.ErrUnexpectedResponse):
		log.Fatalf("camera answered another element: %v\n%s", err, raw)
	case err != nil:
		log.Fatal(err)
	}
	fmt.Println("model:", info.Model)
	fmt.Println("raw answer kept:", bytes.Contains(raw, []byte("GetDeviceInformationResponse")))
	// Output:
	// model: Scripted Camera
	// raw answer kept: true
}

// Request a URI for unicast RTP over UDP. The media reader must also select
// UDP. A real device URI can carry credentials, so avoid logging it.
func ExampleSession_StreamWithTransport() {
	camera := exampleCamera()
	defer camera.Close()
	session, err := onvif.Open(onvif.Config{Endpoint: camera.URL + exampleDevicePath})
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close()
	ctx := context.Background()
	if err := session.Connect(ctx); err != nil {
		log.Fatal(err)
	}
	list, err := session.Profiles(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if len(list.Profiles) == 0 {
		log.Fatal("no profiles")
	}
	stream, err := session.StreamWithTransport(ctx, list.Profiles[0], onvif.TransportUDP)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(stream.Uri != "")
	// Output: true
}

// Decode one ONVIF JSON event delivered by an MQTT subscriber.
func ExampleParseMQTTEvent() {
	payload := []byte(`{"UtcTime":"2026-01-01T00:00:00Z","Source":{"Input":"1"},"Data":{"Count":42}}`)
	event, err := onvif.ParseMQTTEvent("gate/onvif-ej/RuleEngine/LineDetector/Crossed/&1", payload)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(event.Data["Count"]))
	// Output: 42
}

// Pass RTP payloads for a single SSRC in order. A marker ends the document.
func ExampleMetadataAssembler() {
	var assembler onvif.MetadataAssembler
	partial, err := assembler.Push(65535, false, []byte("<Metadata"))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(partial == nil)
	doc, err := assembler.Push(0, true, []byte("Stream/>"))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(doc.Raw)
	// Output:
	// true
	// <MetadataStream/>
}
