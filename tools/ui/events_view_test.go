package main

import (
	"strings"
	"testing"
	"time"

	"github.com/deepch/onvif"
)

// fakeMotion is a notification with Source, Key, Data, a time, and a
// password carried in a stream URL and in a plain item value.
const fakeMotion = `<wsnt:NotificationMessage>` +
	`<wsnt:Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic>` +
	`<wsnt:Message><tt:Message UtcTime="2026-01-02T01:02:05Z" PropertyOperation="Changed">` +
	`<tt:Source><tt:SimpleItem Name="VideoSourceConfigurationToken" Value="vsc1"/><tt:SimpleItem Name="Rule" Value="Motion1"/></tt:Source>` +
	`<tt:Key><tt:SimpleItem Name="Channel" Value="1"/></tt:Key>` +
	`<tt:Data><tt:SimpleItem Name="IsMotion" Value="true"/>` +
	`<tt:SimpleItem Name="Clip" Value="rtsp://admin:` + testPassword + `@camera.invalid/clip"/>` +
	`<tt:SimpleItem Name="Note" Value="` + testPassword + `"/></tt:Data>` +
	`</tt:Message></wsnt:Message></wsnt:NotificationMessage>`

// The event stream carries the items of each notification and its raw
// XML, with the password redacted.
func TestEventsShowItemsAndRawXML(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2, nsEvents}
	cam.notification = fakeMotion
	a := fastEvents(newApp())
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)

	snap := readEvent(t, srv.URL, func(s eventSnapshot) bool { return len(s.Items) > 0 })
	it := snap.Items[0]
	if it.Topic != "tns1:RuleEngine/CellMotionDetector/Motion" || it.Time != "2026-01-02T01:02:05Z" || !it.Device || it.Operation != "Changed" || it.ID == 0 {
		t.Fatalf("event item %+v", it)
	}
	if got := pairsText(it.Source); got != "VideoSourceConfigurationToken=vsc1,Rule=Motion1" {
		t.Errorf("source %s", got)
	}
	if got := pairsText(it.Key); got != "Channel=1" {
		t.Errorf("key %s", got)
	}
	if got := pairsText(it.Data); got != "IsMotion=true,Clip=rtsp://REDACTED@camera.invalid/clip,Note=REDACTED" {
		t.Errorf("data %s", got)
	}
	for _, needle := range []string{`<wsnt:NotificationMessage>`, `UtcTime="2026-01-02T01:02:05Z"`, `<tt:SimpleItem Name="Rule" Value="Motion1"/>`, `rtsp://REDACTED@camera.invalid/clip`, `Name="Note" Value="REDACTED"`} {
		if !strings.Contains(it.Raw, needle) {
			t.Errorf("raw XML missing %s:\n%s", needle, it.Raw)
		}
	}
	if strings.Contains(it.Raw, testPassword) || strings.Contains(it.Raw, "admin:") {
		t.Fatalf("raw XML leaks the password:\n%s", it.Raw)
	}

	// The page renders the items, the summary, and a copyable raw view.
	page := fetchIndex(t, srv.URL)
	for _, needle := range []string{"function eventRow(", "eventSummary(item)", "item.raw", `"Copy XML"`, "PropertyOperation: "} {
		if !strings.Contains(page, needle) {
			t.Fatalf("page missing %s", needle)
		}
	}
}

// Rows are newest first, numbered across pulls, and a message without
// its own time takes the pull answer time.
func TestEventItemsOrderAndTime(t *testing.T) {
	res := onvif.PullResult{
		CurrentTime: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Notifications: []onvif.Notification{
			{Topic: "tns1:A", Data: []onvif.EventItem{{Name: "V", Value: "1"}}},
			{Topic: "tns1:B", Time: time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC), Raw: "<x/>"},
		},
	}
	items := eventItems(res, time.Now(), "")
	if len(items) != 2 || items[0].Topic != "tns1:B" || items[1].Topic != "tns1:A" {
		t.Fatalf("items %+v", items)
	}
	if items[0].Time != "2026-01-02T03:04:06Z" || items[1].Time != "2026-01-02T03:04:05Z" || !items[1].Device {
		t.Fatalf("times %+v", items)
	}
	if pairsText(items[1].Data) != "V=1" || items[0].Raw != "<x/>" {
		t.Fatalf("items %+v", items)
	}
}

func pairsText(pairs []eventPair) string {
	parts := make([]string, len(pairs))
	for i, p := range pairs {
		parts[i] = p.Name + "=" + p.Value
	}
	return strings.Join(parts, ",")
}
