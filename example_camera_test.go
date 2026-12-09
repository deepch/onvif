package onvif_test

import (
	"bytes"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/internal/scripted"
)

// The examples in this package run against exampleCamera, a loopback
// HTTP server with no camera behind it. It never dials a real device and
// never binds UDP 3702.
//
// exampleCamera starts the scripted device from internal/scripted. That
// device answers Connect, the Media and Media2 profile and stream calls,
// and the pull-point event calls. exampleCamera adds the read-only
// answers the examples need that the scripted device does not serve:
// GetDeviceInformation, Media2 GetSnapshotUri, a JPEG still at
// exampleSnapshotPath, and PTZ GetStatus and GetPresets. Every other call
// goes to the scripted device.
//
// The scripted device does not advertise the event or PTZ service. The
// examples bind them with onvif.WithXAddr at these paths.
const (
	exampleDevicePath   = "/onvif/device_service"
	exampleEventPath    = "/onvif/events"
	examplePTZPath      = "/onvif/ptz"
	exampleSnapshotPath = "/snapshot.jpg"
)

const (
	exampleSOAPNS   = "http://www.w3.org/2003/05/soap-envelope"
	exampleSchemaNS = "http://www.onvif.org/ver10/schema"
)

// exampleJPEG is a minimal JPEG: start of image, an empty JFIF header,
// and end of image. Snapshot only checks that the answer is an image.
var exampleJPEG = []byte{
	0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00,
	0x01, 0x01, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0xFF, 0xD9,
}

func exampleCamera() *httptest.Server {
	srv := scripted.New()
	inner := srv.Config.Handler
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == exampleSnapshotPath {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(exampleJPEG)
			return
		}
		if r.Method == http.MethodPost {
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
			if err != nil {
				http.Error(w, "read", http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			if payload, ok := exampleAnswer(exampleOperation(body), "http://"+r.Host); ok {
				w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
				_, _ = io.WriteString(w, payload)
				return
			}
		}
		inner.ServeHTTP(w, r)
	})
	return srv
}

// exampleOperation returns the name of the first element in the SOAP
// Body.
func exampleOperation(body []byte) xml.Name {
	dec := xml.NewDecoder(bytes.NewReader(body))
	inBody := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return xml.Name{}
		}
		if se, ok := tok.(xml.StartElement); ok {
			if inBody {
				return se.Name
			}
			inBody = se.Name.Local == "Body" && se.Name.Space == exampleSOAPNS
		}
	}
}

func exampleAnswer(op xml.Name, base string) (string, bool) {
	switch {
	case op.Space == onvif.NamespaceDevice && op.Local == "GetDeviceInformation":
		return exampleEnvelope(`<tds:GetDeviceInformationResponse xmlns:tds="` + onvif.NamespaceDevice + `">` +
			`<tds:Manufacturer>Example Manufacturer</tds:Manufacturer>` +
			`<tds:Model>Scripted Camera</tds:Model>` +
			`<tds:FirmwareVersion>1.0.0</tds:FirmwareVersion>` +
			`<tds:SerialNumber>EXAMPLE-0001</tds:SerialNumber>` +
			`<tds:HardwareId>example</tds:HardwareId>` +
			`</tds:GetDeviceInformationResponse>`), true
	case op.Space == onvif.NamespaceMedia2 && op.Local == "GetSnapshotUri":
		return exampleEnvelope(`<tr2:GetSnapshotUriResponse xmlns:tr2="` + onvif.NamespaceMedia2 + `">` +
			`<tr2:Uri>` + base + exampleSnapshotPath + `</tr2:Uri>` +
			`</tr2:GetSnapshotUriResponse>`), true
	case op.Space == onvif.NamespacePTZ && op.Local == "GetStatus":
		return exampleEnvelope(`<tptz:GetStatusResponse xmlns:tptz="` + onvif.NamespacePTZ + `">` +
			`<tptz:PTZStatus>` +
			`<tt:Position><tt:PanTilt x="0.25" y="-0.5"/><tt:Zoom x="0.1"/></tt:Position>` +
			`<tt:MoveStatus><tt:PanTilt>IDLE</tt:PanTilt><tt:Zoom>IDLE</tt:Zoom></tt:MoveStatus>` +
			`<tt:UtcTime>2020-01-02T03:04:05Z</tt:UtcTime>` +
			`</tptz:PTZStatus>` +
			`</tptz:GetStatusResponse>`), true
	case op.Space == onvif.NamespacePTZ && op.Local == "GetPresets":
		return exampleEnvelope(`<tptz:GetPresetsResponse xmlns:tptz="` + onvif.NamespacePTZ + `">` +
			`<tptz:Preset token="1"><tt:Name>Home</tt:Name></tptz:Preset>` +
			`<tptz:Preset token="2"><tt:Name>Entrance</tt:Name></tptz:Preset>` +
			`</tptz:GetPresetsResponse>`), true
	}
	return "", false
}

func exampleEnvelope(body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<s:Envelope xmlns:s="` + exampleSOAPNS + `" xmlns:tt="` + exampleSchemaNS + `">` +
		`<s:Body>` + body + `</s:Body></s:Envelope>`
}
