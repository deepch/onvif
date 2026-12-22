package soap_test

import (
	"context"
	"encoding/xml"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/device"
	"github.com/deepch/onvif/svc/deviceio"
	"github.com/deepch/onvif/svc/event"
	"github.com/deepch/onvif/svc/imaging"
	"github.com/deepch/onvif/svc/media"
	"github.com/deepch/onvif/svc/media2"
	"github.com/deepch/onvif/svc/ptz"
	"github.com/deepch/onvif/svc/recording"
	"github.com/deepch/onvif/svc/search"
)

// recorder answers every call with an empty response element and keeps
// the last request.
type recorder struct {
	srv  *httptest.Server
	body string
	ct   string
}

func newRecorder(t *testing.T) *recorder {
	t.Helper()
	r := &recorder{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, err := io.ReadAll(req.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		r.body = string(b)
		r.ct = req.Header.Get("Content-Type")
		w.Header().Set("Content-Type", "application/soap+xml")
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+
			`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">`+
			`<s:Body><Reply/></s:Body></s:Envelope>`)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

// caller posts to the recorder. The recorder checks requests only, so
// its one canned reply is accepted for every operation.
func (r *recorder) caller() soap.Caller {
	return soap.At(&soap.Transport{SkipElementCheck: true}, r.srv.URL)
}

// bodyElement returns the namespace and local name of the SOAP body's
// first child, resolving prefixes as an XML reader would.
func bodyElement(t *testing.T, doc string) xml.Name {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(doc))
	inBody := false
	for {
		tok, err := dec.Token()
		if err != nil {
			t.Fatalf("no body element in %s: %v", doc, err)
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if inBody {
			return start.Name
		}
		if start.Name.Local == "Body" {
			inBody = true
		}
	}
}

// elementSpace returns the namespace of the first element named local.
func elementSpace(t *testing.T, doc, local string) (string, bool) {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(doc))
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", false
		}
		if start, ok := tok.(xml.StartElement); ok && start.Name.Local == local {
			return start.Name.Space, true
		}
	}
}

