package onvif

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/deepch/onvif/svc/event"
)

const motionNotification = `<wsnt:NotificationMessage>` +
	`<wsnt:Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic>` +
	`<wsnt:Message><tt:Message UtcTime="2020-06-01T00:00:29.5Z" PropertyOperation="Changed">` +
	`<tt:Source>` +
	`<tt:SimpleItem Name="VideoSourceConfigurationToken" Value="VideoSourceToken"/>` +
	`<tt:SimpleItem Name="Rule" Value="MyMotionDetectorRule"/>` +
	`</tt:Source>` +
	`<tt:Key><tt:SimpleItem Name="Channel" Value="1"/></tt:Key>` +
	`<tt:Data>` +
	`<tt:SimpleItem Name="IsMotion" Value="true"/>` +
	`<tt:ElementItem Name="Layout"><tt:CellLayout Columns="22" Rows="15"/></tt:ElementItem>` +
	`</tt:Data>` +
	`</tt:Message></wsnt:Message>` +
	`</wsnt:NotificationMessage>`

func notificationPullXML(messages ...string) string {
	return soapEnvelope(
		`<tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"` +
			` xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:tt="http://www.onvif.org/ver10/schema"` +
			` xmlns:tns1="http://www.onvif.org/ver10/topics">` +
			`<tev:CurrentTime>2020-06-01T00:00:30Z</tev:CurrentTime>` +
			`<tev:TerminationTime>2020-06-01T01:00:00Z</tev:TerminationTime>` +
			strings.Join(messages, "") +
			`</tev:PullMessagesResponse>`)
}

func TestPullKeepsNotificationItemsAndRawXML(t *testing.T) {
	plain := `<wsnt:NotificationMessage><wsnt:Topic>tns1:Monitoring/ProcessorUsage</wsnt:Topic>` +
		`<wsnt:Message><tt:Message UtcTime="2020-06-01T00:00:30Z">` +
		`<tt:Source><tt:SimpleItem Name="Token" Value="Processor"/></tt:Source>` +
		`<tt:Data><tt:SimpleItem Name="Value" Value="12.5"/></tt:Data>` +
		`</tt:Message></wsnt:Message></wsnt:NotificationMessage>`
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch soapActionOf(r) {
		case event.ActionCreatePullPointSubscription:
			writePullXML(w, http.StatusOK, createPullPointXML(srv.URL+"/onvif/events/sub"))
		case event.ActionPullMessages:
			writePullXML(w, http.StatusOK, notificationPullXML(motionNotification, plain))
		default:
			http.Error(w, "unexpected", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	s := newPullSubscription(t, srv.URL+"/onvif/events")
	ctx := context.Background()
	if _, err := s.Create(ctx); err != nil {
		t.Fatal(err)
	}
	res, err := s.Pull(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Messages) != 2 || len(res.Notifications) != 2 {
		t.Fatalf("messages = %d, notifications = %d", len(res.Messages), len(res.Notifications))
	}
	n := res.Notifications[0]
	if n.Topic != "tns1:RuleEngine/CellMotionDetector/Motion" {
		t.Errorf("Topic = %q", n.Topic)
	}
	if want := time.Date(2020, 6, 1, 0, 0, 29, 500000000, time.UTC); !n.Time.Equal(want) {
		t.Errorf("Time = %v", n.Time)
	}
	if n.PropertyOperation != "Changed" {
		t.Errorf("PropertyOperation = %q", n.PropertyOperation)
	}
	wantSource := []EventItem{{"VideoSourceConfigurationToken", "VideoSourceToken"}, {"Rule", "MyMotionDetectorRule"}}
	if !sameItems(n.Source, wantSource) {
		t.Errorf("Source = %+v", n.Source)
	}
	if !sameItems(n.Key, []EventItem{{"Channel", "1"}}) {
		t.Errorf("Key = %+v", n.Key)
	}
	wantData := []EventItem{{"IsMotion", "true"}, {"Layout", `<CellLayout Columns="22" Rows="15"></CellLayout>`}}
	if !sameItems(n.Data, wantData) {
		t.Errorf("Data = %+v", n.Data)
	}
	if n.Raw != motionNotification {
		t.Errorf("Raw = %q", n.Raw)
	}
	second := res.Notifications[1]
	if second.Topic != "tns1:Monitoring/ProcessorUsage" || second.PropertyOperation != "" ||
		!sameItems(second.Data, []EventItem{{"Value", "12.5"}}) || second.Raw != plain {
		t.Errorf("second = %+v", second)
	}
}

func TestParseNotificationsStopsAtBrokenXML(t *testing.T) {
	body := notificationPullXML(motionNotification, `<wsnt:NotificationMessage><wsnt:Topic>x`)
	got := parseNotifications([]byte(body))
	if len(got) != 1 || got[0].Raw != motionNotification {
		t.Fatalf("got %+v", got)
	}
}

func sameItems(got, want []EventItem) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
