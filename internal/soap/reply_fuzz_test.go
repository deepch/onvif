package soap

import (
	"encoding/xml"
	"errors"
	"testing"
)

type fuzzReply struct {
	Issues
	Value bool   `soap:"Value,xs:boolean"`
	Name  string `soap:"Name,xs:string"`
}

// FuzzDecodeResponse feeds arbitrary bodies and statuses to the reply
// decoder with the body element check on. It must not panic, and a nil
// error means the body element was the expected one.
func FuzzDecodeResponse(f *testing.F) {
	const env = `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>`
	for _, seed := range []string{
		env + `<GetServicesResponse><Value>true</Value></GetServicesResponse></s:Body></s:Envelope>`,
		env + `<x:GetServicesResponse xmlns:x="urn:x"/></s:Body></s:Envelope>`,
		env + `<Other/></s:Body></s:Envelope>`,
		env + `<s:Fault><s:Code><s:Value>s:Sender</s:Value></s:Code></s:Fault></s:Body></s:Envelope>`,
		env + `</s:Body></s:Envelope>`,
		`<Envelope><Body><GetServicesResponse/></Body><Body/></Envelope>`,
		`not xml`,
		``,
	} {
		f.Add([]byte(seed), 200)
		f.Add([]byte(seed), 500)
	}
	expect := &expectation{
		operation: "GetServices",
		name:      xml.Name{Space: "http://www.onvif.org/ver10/device/wsdl", Local: "GetServicesResponse"},
	}
	f.Fuzz(func(t *testing.T, data []byte, status int) {
		if status < 100 || status > 599 || len(data) > MaxDocumentBytes {
			t.Skip()
		}
		var got fuzzReply
		err := decodeResponse(status, "application/soap+xml", data, &got, expect)
		var ue *UnexpectedElementError
		if errors.As(err, &ue) {
			if ue.Got.Local == "GetServicesResponse" || status >= 400 {
				t.Fatalf("unexpected element error for %q, status %d", ue.Got.Local, status)
			}
			if got.Value || got.Name != "" {
				t.Fatal("destination written on a mismatch")
			}
		}
		if err == nil {
			body, berr := locateBody(toUTF8(data, "application/soap+xml"))
			if berr != nil || !expect.accepts(body.start.Name) || status >= 400 {
				t.Fatalf("accepted body %q (status %d, locate error %v)", data, status, berr)
			}
		}
	})
}
