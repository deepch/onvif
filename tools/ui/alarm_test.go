package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/deepch/onvif"
)

// note is a fake notification as the library parses it.
func note(topic, op string, source []onvif.EventItem, data ...onvif.EventItem) onvif.Notification {
	return onvif.Notification{
		Topic:             topic,
		PropertyOperation: op,
		Time:              time.Date(2026, 1, 2, 0, 1, 30, 0, time.UTC),
		Source:            source,
		Data:              data,
		Raw:               "<wsnt:NotificationMessage/>",
	}
}

var vs1 = []onvif.EventItem{{Name: "VideoSource", Value: "VideoSource_1"}}

func state(v string) onvif.EventItem { return onvif.EventItem{Name: "State", Value: v} }

// pull applies one pull of notes, oldest first, to s the way the feed
// does and returns the rows it made, newest first.
func pull(s *eventSnapshot, notes ...onvif.Notification) []eventItem {
	items := eventItems(onvif.PullResult{Notifications: notes}, time.Now(), "")
	applyAlarms(s, items)
	s.Items = append(items, s.Items...)
	return items
}

func TestAlarmFrameFollowsMotionState(t *testing.T) {
	s := eventSnapshot{}
	const motion = "tns1:VideoSource/MotionAlarm"

	items := pull(&s, note(motion, "Changed", vs1, state("false")))
	if s.Alarm || items[0].Alarm != "clear" {
		t.Fatalf("State=false marks the player: alarm %v item %q", s.Alarm, items[0].Alarm)
	}

	items = pull(&s, note(motion, "Changed", vs1, state("true")))
	if !s.Alarm || items[0].Alarm != "active" || items[0].AlarmItem != "State" {
		t.Fatalf("State=true does not mark the player: alarm %v item %+v", s.Alarm, items[0])
	}

	pull(&s, note(motion, "Changed", vs1, state("false")))
	if s.Alarm {
		t.Fatal("a later State=false keeps the mark")
	}

	// A true then a false in one pull: the later one wins.
	pull(&s, note(motion, "Changed", vs1, state("true")), note(motion, "Changed", vs1, state("false")))
	if s.Alarm {
		t.Fatal("true then false in one pull keeps the mark")
	}
}

func TestAlarmFrameDigitsAndWords(t *testing.T) {
	const motion = "tns1:VideoSource/MotionAlarm"
	s := eventSnapshot{}
	pull(&s, note(motion, "Changed", vs1, state("1")))
	if !s.Alarm {
		t.Fatal(`State "1" does not mark the player`)
	}
	pull(&s, note(motion, "Changed", vs1, state("0")))
	if s.Alarm {
		t.Fatal(`State "0" keeps the mark`)
	}
	for _, it := range []onvif.EventItem{{Name: "IsMotion", Value: "ON"}, {Name: "logicalState", Value: "True"}, {Name: "active", Value: "1"}, {Name: "Value", Value: "on"}} {
		s := eventSnapshot{}
		pull(&s, note("tns1:RuleEngine/CellMotionDetector/Motion", "Changed", nil, it))
		if !s.Alarm {
			t.Errorf("%s=%s does not mark the player", it.Name, it.Value)
		}
	}
}

func TestAlarmFrameIgnoresOtherTopics(t *testing.T) {
	s := eventSnapshot{}
	pull(&s, note("tns1:Monitoring/ProcessorUsage", "Changed", nil, onvif.EventItem{Name: "Value", Value: "1"}, onvif.EventItem{Name: "State", Value: "true"}))
	if s.Alarm {
		t.Fatal("ProcessorUsage marks the player")
	}
	// An alarm topic without a boolean state item is not guessed.
	items := pull(&s, note("tns1:VideoSource/MotionAlarm", "Changed", vs1, onvif.EventItem{Name: "Level", Value: "true"}, onvif.EventItem{Name: "State", Value: "maybe"}))
	if s.Alarm || items[0].Alarm != "" {
		t.Fatalf("alarm topic without a boolean state marks the player: %+v", items[0])
	}
}

func TestAlarmFrameTopicsAreSeparate(t *testing.T) {
	s := eventSnapshot{}
	pull(&s,
		note("tns1:VideoSource/MotionAlarm", "Initialized", vs1, state("true")),
		note("tns1:VideoSource/GlobalSceneChange/ImagingService", "Initialized", vs1, state("false")),
		note("tns1:RuleEngine/TamperDetector/Tamper", "Changed", nil, onvif.EventItem{Name: "IsTamper", Value: "true"}),
	)
	if !s.Alarm {
		t.Fatal("active motion does not mark the player")
	}
	// Another topic going false leaves the motion active.
	pull(&s, note("tns1:RuleEngine/FieldDetector/Crossed", "Changed", nil, state("false")))
	if !s.Alarm {
		t.Fatal("a false on another topic clears the motion")
	}
	// Another channel of the same topic does not clear the first one.
	pull(&s, note("tns1:VideoSource/MotionAlarm", "Changed", []onvif.EventItem{{Name: "VideoSource", Value: "VideoSource_2"}}, state("false")))
	if !s.Alarm {
		t.Fatal("a false on another channel clears the motion")
	}
	// Deleted clears the topic.
	pull(&s, note("tns1:VideoSource/MotionAlarm", "Deleted", vs1))
	if s.Alarm {
		t.Fatal("Deleted keeps the mark")
	}

	pull(&s, note("tns1:VideoSource/MotionAlarm", "Changed", vs1, state("true")))
	clearAlarms(&s)
	if s.Alarm {
		t.Fatal("clearAlarms keeps the mark")
	}
}