func TestEncodeWSDLInputElements(t *testing.T) {
	const (
		eventsNS  = "http://www.onvif.org/ver10/events/wsdl"
		deviceNS  = "http://www.onvif.org/ver10/device/wsdl"
		wsnNS     = "http://docs.oasis-open.org/wsn/b-2"
		mediaNS   = "http://www.onvif.org/ver10/media/wsdl"
		media2NS  = "http://www.onvif.org/ver20/media/wsdl"
		imagingNS = "http://www.onvif.org/ver20/imaging/wsdl"
		searchNS  = "http://www.onvif.org/ver10/search/wsdl"
	)
	ctx := context.Background()
	term := schema.WsntAbsoluteOrRelativeTimeType("PT1H")
	tests := []struct {
		name   string
		call   func(c soap.Caller) error
		action string
		want   xml.Name
	}{
		{"CreatePullPointSubscription", func(c soap.Caller) error {
			_, err := event.CreatePullPointSubscription(ctx, c, event.CreatePullPointSubscriptionRequest{InitialTerminationTime: &term})
			return err
		}, event.ActionCreatePullPointSubscription, xml.Name{Space: eventsNS, Local: "CreatePullPointSubscription"}},
		{"PullMessages", func(c soap.Caller) error {
			_, err := event.PullMessages(ctx, c, event.PullMessagesRequest{Timeout: "PT60S", MessageLimit: 10})
			return err
		}, event.ActionPullMessages, xml.Name{Space: eventsNS, Local: "PullMessages"}},
		{"Renew", func(c soap.Caller) error {
			_, err := event.Renew(ctx, c, schema.WsntRenew{TerminationTime: "PT1H"})
			return err
		}, event.ActionRenew, xml.Name{Space: wsnNS, Local: "Renew"}},
		{"Unsubscribe", func(c soap.Caller) error {
			_, err := event.Unsubscribe(ctx, c, schema.WsntUnsubscribe{})
			return err
		}, event.ActionUnsubscribe, xml.Name{Space: wsnNS, Local: "Unsubscribe"}},
		{"GetDeviceInformation", func(c soap.Caller) error {
			_, err := device.GetDeviceInformation(ctx, c, device.GetDeviceInformationRequest{})
			return err
		}, device.ActionGetDeviceInformation, xml.Name{Space: deviceNS, Local: "GetDeviceInformation"}},
		{"GetPkcs10Request", func(c soap.Caller) error {
			_, err := device.GetPkcs10Request(ctx, c, device.GetPkcs10RequestRequest{CertificateID: "cert-1"})
			return err
		}, device.ActionGetPkcs10Request, xml.Name{Space: deviceNS, Local: "GetPkcs10Request"}},
		// The WSDL action of these Media operations has no slash before
		// the name and a trailing slash. The body still names the element.
		{"MediaGetVideoSources", func(c soap.Caller) error {
			_, err := media.GetVideoSources(ctx, c, media.GetVideoSourcesRequest{})
			return err
		}, media.ActionGetVideoSources, xml.Name{Space: mediaNS, Local: "GetVideoSources"}},
		{"MediaGetProfile", func(c soap.Caller) error {
			_, err := media.GetProfile(ctx, c, media.GetProfileRequest{ProfileToken: "main"})
			return err
		}, media.ActionGetProfile, xml.Name{Space: mediaNS, Local: "GetProfile"}},
		{"MediaGetAudioSourceConfigurations", func(c soap.Caller) error {
			_, err := media.GetAudioSourceConfigurations(ctx, c, media.GetAudioSourceConfigurationsRequest{})
			return err
		}, media.ActionGetAudioSourceConfigurations, xml.Name{Space: mediaNS, Local: "GetAudioSourceConfigurations"}},
		{"MediaGetVideoSourceConfigurationOptions", func(c soap.Caller) error {
			_, err := media.GetVideoSourceConfigurationOptions(ctx, c, media.GetVideoSourceConfigurationOptionsRequest{})
			return err
		}, media.ActionGetVideoSourceConfigurationOptions, xml.Name{Space: mediaNS, Local: "GetVideoSourceConfigurationOptions"}},
		{"Media2GetAudioSourceConfigurations", func(c soap.Caller) error {
			_, err := media2.GetAudioSourceConfigurations(ctx, c, media2.GetConfiguration{})
			return err
		}, media2.ActionGetAudioSourceConfigurations, xml.Name{Space: media2NS, Local: "GetAudioSourceConfigurations"}},
		{"Media2GetVideoSourceConfigurationOptions", func(c soap.Caller) error {
			_, err := media2.GetVideoSourceConfigurationOptions(ctx, c, media2.GetConfiguration{})
			return err
		}, media2.ActionGetVideoSourceConfigurationOptions, xml.Name{Space: media2NS, Local: "GetVideoSourceConfigurationOptions"}},
		{"Media2SetEQPreset", func(c soap.Caller) error {
			_, err := media2.SetEQPreset(ctx, c, media2.SetEQPresetConfiguration{})
			return err
		}, media2.ActionSetEQPreset, xml.Name{Space: media2NS, Local: "SetEQPresetConfiguration"}},
		{"ImagingStop", func(c soap.Caller) error {
			_, err := imaging.Stop(ctx, c, imaging.StopRequest{VideoSourceToken: "vs"})
			return err
		}, imaging.ActionStop, xml.Name{Space: imagingNS, Local: "Stop"}},
		{"SearchImageByNL", func(c soap.Caller) error {
			_, err := search.SearchImageByNL(ctx, c, search.SearchImageByNLRequest{})
			return err
		}, search.ActionSearchImageByNL, xml.Name{Space: searchNS, Local: "SearchImageByNLRequest"}},
		{"GetImageSearchResults", func(c soap.Caller) error {
			_, err := search.GetImageSearchResults(ctx, c, search.GetImageSearchResultsRequest{})
			return err
		}, search.ActionGetImageSearchResults, xml.Name{Space: searchNS, Local: "GetImageSearchResultsRequest"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := newRecorder(t)
			if err := tt.call(rec.caller()); err != nil {
				t.Fatal(err)
			}
			mediaType, params, err := mime.ParseMediaType(rec.ct)
			if err != nil {
				t.Fatal(err)
			}
			if mediaType != "application/soap+xml" || params["action"] != tt.action {
				t.Fatalf("Content-Type = %s", rec.ct)
			}
			if got := bodyElement(t, rec.body); got != tt.want {
				t.Fatalf("body element = %v, want %v\n%s", got, tt.want, rec.body)
			}
		})
	}
}

