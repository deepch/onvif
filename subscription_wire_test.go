package onvif

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/onvif/internal/soap"
)

// pullCam is an event service with one pull point whose PullMessages can
// be held open.
type pullCam struct {
	srv     *httptest.Server
	hold    chan struct{}
	mu      sync.Mutex
	bodies  map[string][]string
	pulling chan struct{}
}

const pullNotification = `<wsnt:NotificationMessage>` +
	`<wsnt:Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic>` +
	`<wsnt:Message><tt:Message UtcTime="2026-12-08T14:43:55" PropertyOperation="Changed">` +
	`<tt:Source><tt:SimpleItem Name="VideoSourceConfigurationToken" Value="vsc1"/></tt:Source>` +
	`<tt:Data><tt:SimpleItem Name="IsMotion" Value="true"/></tt:Data>` +
	`</tt:Message></wsnt:Message></wsnt:NotificationMessage>`

func newPullCam(t *testing.T) *pullCam {
	t.Helper()
	c := &pullCam{hold: make(chan struct{}), bodies: map[string][]string{}, pulling: make(chan struct{}, 8)}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body := string(b)
		el := soapBodyElement(body).Local
		c.mu.Lock()
		c.bodies[el] = append(c.bodies[el], body)
		c.mu.Unlock()
		const ns = `xmlns:tev="http://www.onvif.org/ver10/events/wsdl" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:wsa="http://www.w3.org/2005/08/addressing" xmlns:tt="http://www.onvif.org/ver10/schema" xmlns:tns1="http://www.onvif.org/ver10/topics"`
		switch el {
		case "CreatePullPointSubscription":
			writeEnvelope(w, `<tev:CreatePullPointSubscriptionResponse `+ns+`>`+
				`<tev:SubscriptionReference><wsa:Address>`+c.srv.URL+`/pull/1</wsa:Address>`+
				`<wsa:ReferenceParameters><dom:SubscriptionId xmlns:dom="urn:example">7</dom:SubscriptionId></wsa:ReferenceParameters></tev:SubscriptionReference>`+
				`<wsnt:CurrentTime>2026-12-08T14:43:00Z</wsnt:CurrentTime><wsnt:TerminationTime>2026-12-08T15:43:00Z</wsnt:TerminationTime>`+
				`</tev:CreatePullPointSubscriptionResponse>`)
		case "PullMessages":
			c.pulling <- struct{}{}
			if strings.Contains(body, "<tev:MessageLimit>99</tev:MessageLimit>") {
				select {
				case <-c.hold:
				case <-r.Context().Done():
					return
				}
			}
			writeEnvelope(w, `<tev:PullMessagesResponse `+ns+`><tev:CurrentTime>2026-12-08T14:44:00Z</tev:CurrentTime>`+
				`<tev:TerminationTime>2026-12-08T15:43:00Z</tev:TerminationTime>`+pullNotification+`</tev:PullMessagesResponse>`)
		case "Renew":
			writeEnvelope(w, `<wsnt:RenewResponse `+ns+`><wsnt:TerminationTime>2026-12-08T15:50:00Z</wsnt:TerminationTime><wsnt:CurrentTime>2026-12-08T14:50:00Z</wsnt:CurrentTime></wsnt:RenewResponse>`)
		case "Unsubscribe":
			writeEnvelope(w, `<wsnt:UnsubscribeResponse `+ns+`/>`)
		default:
			writeEnvelope(w, replyFor(el))
		}
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *pullCam) last(el string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.bodies[el]
	if len(list) == 0 {
		return ""
	}
	return list[len(list)-1]
}

func TestPullKeepsEventData(t *testing.T) {
	cam := newPullCam(t)
	sub, err := NewSubscription(&soap.Transport{}, SubscriptionConfig{
		Endpoint: cam.srv.URL + "/events",
		Filter:   TopicFilter("tns1:RuleEngine//."),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := sub.Create(ctx); err != nil {
		t.Fatal(err)
	}
	create := cam.last("CreatePullPointSubscription")
	if !strings.Contains(create, `<wsnt:TopicExpression`) || !strings.Contains(create, `tns1:RuleEngine//.</wsnt:TopicExpression>`) {
		t.Fatalf("filter not sent:\n%s", create)
	}
	res, err := sub.Pull(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || len(res.Messages) != 1 {
		t.Fatalf("result = %+v", res)
	}
	ev := res.Events[0]
	if ev.Topic != "tns1:RuleEngine/CellMotionDetector/Motion" || ev.PropertyOperation != "Changed" {
		t.Fatalf("event = %+v", ev)
	}
	if !ev.UtcTime.Equal(time.Date(2026, 12, 8, 14, 43, 55, 0, time.UTC)) {
		t.Fatalf("UtcTime = %s", ev.UtcTime)
	}
	if len(ev.Source) != 1 || ev.Source[0] != (EventItem{Name: "VideoSourceConfigurationToken", Value: "vsc1"}) {
		t.Fatalf("Source = %+v", ev.Source)
	}
	if len(ev.Data) != 1 || ev.Data[0] != (EventItem{Name: "IsMotion", Value: "true"}) {
		t.Fatalf("Data = %+v", ev.Data)
	}
	if !strings.Contains(res.Messages[0].Message.Any.XML, `Name="IsMotion"`) {
		t.Fatalf("raw message lost: %q", res.Messages[0].Message.Any.XML)
	}

	pull := cam.last("PullMessages")
	for _, want := range []string{
		`<wsa:Action s:mustUnderstand="1">http://www.onvif.org/ver10/events/wsdl/PullPointSubscription/PullMessagesRequest</wsa:Action>`,
		`<wsa:To s:mustUnderstand="1">` + cam.srv.URL + `/pull/1</wsa:To>`,
		`wsa:IsReferenceParameter="true"`,
		`>7</dom:SubscriptionId>`,
	} {
		if !strings.Contains(pull, want) {
			t.Fatalf("pull header missing %s:\n%s", want, pull)
		}
	}
	if err := sub.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cam.last("Renew"), "IsReferenceParameter") {
		t.Fatalf("renew without reference parameters:\n%s", cam.last("Renew"))
	}
}

// Renew and Unsubscribe do not wait for a long poll in flight, and
// Unsubscribe ends it.
func TestRenewAndUnsubscribeDoNotWaitForPull(t *testing.T) {
	cam := newPullCam(t)
	sub, err := NewSubscription(&soap.Transport{}, SubscriptionConfig{
		Endpoint:     cam.srv.URL + "/events",
		PullTimeout:  30 * time.Second,
		MessageLimit: 99,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := sub.Create(ctx); err != nil {
		t.Fatal(err)
	}
	pulled := make(chan error, 1)
	go func() {
		_, err := sub.Pull(ctx)
		pulled <- err
	}()
	select {
	case <-cam.pulling:
	case <-time.After(2 * time.Second):
		t.Fatal("pull did not start")
	}

	renewed := make(chan error, 1)
	go func() { renewed <- sub.Renew(ctx) }()
	select {
	case err := <-renewed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Renew waited for the long poll")
	}

	unsubscribed := make(chan error, 1)
	go func() { unsubscribed <- sub.Unsubscribe(ctx) }()
	select {
	case err := <-unsubscribed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Unsubscribe waited for the long poll")
	}
	select {
	case err := <-pulled:
		if err == nil {
			t.Fatal("pull on an unsubscribed pull point succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Unsubscribe did not end the pull")
	}
	if _, err := sub.Pull(ctx); !errors.Is(err, errSubscriptionClosed) {
		t.Fatalf("pull after unsubscribe: %v", err)
	}
}