// The stream carries the frame state: the fake camera sends one motion
// notification with IsMotion=true, so the snapshot is alarming; a
// disconnect turns it off.
func TestAlarmFrameOnTheEventStream(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2, nsEvents}
	cam.notification = fakeMotion
	a := fastEvents(newApp())
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)

	snap := readEvent(t, srv.URL, func(s eventSnapshot) bool { return len(s.Items) > 0 })
	if !snap.Alarm || snap.Items[0].Alarm != "active" || snap.Items[0].AlarmItem != "IsMotion" {
		t.Fatalf("motion with IsMotion=true: alarm %v item %+v", snap.Alarm, snap.Items[0])
	}
	a.stopEvents(false)
	if got, _ := a.events.current(); got.Alarm {
		t.Fatal("a stopped feed keeps the frame")
	}

	page := fetchIndex(t, srv.URL)
	for _, needle := range []string{"setAlarm(snap && snap.alarm)", `classList.toggle("is-alarm"`, "setAlarm(false)"} {
		if !strings.Contains(page, needle) {
			t.Fatalf("page missing %s", needle)
		}
	}
	css, err := os.ReadFile("app.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), ".stagebox.is-alarm .stage::after") {
		t.Fatal("app.css has no alarm frame")
	}
}

// fakeDOM is just enough of document for the event card block of
// page.html. Each node prints as one line: tag, class, and text.
const fakeDOM = `
function Node(tag) {
  this.tagName = tag; this.className = ""; this.textContent = ""; this.title = "";
  this.childNodes = []; this.attrs = {}; this.style = {}; this.dataset = {};
}
Node.prototype.appendChild = function (c) { this.childNodes.push(c); return c; };
Node.prototype.setAttribute = function (k, v) { this.attrs[k] = v; };
Node.prototype.removeAttribute = function (k) { delete this.attrs[k]; };
Node.prototype.addEventListener = function () {};
var document = { createElement: function (tag) { return new Node(tag); } };
function dump(n, depth, out) {
  out.push("  ".repeat(depth) + n.tagName + (n.className ? "." + n.className.split(" ").join(".") : "") +
    (n.childNodes.length ? "" : " " + JSON.stringify(n.textContent)));
  n.childNodes.forEach(function (c) { dump(c, depth + 1, out); });
  return out;
}
`

// renderCard runs the event card block of page.html in node with a fake
// document and returns the card as an outline.
func renderCard(t *testing.T, item eventItem) string {
	t.Helper()
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	page, err := os.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	src := string(page)
	start := strings.Index(src, "// event-card:begin")
	end := strings.Index(src, "// event-card:end")
	if start < 0 || end < start {
		t.Fatal("page.html has no event card block")
	}
	body, _ := json.Marshal(item)
	script := fakeDOM + src[start:end] + `
var ui = { open: false, rawOpen: false, toggleOpen: function () {}, toggleRaw: function () {}, copy: function () {} };
console.log(dump(eventRow(` + string(body) + `, true, ui), 0, []).join("\n"));
`
	path := filepath.Join(t.TempDir(), "card.js")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(nodeBin, path)
	cmd.Env = append(os.Environ(), "TZ=UTC")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	return string(out)
}

// The card is structured: a header with the time and the operation, the
// topic on its own line, and one row per item under Source and Data.
func TestEventCardIsStructured(t *testing.T) {
	s := eventSnapshot{}
	items := pull(&s, note("tns1:VideoSource/MotionAlarm", "Changed", vs1, state("false")))
	got := renderCard(t, items[0])
	want := `li.event-card.event-new
  div.event-head
    time.event-time "00:01:30"
    span.event-op "Changed"
  div.event-topic "VideoSource/MotionAlarm"
  div.event-group
    div.event-group-h "Source"
    dl.event-pairs
      div.event-pair
        dt.event-name "VideoSource"
        dd.event-value "VideoSource_1"
  div.event-group
    div.event-group-h "Data"
    dl.event-pairs
      div.event-pair
        dt.event-name "State"
        dd.event-value "false"
  div.event-actions
    button.quiet.sm "More"
    button.quiet.sm "XML"
`
	if got != want {
		t.Fatalf("card:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(got, "·") || strings.Contains(got, "State=false") {
		t.Fatalf("card is still one summary line:\n%s", got)
	}

	// An active state is marked; the card itself is not painted.
	items = pull(&s, note("tns1:VideoSource/MotionAlarm", "Changed", vs1, state("true")))
	got = renderCard(t, items[0])
	if !strings.Contains(got, `dd.event-value.event-on "true"`) || !strings.Contains(got, "li.event-card.event-new.is-alarm") {
		t.Fatalf("active state is not marked:\n%s", got)
	}
	if strings.Contains(got, `dd.event-value.event-on "VideoSource_1"`) {
		t.Fatalf("source is marked:\n%s", got)
	}
}
