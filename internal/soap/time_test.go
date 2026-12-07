package soap_test

import (
	"strconv"
	"testing"

	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/svc/event"
)

func TestTemporalText(t *testing.T) {
	cases := []struct {
		schema string
		in     string
		want   string
	}{
		{schema: "xs:dateTime", in: "2020-01-02T03:04:05Z", want: "2020-01-02T03:04:05Z"},
		{schema: "xs:dateTime", in: "  2020-01-02T03:04:05.123456789Z\n", want: "2020-01-02T03:04:05.123456789Z"},
		{schema: "xs:dateTime", in: "2020-01-02T03:04:05.5+07:00", want: "2020-01-02T03:04:05.5+07:00"},
		{schema: "xs:dateTime", in: "2020-01-02T03:04:05", want: "2020-01-02T03:04:05"},
		{schema: "xs:dateTime", in: "2020-01-02T03:04:05.5", want: "2020-01-02T03:04:05.5"},
		{schema: "xsd:dateTime", in: "2020-01-02T03:04:05-07:00", want: "2020-01-02T03:04:05-07:00"},
		{schema: "xs:date", in: "2020-01-02", want: "2020-01-02"},
		{schema: "xs:date", in: " 2020-01-02Z ", want: "2020-01-02Z"},
		{schema: "xs:date", in: "2020-01-02+07:00", want: "2020-01-02+07:00"},
		{schema: "xsd:date", in: "2020-01-02-07:00", want: "2020-01-02-07:00"},
		{schema: "xs:time", in: "03:04:05", want: "03:04:05"},
		{schema: "xs:time", in: "03:04:05.5", want: "03:04:05.5"},
		{schema: "xs:time", in: " 03:04:05Z ", want: "03:04:05Z"},
		{schema: "xs:time", in: "03:04:05.5-07:00", want: "03:04:05.5-07:00"},
		{schema: "xsd:time", in: "03:04:05+00:00", want: "03:04:05+00:00"},
	}
	for _, tc := range cases {
		t.Run(tc.schema+"/"+strconv.Quote(tc.in), func(t *testing.T) {
			got := decodeWhen(t, tc.schema, tc.in)
			if got.When != tc.want || got.Name != "cam" {
				t.Fatalf("decoded %+v", got)
			}
			if issues := got.DecodeIssues(); len(issues) != 0 {
				t.Fatalf("issues = %+v", issues)
			}
		})
	}
}

func TestMalformedTimeDoesNotFailResponse(t *testing.T) {
	for _, raw := range []string{"Infinity", "-Infinity", "INF", "+Inf", "not-a-time", "2020-13-02T03:04:05Z", "24:00:00", ""} {
		t.Run(strconv.Quote(raw), func(t *testing.T) {
			got := decodeWhen(t, "xs:dateTime", raw)
			if got.When != "" || got.Name != "cam" {
				t.Fatalf("decoded %+v", got)
			}
			issues := got.DecodeIssues()
			if len(issues) != 1 {
				t.Fatalf("issues = %+v", issues)
			}
			want := soap.Issue{Path: "Box/When", SchemaType: "xs:dateTime", Raw: raw}
			if issues[0] != want {
				t.Fatalf("issue = %+v, want %+v", issues[0], want)
			}
		})
	}
}