func TestImagingStopIsNotFocusStop(t *testing.T) {
	rec := newRecorder(t)
	if _, err := imaging.Stop(context.Background(), rec.caller(), imaging.StopRequest{VideoSourceToken: "vs"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec.body, "FocusStop") {
		t.Fatalf("body names FocusStop:\n%s", rec.body)
	}
}

func ptr[T any](v T) *T { return &v }

func TestSetZeroIsSent(t *testing.T) {
	ctx := context.Background()
	t.Run("AbsoluteMoveToOrigin", func(t *testing.T) {
		rec := newRecorder(t)
		_, err := ptz.AbsoluteMove(ctx, rec.caller(), ptz.AbsoluteMoveRequest{
			ProfileToken: "main",
			Position:     schema.PTZVector{PanTilt: &schema.Vector2D{X: ptr(0.0), Y: ptr(0.0)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`<tptz:Position>`, `<tt:PanTilt x="0" y="0">`} {
			if !strings.Contains(rec.body, want) {
				t.Fatalf("body missing %s\n%s", want, rec.body)
			}
		}
		if strings.Contains(rec.body, "Speed") {
			t.Fatalf("unset Speed was sent:\n%s", rec.body)
		}
	})
	t.Run("PanOnlyOmitsY", func(t *testing.T) {
		rec := newRecorder(t)
		_, err := ptz.RelativeMove(ctx, rec.caller(), ptz.RelativeMoveRequest{
			ProfileToken: "main",
			Translation:  schema.PTZVector{PanTilt: &schema.Vector2D{X: ptr(0.1)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rec.body, `<tt:PanTilt x="0.1">`) || strings.Contains(rec.body, ` y=`) {
			t.Fatalf("body:\n%s", rec.body)
		}
	})
	t.Run("StopStopsEveryAxis", func(t *testing.T) {
		rec := newRecorder(t)
		if _, err := ptz.Stop(ctx, rec.caller(), ptz.StopRequest{ProfileToken: "main"}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(rec.body, "PanTilt") || strings.Contains(rec.body, "Zoom") {
			t.Fatalf("Stop named an axis it does not stop:\n%s", rec.body)
		}
	})
	t.Run("StopOneAxis", func(t *testing.T) {
		rec := newRecorder(t)
		if _, err := ptz.Stop(ctx, rec.caller(), ptz.StopRequest{ProfileToken: "main", PanTilt: ptr(true), Zoom: ptr(false)}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rec.body, "<tptz:PanTilt>true</tptz:PanTilt>") || !strings.Contains(rec.body, "<tptz:Zoom>false</tptz:Zoom>") {
			t.Fatalf("body:\n%s", rec.body)
		}
	})
	t.Run("ForcePersistence", func(t *testing.T) {
		for _, want := range []bool{true, false} {
			rec := newRecorder(t)
			_, err := imaging.SetImagingSettings(ctx, rec.caller(), imaging.SetImagingSettingsRequest{
				VideoSourceToken: "vs",
				ForcePersistence: ptr(want),
			})
			if err != nil {
				t.Fatal(err)
			}
			text := "false"
			if want {
				text = "true"
			}
			if !strings.Contains(rec.body, "<timg:ForcePersistence>"+text+"</timg:ForcePersistence>") {
				t.Fatalf("body:\n%s", rec.body)
			}
			if !strings.Contains(rec.body, "<timg:ImagingSettings>") {
				t.Fatalf("zero ImagingSettings was dropped:\n%s", rec.body)
			}
		}
		rec := newRecorder(t)
		if _, err := imaging.SetImagingSettings(ctx, rec.caller(), imaging.SetImagingSettingsRequest{VideoSourceToken: "vs"}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(rec.body, "ForcePersistence") {
			t.Fatalf("unset ForcePersistence was sent:\n%s", rec.body)
		}
	})
	t.Run("ImagingSettingsZero", func(t *testing.T) {
		rec := newRecorder(t)
		_, err := imaging.SetImagingSettings(ctx, rec.caller(), imaging.SetImagingSettingsRequest{
			VideoSourceToken: "vs",
			ImagingSettings:  schema.ImagingSettings20{Brightness: ptr(0.0)},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rec.body, "<tt:Brightness>0</tt:Brightness>") {
			t.Fatalf("body:\n%s", rec.body)
		}
	})
	t.Run("FindRecordingsEmptyScope", func(t *testing.T) {
		rec := newRecorder(t)
		if _, err := search.FindRecordings(ctx, rec.caller(), search.FindRecordingsRequest{KeepAliveTime: "PT10S"}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rec.body, "<tse:Scope></tse:Scope>") {
			t.Fatalf("empty Scope was dropped:\n%s", rec.body)
		}
	})
	t.Run("RecordingJobPriorityZero", func(t *testing.T) {
		rec := newRecorder(t)
		_, err := recording.CreateRecordingJob(ctx, rec.caller(), recording.CreateRecordingJobRequest{
			JobConfiguration: schema.RecordingJobConfiguration{RecordingToken: "rec", Mode: "Idle", Priority: 0},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rec.body, "<tt:Priority>0</tt:Priority>") {
			t.Fatalf("Priority 0 was dropped:\n%s", rec.body)
		}
	})
}

func TestElementNamespaceComesFromSchema(t *testing.T) {
	rec := newRecorder(t)
	filter := `<wsnt:TopicExpression xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:Device</wsnt:TopicExpression>`
	_, err := event.Subscribe(context.Background(), rec.caller(), schema.WsntSubscribe{
		ConsumerReference: schema.WsaEndpointReferenceType{Address: schema.WsaAttributedURIType{Value: "http://client/notify"}},
		Filter:            &schema.WsntFilterType{Any: soap.Any{XML: filter}},
	})
	if err != nil {
		t.Fatal(err)
	}
	space, ok := elementSpace(t, rec.body, "Address")
	if !ok || space != "http://www.w3.org/2005/08/addressing" {
		t.Fatalf("Address namespace = %q\n%s", space, rec.body)
	}
	if strings.Contains(rec.body, "tt:Address") {
		t.Fatalf("Address went out in tt:\n%s", rec.body)
	}
	if !strings.Contains(rec.body, ">http://client/notify<") {
		t.Fatalf("Address text was not written as content:\n%s", rec.body)
	}
	if !strings.Contains(rec.body, filter) {
		t.Fatalf("filter was not sent as set:\n%s", rec.body)
	}
}

func TestAddressingHeader(t *testing.T) {
	rec := newRecorder(t)
	refs := soap.Any{XML: `<dom:SubscriptionId xmlns:dom="urn:example">42</dom:SubscriptionId>`}
	caller := soap.With(&soap.Transport{SkipElementCheck: true}, func(op *soap.Operation) {
		op.Endpoint = rec.srv.URL + "/pull"
		op.Header.Addressing = &soap.Addressing{ReferenceParameters: refs}
	})
	if _, err := event.PullMessages(context.Background(), caller, event.PullMessagesRequest{Timeout: "PT1S", MessageLimit: 1}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`xmlns:wsa="http://www.w3.org/2005/08/addressing"`,
		`<wsa:Action s:mustUnderstand="1">` + event.ActionPullMessages + `</wsa:Action>`,
		`<wsa:To s:mustUnderstand="1">` + rec.srv.URL + `/pull</wsa:To>`,
		`<dom:SubscriptionId wsa:IsReferenceParameter="true" xmlns:dom="urn:example">42</dom:SubscriptionId>`,
	} {
		if !strings.Contains(rec.body, want) {
			t.Fatalf("header missing %s\n%s", want, rec.body)
		}
	}
	if strings.Index(rec.body, "<s:Header>") > strings.Index(rec.body, "<s:Body>") {
		t.Fatalf("header after body:\n%s", rec.body)
	}
}

func TestAliasNamespaceIsSent(t *testing.T) {
	const camera = "http://www.onvif.org/ver10/deviceio/wsdl"
	rec := newRecorder(t)
	caller := soap.With(&soap.Transport{SkipElementCheck: true}, func(op *soap.Operation) {
		op.Endpoint = rec.srv.URL
		op.Alias = camera
	})
	if _, err := deviceio.GetVideoOutputs(context.Background(), caller, deviceio.GetVideoOutputsRequest{}); err != nil {
		t.Fatal(err)
	}
	if got := bodyElement(t, rec.body); got.Space != camera {
		t.Fatalf("body namespace = %q\n%s", got.Space, rec.body)
	}
	if strings.Contains(rec.body, "deviceIO") {
		t.Fatalf("WSDL spelling was sent:\n%s", rec.body)
	}
}

func TestRelayOperationsUseDeviceService(t *testing.T) {
	const deviceNS = "http://www.onvif.org/ver10/device/wsdl"
	for _, op := range []soap.Operation{deviceio.OpGetRelayOutputs, deviceio.OpSetRelayOutputState} {
		if op.Service != deviceNS || op.Input.Space != deviceNS {
			t.Fatalf("%s: service %q input %v", op.Name, op.Service, op.Input)
		}
	}
	if deviceio.OpGetVideoOutputs.Service != "http://www.onvif.org/ver10/deviceIO/wsdl" {
		t.Fatalf("GetVideoOutputs service = %q", deviceio.OpGetVideoOutputs.Service)
	}
}

func TestAnyRejectsMalformedXML(t *testing.T) {
	rec := newRecorder(t)
	_, err := event.CreatePullPointSubscription(context.Background(), rec.caller(), event.CreatePullPointSubscriptionRequest{
		Filter: &schema.WsntFilterType{Any: soap.Any{XML: `<a>`}},
	})
	if err == nil {
		t.Fatal("malformed filter was sent")
	}
}
