package scripted

import (
	"bytes"
	"encoding/xml"
	"net/http"
	"strings"
	"time"
)

const (
	eventNS        = "http://www.onvif.org/ver10/events/wsdl"
	wsntNS         = "http://docs.oasis-open.org/wsn/b-2"
	wsaNS          = "http://www.w3.org/2005/08/addressing"
	subscriptionNS = "http://docs.oasis-open.org/wsn/bw-2/SubscriptionManager"

	media1Token = "media1-token"
	media2Token = "media2-token"
	media1Name  = "Media1"
	media2Name  = "Media2"
	media1URI   = "rtsp://example.test/media1"
	media2URI   = "rtsp://example.test/media2"

	// streamTimeout is the Media GetStreamUri MediaUri timeout.
	streamTimeout = "PT60S"

	// subscriptionPath is the pull-point address on this server.
	subscriptionPath = "/onvif/events/subscription"

	// subscriptionLife is how far the termination time sits past the
	// current time on create, pull, and renew.
	subscriptionLife = time.Hour
)

func serveProfiles(w http.ResponseWriter, space string) {
	switch space {
	case MediaNamespace:
		writeSOAP(w, media1Profiles(), MediaNamespace+"/GetProfilesResponse")
	case Media2Namespace:
		writeSOAP(w, media2Profiles(), Media2Namespace+"/GetProfilesResponse")
	default:
		writeFault(w, "The operation is not supported.")
	}
}

func serveStreamURI(w http.ResponseWriter, space string, body []byte, uri string) {
	token, ok := profileToken(body)
	switch space {
	case MediaNamespace:
		if !ok || token != media1Token {
			writeFault(w, "The profile token is not known.")
			return
		}
		if uri == "" {
			uri = media1URI
		}
		writeSOAP(w, media1StreamURI(uri), MediaNamespace+"/GetStreamUriResponse")
	case Media2Namespace:
		if !ok || token != media2Token {
			writeFault(w, "The profile token is not known.")
			return
		}
		if uri == "" {
			uri = media2URI
		}
		writeSOAP(w, media2StreamURI(uri), Media2Namespace+"/GetStreamUriResponse")
	default:
		writeFault(w, "The operation is not supported.")
	}
}

func profileToken(body []byte) (string, bool) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	var buf strings.Builder
	capture := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "ProfileToken" && !capture {
				capture = true
				buf.Reset()
			}
		case xml.CharData:
			if capture {
				buf.Write(t)
			}
		case xml.EndElement:
			if capture && t.Name.Local == "ProfileToken" {
				return strings.TrimSpace(buf.String()), true
			}
		}
	}
}

func serviceEnvelope(body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<s:Envelope xmlns:s="` + soapNS + `">` +
		`<s:Body>` + body + `</s:Body></s:Envelope>`
}

func media1Profiles() string {
	return serviceEnvelope(
		`<trt:GetProfilesResponse xmlns:trt="` + MediaNamespace + `" xmlns:tt="` + schemaNS + `">` +
			`<trt:Profiles token="` + media1Token + `">` +
			`<tt:Name>` + media1Name + `</tt:Name>` +
			`</trt:Profiles>` +
			`</trt:GetProfilesResponse>`,
	)
}

func media2Profiles() string {
	return serviceEnvelope(
		`<tr2:GetProfilesResponse xmlns:tr2="` + Media2Namespace + `">` +
			`<tr2:Profiles token="` + media2Token + `">` +
			`<tr2:Name>` + media2Name + `</tr2:Name>` +
			`</tr2:Profiles>` +
			`</tr2:GetProfilesResponse>`,
	)
}

func media1StreamURI(uri string) string {
	return serviceEnvelope(
		`<trt:GetStreamUriResponse xmlns:trt="` + MediaNamespace + `" xmlns:tt="` + schemaNS + `">` +
			`<trt:MediaUri>` +
			`<tt:Uri>` + escape(uri) + `</tt:Uri>` +
			`<tt:InvalidAfterConnect>false</tt:InvalidAfterConnect>` +
			`<tt:InvalidAfterReboot>false</tt:InvalidAfterReboot>` +
			`<tt:Timeout>` + streamTimeout + `</tt:Timeout>` +
			`</trt:MediaUri>` +
			`</trt:GetStreamUriResponse>`,
	)
}

func media2StreamURI(uri string) string {
	return serviceEnvelope(
		`<tr2:GetStreamUriResponse xmlns:tr2="` + Media2Namespace + `">` +
			`<tr2:Uri>` + escape(uri) + `</tr2:Uri>` +
			`</tr2:GetStreamUriResponse>`,
	)
}

func serviceClock() (current, termination time.Time) {
	current = time.Now().UTC().Truncate(time.Second)
	termination = current.Add(subscriptionLife)
	return current, termination
}

func xsDateTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

func pullPointSubscriptionResponse(base string) string {
	current, termination := serviceClock()
	return serviceEnvelope(
		`<tev:CreatePullPointSubscriptionResponse xmlns:tev="` + eventNS + `" xmlns:wsa="` + wsaNS + `" xmlns:wsnt="` + wsntNS + `">` +
			`<tev:SubscriptionReference>` +
			`<wsa:Address>` + escape(base+subscriptionPath) + `</wsa:Address>` +
			`</tev:SubscriptionReference>` +
			`<wsnt:CurrentTime>` + xsDateTime(current) + `</wsnt:CurrentTime>` +
			`<wsnt:TerminationTime>` + xsDateTime(termination) + `</wsnt:TerminationTime>` +
			`</tev:CreatePullPointSubscriptionResponse>`,
	)
}

func pullMessagesResponse() string {
	current, termination := serviceClock()
	when := xsDateTime(current)
	return serviceEnvelope(
		`<tev:PullMessagesResponse xmlns:tev="` + eventNS + `" xmlns:wsnt="` + wsntNS + `" xmlns:tt="` + schemaNS + `">` +
			`<tev:CurrentTime>` + when + `</tev:CurrentTime>` +
			`<tev:TerminationTime>` + xsDateTime(termination) + `</tev:TerminationTime>` +
			`<wsnt:NotificationMessage>` +
			`<wsnt:Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:VideoSource/MotionAlarm</wsnt:Topic>` +
			`<wsnt:Message><tt:Message UtcTime="` + when + `" PropertyOperation="Changed"/></wsnt:Message>` +
			`</wsnt:NotificationMessage>` +
			`</tev:PullMessagesResponse>`,
	)
}

func renewResponse() string {
	_, termination := serviceClock()
	return serviceEnvelope(
		`<wsnt:RenewResponse xmlns:wsnt="` + wsntNS + `">` +
			`<wsnt:TerminationTime>` + xsDateTime(termination) + `</wsnt:TerminationTime>` +
			`</wsnt:RenewResponse>`,
	)
}

func unsubscribeResponse() string {
	return serviceEnvelope(
		`<wsnt:UnsubscribeResponse xmlns:wsnt="` + wsntNS + `"></wsnt:UnsubscribeResponse>`,
	)
}
