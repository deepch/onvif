package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/deepch/onvif"
)

const (
	// eventKeep is how many messages the pane keeps, newest first.
	eventKeep = 50
	// eventRetry is the wait after a failed Create or Pull before the
	// next Create. It doubles on each failure in a row up to eventRetryMax.
	eventRetry    = 5 * time.Second
	eventRetryMax = time.Minute
	// eventMinGap keeps a camera that answers a pull at once from being
	// asked again in a tight loop.
	eventMinGap = time.Second
	// eventRenew is how often the pull point is renewed. The library asks
	// for a one hour lifetime.
	eventRenew = 30 * time.Minute
	// eventStopTimeout bounds the Unsubscribe sent when the feed stops.
	eventStopTimeout = 5 * time.Second
)

// eventItem is one notification as the pane shows it.
type eventItem struct {
	// ID tells the page which row stays open while the list updates.
	ID    uint64 `json:"id"`
	Topic string `json:"topic"`
	Time  string `json:"time"`
	// Device is true when Time is a camera clock: the tt:Message UtcTime,
	// or the pull answer time when the message has none. Otherwise it is
	// the time this program received the message.
	Device bool `json:"device,omitempty"`
	// Operation is the PropertyOperation the camera sent, if any.
	Operation string      `json:"operation,omitempty"`
	Source    []eventPair `json:"source,omitempty"`
	Key       []eventPair `json:"key,omitempty"`
	Data      []eventPair `json:"data,omitempty"`
	// Raw is the NotificationMessage XML with passwords and RTSP
	// userinfo redacted.
	Raw string `json:"raw,omitempty"`
	// Alarm is "active" or "clear" when the topic is an alarm topic and
	// the message carries a boolean state item, and empty otherwise.
	// AlarmItem names that state item, so the page can mark it.
	Alarm     string `json:"alarm,omitempty"`
	AlarmItem string `json:"alarmItem,omitempty"`
}

// eventPair is one Source, Key, or Data item.
type eventPair struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// eventSnapshot is what the event stream sends to the page. State is
// off, subscribing, live, retrying, or stopped.
type eventSnapshot struct {
	State string      `json:"state"`
	Error string      `json:"error,omitempty"`
	Gap   bool        `json:"gap,omitempty"`
	Items []eventItem `json:"items"`
	// Alarm is true while at least one alarm topic is active. The page
	// draws the red frame around the player from it.
	Alarm bool `json:"alarm"`
	// active is the latest state per alarm topic and source, applied
	// oldest message first. A new snapshot starts with none.
	active map[string]bool
}

// eventFeed is one subscription and the goroutine that pulls it.
type eventFeed struct {
	sub     *onvif.Subscription
	cancel  context.CancelFunc
	done    chan struct{}
	created bool // written by the pull goroutine, read after done
}

// eventHub owns the one event subscription of this process. Pulls run on
// their own goroutine and only touch the snapshot, so a long poll never
// holds an HTTP handler or the call lock.
type eventHub struct {
	mu       sync.Mutex
	feed     *eventFeed
	snap     eventSnapshot
	changed  chan struct{}
	watchers int
	// session and endpoint let a returning page start the feed again
	// after the last page left. They are cleared when the camera changes.
	session  *onvif.Session
	endpoint string
	paused   bool
	// seq numbers the rows across feeds.
	seq uint64

	retry  time.Duration
	minGap time.Duration
	renew  time.Duration
}

func newEventHub() *eventHub {
	return &eventHub{
		snap:    eventSnapshot{State: "off", Items: []eventItem{}},
		changed: make(chan struct{}),
		retry:   eventRetry,
		minGap:  eventMinGap,
		renew:   eventRenew,
	}
}

// current returns the snapshot and a channel closed on the next change.
func (h *eventHub) current() (eventSnapshot, <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	snap := h.snap
	snap.Items = append([]eventItem{}, h.snap.Items...)
	return snap, h.changed
}

// set replaces the snapshot under h.mu and wakes the streams.
func (h *eventHub) setLocked(fn func(*eventSnapshot)) {
	fn(&h.snap)
	close(h.changed)
	h.changed = make(chan struct{})
}

// update changes the snapshot only while feed is still the live one.
func (h *eventHub) update(feed *eventFeed, fn func(*eventSnapshot)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.feed != feed {
		return
	}
	h.setLocked(fn)
}