func TestTimeAttribute(t *testing.T) {
	type row struct {
		soap.Issues
		UtcTime string `soap:"UtcTime,attr,xs:dateTime"`
		Name    string `soap:"Name,xs:string"`
	}
	const doc = `<Row UtcTime="2020-01-02T03:04:05Z"><Name>cam</Name></Row>`
	var got row
	if err := soap.Decode([]byte(doc), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.UtcTime != "2020-01-02T03:04:05Z" || got.Name != "cam" || len(got.DecodeIssues()) != 0 {
		t.Fatalf("decoded %+v issues %+v", got, got.DecodeIssues())
	}
}

func TestDateTimeRequiresStringField(t *testing.T) {
	type box struct {
		soap.Issues
		When int `soap:"When,xs:dateTime"`
	}
	var got box
	err := soap.Decode([]byte(`<Box><When>2020-01-02T03:04:05Z</When></Box>`), &got)
	if err == nil {
		t.Fatal("Decode succeeded")
	}
}

func TestSimpleContentAddressAndTopic(t *testing.T) {
	const doc = `<CreatePullPointSubscriptionResponse>` +
		`<SubscriptionReference><Address>http://127.0.0.1:9/onvif/events/subscription</Address></SubscriptionReference>` +
		`<CurrentTime>2020-01-02T03:04:05Z</CurrentTime>` +
		`<TerminationTime>not-a-time</TerminationTime>` +
		`</CreatePullPointSubscriptionResponse>`
	var got event.CreatePullPointSubscriptionResponse
	if err := soap.Decode([]byte(doc), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.SubscriptionReference.Address.Value != "http://127.0.0.1:9/onvif/events/subscription" {
		t.Fatalf("address = %q", got.SubscriptionReference.Address.Value)
	}
	if got.CurrentTime != "2020-01-02T03:04:05Z" {
		t.Fatalf("current = %q", got.CurrentTime)
	}
	if got.TerminationTime != "" {
		t.Fatalf("termination = %q", got.TerminationTime)
	}
	issues := got.DecodeIssues()
	if len(issues) != 1 || issues[0].Path != "CreatePullPointSubscriptionResponse/TerminationTime" || issues[0].Raw != "not-a-time" {
		t.Fatalf("issues = %+v", issues)
	}

	const pull = `<PullMessagesResponse>` +
		`<CurrentTime>2020-01-02T03:04:05Z</CurrentTime>` +
		`<TerminationTime>2020-01-02T04:04:05Z</TerminationTime>` +
		`<NotificationMessage>` +
		`<Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:VideoSource/MotionAlarm</Topic>` +
		`<Message><Inner UtcTime="2020-01-02T03:04:05Z"/></Message>` +
		`</NotificationMessage>` +
		`</PullMessagesResponse>`
	var msgs event.PullMessagesResponse
	if err := soap.Decode([]byte(pull), &msgs); err != nil {
		t.Fatalf("Pull Decode: %v", err)
	}
	if msgs.CurrentTime != "2020-01-02T03:04:05Z" || msgs.TerminationTime != "2020-01-02T04:04:05Z" {
		t.Fatalf("times = %q %q", msgs.CurrentTime, msgs.TerminationTime)
	}
	if len(msgs.NotificationMessage) != 1 {
		t.Fatalf("messages = %+v", msgs.NotificationMessage)
	}
	topic := msgs.NotificationMessage[0].Topic
	if topic.Value != "tns1:VideoSource/MotionAlarm" || topic.Dialect != "http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet" {
		t.Fatalf("topic = %+v", topic)
	}
	if len(msgs.DecodeIssues()) != 0 {
		t.Fatalf("issues = %+v", msgs.DecodeIssues())
	}
}

func TestChildElementNamedValueStillDecodes(t *testing.T) {
	type code struct {
		soap.Issues
		Value   string `soap:"Value,xs:string"`
		Subcode string `soap:"Subcode,xs:string"`
	}
	const doc = `<Code>` + "\n\t" + `<Value>s:Sender</Value>` + "\n\t" + `<Subcode>ter:NotAuthorized</Subcode>` + "\n" + `</Code>`
	var got code
	if err := soap.Decode([]byte(doc), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Value != "s:Sender" || got.Subcode != "ter:NotAuthorized" || len(got.DecodeIssues()) != 0 {
		t.Fatalf("decoded %+v issues %+v", got, got.DecodeIssues())
	}
}

type whenBox struct {
	soap.Issues
	When string
	Name string
}

func decodeWhen(t *testing.T, schema, raw string) whenBox {
	t.Helper()
	doc := `<Box><When>` + raw + `</When><Name>cam</Name></Box>`
	switch schema {
	case "xs:dateTime":
		var got struct {
			soap.Issues
			When string `soap:"When,xs:dateTime"`
			Name string `soap:"Name,xs:string"`
		}
		if err := soap.Decode([]byte(doc), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		return whenBox{Issues: got.Issues, When: got.When, Name: got.Name}
	case "xsd:dateTime":
		var got struct {
			soap.Issues
			When string `soap:"When,xsd:dateTime"`
			Name string `soap:"Name,xs:string"`
		}
		if err := soap.Decode([]byte(doc), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		return whenBox{Issues: got.Issues, When: got.When, Name: got.Name}
	case "xs:date":
		var got struct {
			soap.Issues
			When string `soap:"When,xs:date"`
			Name string `soap:"Name,xs:string"`
		}
		if err := soap.Decode([]byte(doc), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		return whenBox{Issues: got.Issues, When: got.When, Name: got.Name}
	case "xsd:date":
		var got struct {
			soap.Issues
			When string `soap:"When,xsd:date"`
			Name string `soap:"Name,xs:string"`
		}
		if err := soap.Decode([]byte(doc), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		return whenBox{Issues: got.Issues, When: got.When, Name: got.Name}
	case "xs:time":
		var got struct {
			soap.Issues
			When string `soap:"When,xs:time"`
			Name string `soap:"Name,xs:string"`
		}
		if err := soap.Decode([]byte(doc), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		return whenBox{Issues: got.Issues, When: got.When, Name: got.Name}
	case "xsd:time":
		var got struct {
			soap.Issues
			When string `soap:"When,xsd:time"`
			Name string `soap:"Name,xs:string"`
		}
		if err := soap.Decode([]byte(doc), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		return whenBox{Issues: got.Issues, When: got.When, Name: got.Name}
	default:
		t.Fatalf("schema %s", schema)
		return whenBox{}
	}
}