// start subscribes to the event service at endpoint. An empty endpoint
// means the camera did not offer events: the pane is off and no event
// function is called.
func (a *app) startEvents(session *onvif.Session, endpoint string) {
	h := a.events
	a.stopEvents(false)
	h.mu.Lock()
	h.session = session
	h.endpoint = endpoint
	h.paused = false
	h.mu.Unlock()
	if endpoint == "" || session == nil {
		h.mu.Lock()
		h.setLocked(func(s *eventSnapshot) { *s = eventSnapshot{State: "off", Items: []eventItem{}} })
		h.mu.Unlock()
		return
	}
	a.runEvents(session, endpoint)
}

func (a *app) runEvents(session *onvif.Session, endpoint string) {
	h := a.events
	sub, err := onvif.NewSubscription(session, onvif.SubscriptionConfig{Endpoint: endpoint})
	if err != nil {
		h.mu.Lock()
		h.setLocked(func(s *eventSnapshot) { *s = eventSnapshot{State: "stopped", Error: err.Error(), Items: []eventItem{}} })
		h.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	feed := &eventFeed{sub: sub, cancel: cancel, done: make(chan struct{})}
	h.mu.Lock()
	// A returning page and a camera change can race. Start only for the
	// camera that is connected now, and never beside a running feed.
	if h.feed != nil || h.session != session || h.endpoint != endpoint {
		h.mu.Unlock()
		cancel()
		return
	}
	h.feed = feed
	h.setLocked(func(s *eventSnapshot) { *s = eventSnapshot{State: "subscribing", Items: []eventItem{}} })
	h.mu.Unlock()
	go a.pullEvents(ctx, feed)
}

// pullEvents creates the pull point, then pulls until ctx ends. A failed
// Create, Pull, or Renew is shown in the pane and Create is tried again.
func (a *app) pullEvents(ctx context.Context, feed *eventFeed) {
	h := a.events
	defer close(feed.done)
	var renewed time.Time
	failures := 0
	fail := func(message string) {
		failures++
		a.eventFailed(ctx, feed, message, failures)
	}
	for ctx.Err() == nil {
		if !feed.created {
			start := time.Now()
			res, err := feed.sub.Create(ctx)
			if ctx.Err() != nil {
				return
			}
			a.record("CreatePullPointSubscription", start, err, a.currentPassword())
			if err != nil {
				fail("Create failed: " + err.Error())
				continue
			}
			feed.created = true
			renewed = time.Now()
			h.update(feed, func(s *eventSnapshot) {
				s.State = "live"
				s.Error = ""
				s.Gap = s.Gap || res.Gap
			})
		}
		if time.Since(renewed) >= h.renew {
			start := time.Now()
			err := feed.sub.Renew(ctx)
			if ctx.Err() != nil {
				return
			}
			a.record("Renew", start, err, a.currentPassword())
			if err != nil {
				feed.created = false
				fail("Renew failed: " + err.Error())
				continue
			}
			renewed = time.Now()
		}
		start := time.Now()
		res, err := feed.sub.Pull(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			a.record("PullMessages", start, err, a.currentPassword())
			feed.created = false
			fail("Pull failed: " + err.Error())
			continue
		}
		failures = 0
		if len(res.Messages) > 0 {
			items := eventItems(res, time.Now(), a.currentPassword())
			h.update(feed, func(s *eventSnapshot) {
				for i := len(items) - 1; i >= 0; i-- {
					h.seq++
					items[i].ID = h.seq
				}
				s.State = "live"
				s.Error = ""
				s.Gap = s.Gap || res.Gap
				applyAlarms(s, items)
				s.Items = append(items, s.Items...)
				if len(s.Items) > eventKeep {
					s.Items = s.Items[:eventKeep]
				}
			})
		}
		if gap := h.minGap - time.Since(start); gap > 0 {
			wait(ctx, gap)
		}
	}
}

// eventFailed shows message in the pane and waits before the next
// Create. The wait doubles with each failure in a row.
func (a *app) eventFailed(ctx context.Context, feed *eventFeed, message string, failures int) {
	message = scrub(message, a.currentPassword(), "")
	a.events.update(feed, func(s *eventSnapshot) {
		s.State = "retrying"
		s.Error = message
		clearAlarms(s)
	})
	wait(ctx, retryDelay(a.events.retry, failures))
}

func retryDelay(base time.Duration, failures int) time.Duration {
	d := base
	for i := 1; i < failures && d < eventRetryMax; i++ {
		d *= 2
	}
	return min(d, eventRetryMax)
}

func wait(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// eventItems turns one pull into pane rows, newest first. A message
// without its own UtcTime takes the camera clock of the pull answer when
// there is one. Raw XML and item values are redacted with password.
func eventItems(res onvif.PullResult, received time.Time, password string) []eventItem {
	when := received.UTC()
	device := false
	if !res.CurrentTime.IsZero() {
		when = res.CurrentTime.UTC()
		device = true
	}
	notes := res.Notifications
	if len(notes) == 0 {
		for _, m := range res.Messages {
			notes = append(notes, onvif.Notification{Topic: val(m.Topic).Value})
		}
	}
	var secrets []string
	if password != "" {
		secrets = []string{password}
	}
	items := make([]eventItem, 0, len(notes))
	for i := len(notes) - 1; i >= 0; i-- {
		n := notes[i]
		topic := strings.Join(strings.Fields(n.Topic), " ")
		if topic == "" {
			topic = "(no topic)"
		}
		item := eventItem{
			Topic:     redactXML(topic, secrets),
			Time:      when.Format(time.RFC3339),
			Device:    device,
			Operation: n.PropertyOperation,
			Source:    eventPairs(n.Source, secrets),
			Key:       eventPairs(n.Key, secrets),
			Data:      eventPairs(n.Data, secrets),
			Raw:       redactXML(n.Raw, secrets),
		}
		if !n.Time.IsZero() {
			item.Time = n.Time.UTC().Format(time.RFC3339Nano)
			item.Device = true
		}
		items = append(items, item)
	}
	return items
}

func eventPairs(in []onvif.EventItem, secrets []string) []eventPair {
	if len(in) == 0 {
		return nil
	}
	out := make([]eventPair, len(in))
	for i, it := range in {
		out[i] = eventPair{Name: redactXML(it.Name, secrets), Value: redactXML(it.Value, secrets)}
	}
	return out
}

// stopEvents ends the pull goroutine and unsubscribes the pull point.
// pause keeps the camera so a page that comes back can subscribe again.
func (a *app) stopEvents(pause bool) {
	h := a.events
	h.mu.Lock()
	feed := h.feed
	h.feed = nil
	if pause {
		h.paused = h.endpoint != ""
	} else {
		h.session = nil
		h.endpoint = ""
		h.paused = false
	}
	if feed != nil {
		h.setLocked(func(s *eventSnapshot) {
			s.State = "stopped"
			s.Error = ""
			clearAlarms(s)
		})
	}
	h.mu.Unlock()
	if feed == nil {
		return
	}
	feed.cancel()
	<-feed.done
	if !feed.created {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), eventStopTimeout)
	defer cancel()
	start := time.Now()
	err := feed.sub.Unsubscribe(ctx)
	a.record("Unsubscribe", start, err, a.currentPassword())
}

// watch counts a page holding the event stream. A page that returns
// after the last one left starts the paused feed again.
func (a *app) watchEvents() {
	h := a.events
	h.mu.Lock()
	h.watchers++
	restart := h.paused && h.feed == nil && h.session != nil && h.endpoint != ""
	session, endpoint := h.session, h.endpoint
	if restart {
		h.paused = false
	}
	h.mu.Unlock()
	if restart {
		a.runEvents(session, endpoint)
	}
}

// unwatch stops and unsubscribes the feed when the last page left.
func (a *app) unwatchEvents() {
	h := a.events
	h.mu.Lock()
	h.watchers--
	last := h.watchers == 0
	h.mu.Unlock()
	if last {
		a.stopEvents(true)
	}
}

// handleEvents is a server-sent event stream of the event pane. Each
// message is the whole snapshot. Closing the page ends the stream, and
// the last stream to end unsubscribes.
func (a *app) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming is not supported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	a.watchEvents()
	defer a.unwatchEvents()
	for {
		snap, changed := a.events.current()
		snap.Error = scrub(snap.Error, a.currentPassword(), "")
		body, _ := json.Marshal(snap)
		if _, err := w.Write([]byte("data: " + string(body) + "\n\n")); err != nil {
			return
		}
		flusher.Flush()
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		case <-a.quit:
			return
		}
	}
}
