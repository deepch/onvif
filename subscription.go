package onvif

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/event"
)

const (
	// defaultTermination is the relative lifetime asked of a new pull point.
	defaultTermination = time.Hour

	// defaultPullTimeout is the PullMessages Timeout. The event service
	// must accept a timeout of at least one minute.
	defaultPullTimeout = time.Minute

	// httpTimeoutMargin is added to the pull timeout so the HTTP client
	// waits longer than the device holds the long poll.
	httpTimeoutMargin = 10 * time.Second

	defaultMessageLimit = 10

	// fallbackPullTimeout and fallbackMessageLimit are tried when a
	// device rejects the asked timeout or limit and does not say what
	// it allows. shortPullTimeout is the try after that.
	fallbackPullTimeout  = 5 * time.Second
	shortPullTimeout     = time.Second
	fallbackMessageLimit = 1

	// xsDateTimeLayout is UTC xs:dateTime with a Z suffix. Some devices
	// reject a numeric zone offset on Renew.
	xsDateTimeLayout = "2006-01-02T15:04:05Z"
)

var (
	errNoCaller           = errors.New("onvif: subscription has no caller")
	errNoEndpoint         = errors.New("onvif: event service address is empty")
	errNoPullPoint        = errors.New("onvif: pull point is not created")
	errSubscriptionClosed = errors.New("onvif: subscription is closed")
	errNoAddress          = errors.New("onvif: pull point has no address")
	errReplaced           = errors.New("onvif: pull point was replaced or closed during the call")
)

// TopicConcreteSet is the ONVIF topic expression dialect that names one
// topic or a set of topics joined with |.
const TopicConcreteSet = "http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet"

const (
	wsnNamespace    = "http://docs.oasis-open.org/wsn/b-2"
	topicsNamespace = "http://www.onvif.org/ver10/topics"
)

// TopicFilter returns a subscription filter that selects the topics in
// expr, written in the ConcreteSet dialect with the tns1 prefix for the
// ONVIF topic namespace, for example tns1:RuleEngine//..
func TopicFilter(expr string) string {
	var b strings.Builder
	b.WriteString(`<wsnt:TopicExpression xmlns:wsnt="`)
	b.WriteString(wsnNamespace)
	b.WriteString(`" xmlns:tns1="`)
	b.WriteString(topicsNamespace)
	b.WriteString(`" Dialect="`)
	b.WriteString(TopicConcreteSet)
	b.WriteString(`">`)
	_ = xml.EscapeText(&b, []byte(expr))
	b.WriteString(`</wsnt:TopicExpression>`)
	return b.String()
}

// SubscriptionConfig selects the event service and the lifetimes the
// client asks for.
type SubscriptionConfig struct {
	// Endpoint is the event service address. CreatePullPointSubscription
	// is sent there. Pull, renew, and unsubscribe go to the pull-point
	// address the device returns.
	Endpoint string

	// Termination is the subscription lifetime asked as a relative time.
	// Zero uses one hour.
	Termination time.Duration

	// PullTimeout is the PullMessages Timeout stored on the subscription.
	// Zero uses one minute. The HTTP client timeout kept beside it is
	// longer.
	PullTimeout time.Duration

	// MessageLimit is the PullMessages message limit. Zero uses 10.
	MessageLimit int

	// Filter is the content of the wsnt:Filter element, as XML, such as
	// the text TopicFilter returns. It is sent as given. Empty sends no
	// filter.
	Filter string
}

// Subscription is an explicit pull-point event subscription.
//
// Create, Pull, Renew, and Unsubscribe talk to the device. Connect does
// not subscribe. The PullMessages timeout is stored, and the HTTP client
// timeout beside it is longer, so the long poll stays up while the device
// holds it. When the device rejects that timeout or the message limit,
// Pull tries the same pull point again and stores the values that
// succeed. When the device shortens a relative termination to less than
// half of the lifetime that was asked, the next Renew sends an absolute
// time. A failed pull followed by a new subscription reports the gap.
//
// No lock is held while a call is on the wire. Renew and Unsubscribe do
// not wait for a long poll in flight; Unsubscribe cancels it. Calls on
// the pull point carry the WS-Addressing Action and To headers and the
// reference parameters of the subscription reference.
type Subscription struct {
	mu        sync.Mutex
	lifecycle chan struct{}

	caller        soap.Caller
	eventEndpoint string
	filter        string

	pullEndpoint string
	pullRefs     soap.Any
	// gen changes when the pull point is replaced or closed. A call
	// started on an older pull point does not change the state.
	gen uint64

	termination time.Duration
	// pullTimeout is the Timeout element of PullMessages.
	// httpTimeout is the HTTP client timeout for that call.
	pullTimeout time.Duration
	httpTimeout time.Duration
	limit       int

	// absolute is set when a relative termination comes back shorter
	// than half of what was asked. deviceCurrent is the device clock
	// from the latest response that carried one.
	absolute      bool
	deviceCurrent time.Time
	renewAt       time.Time
	lease         time.Duration

	// pullFailed records a pull that returned an error. gapPending is
	// reported on the replacement subscription and on the next pull.
	pullFailed bool
	gapPending bool
	closed     bool

	pulls map[uint64]context.CancelFunc
	next  uint64
}

// CreateResult is the pull point the device assigned.
type CreateResult struct {
	Address         string
	CurrentTime     time.Time
	TerminationTime time.Time

	// Gap is true when this pull point replaces a subscription whose
	// pull failed. Notifications from the interval between the two
	// subscriptions were not delivered.
	Gap bool

	// Issues lists fields of the answer that did not parse.
	Issues []DecodeIssue
}

// PullResult is one PullMessages response.
//
// Messages are the notifications as the device sent them; the content of
// each Message element is kept as XML in Message.Any. Events is the same
// list read as ONVIF event messages.
type PullResult struct {
	Messages []schema.WsntNotificationMessageHolderType
	// Notifications holds each message as the device sent it: the topic,
	// the tt:Message time, PropertyOperation, Source, Key, and Data items,
	// and the raw XML. It follows the order of the response. When the
	// response body could not be read again, only Topic is set.
	Notifications []Notification
	// Events is each message read through the schema codec as an ONVIF
	// tt:Message.
	Events          []Event
	CurrentTime     time.Time
	TerminationTime time.Time

	// Gap is true when these messages are the first pull after a failed
	// pull and a new subscription. The gap stays visible on this result.
	Gap bool

	// Issues lists fields of the answer, and of each event message, that
	// did not parse.
	Issues []DecodeIssue
}

// Event is one notification read as an ONVIF tt:Message.
//
// Topic is the topic text as sent, with its dialect. UtcTime is the
// message time; a time with no zone is read as UTC. PropertyOperation is
// Initialized, Changed, or Deleted for a property event. Source, Key, and
// Data are the simple items of those lists. Message is the content of the
// wsnt:Message element as XML.
type Event struct {
	Topic             string
	TopicDialect      string
	UtcTime           time.Time
	PropertyOperation string
	Source            []EventItem
	Key               []EventItem
	Data              []EventItem
	Message           string
}

// NewSubscription prepares a subscription. It does not touch the network.
func NewSubscription(caller soap.Caller, cfg SubscriptionConfig) (*Subscription, error) {
	if caller == nil {
		return nil, errNoCaller
	}
	if cfg.Endpoint == "" {
		return nil, errNoEndpoint
	}
	s := &Subscription{
		caller:        caller,
		lifecycle:     make(chan struct{}, 1),
		eventEndpoint: cfg.Endpoint,
		filter:        cfg.Filter,
		termination:   cfg.Termination,
		pullTimeout:   cfg.PullTimeout,
		limit:         cfg.MessageLimit,
	}
	s.applyDefaults()
	return s, nil
}

func (s *Subscription) applyDefaults() {
	if s.termination <= 0 {
		s.termination = defaultTermination
	}
	if s.pullTimeout <= 0 {
		s.pullTimeout = defaultPullTimeout
	}
	if s.limit <= 0 {
		s.limit = defaultMessageLimit
	}
	if s.httpTimeout <= s.pullTimeout {
		s.httpTimeout = s.pullTimeout + httpTimeoutMargin
	}
}

// pullPoint is the pull point a call was started on.
type pullPoint struct {
	endpoint string
	refs     soap.Any
	gen      uint64
}

// pullCaller sends a call to the pull point with its WS-Addressing header.
func (s *Subscription) pullCaller(p pullPoint) soap.Caller {
	return soap.With(s.caller, func(op *Operation) {
		op.Endpoint = p.endpoint
		op.Header.Addressing = &soap.Addressing{
			To:                  p.endpoint,
			ReferenceParameters: p.refs,
		}
	})
}

// Create opens a pull point. A previous pull point on this subscription
// is unsubscribed first. The error from that unsubscribe is ignored so a
// dead pull point does not block the new one.
func (s *Subscription) Create(ctx context.Context) (CreateResult, error) {
	if err := s.ready(); err != nil {
		return CreateResult{}, err
	}
	select {
	case s.lifecycle <- struct{}{}:
		defer func() { <-s.lifecycle }()
	case <-ctx.Done():
		return CreateResult{}, ctx.Err()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return CreateResult{}, errSubscriptionClosed
	}
	old, had := s.currentLocked()
	if had {
		s.retireLocked()
	}
	termination := s.termination
	filter := s.filter
	s.mu.Unlock()

	if had {
		_ = s.unsubscribe(ctx, old)
	}
	term := schema.WsntAbsoluteOrRelativeTimeType(formatDuration(termination))
	req := event.CreatePullPointSubscriptionRequest{InitialTerminationTime: &term}
	if filter != "" {
		req.Filter = &schema.WsntFilterType{Any: soap.Any{XML: filter}}
	}
	resp, err := event.CreatePullPointSubscription(ctx, soap.At(s.caller, s.eventEndpoint), req)
	if err != nil {
		return CreateResult{}, fmt.Errorf("onvif: create pull point: %w", err)
	}
	addr := strings.TrimSpace(resp.SubscriptionReference.Address.Value)
	if addr == "" {
		return CreateResult{}, errNoAddress
	}
	var refs soap.Any
	if rp := resp.SubscriptionReference.ReferenceParameters; rp != nil {
		refs = rp.Any
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return CreateResult{}, errSubscriptionClosed
	}
	s.retireLocked()
	s.observe(resp.CurrentTime, resp.TerminationTime, true)
	s.pullEndpoint = addr
	s.pullRefs = refs
	gap := s.pullFailed || s.gapPending
	s.pullFailed = false
	s.gapPending = gap
	return CreateResult{
		Address:         addr,
		CurrentTime:     parseDeviceTime(resp.CurrentTime),
		TerminationTime: parseDeviceTime(resp.TerminationTime),
		Gap:             gap,
		Issues:          resp.DecodeIssues(),
	}, nil
}

func (s *Subscription) currentLocked() (pullPoint, bool) {
	if s.pullEndpoint == "" {
		return pullPoint{}, false
	}
	return pullPoint{endpoint: s.pullEndpoint, refs: s.pullRefs, gen: s.gen}, true
}

// retireLocked forgets the current pull point and cancels pulls on it.
func (s *Subscription) retireLocked() {
	s.pullEndpoint = ""
	s.pullRefs = soap.Any{}
	s.gen++
	for id, cancel := range s.pulls {
		cancel()
		delete(s.pulls, id)
	}
}

// Pull reads notifications from the pull point. Each attempt's context
// deadline is the stored HTTP timeout, which is longer than the Timeout
// element. No lock is held while the long poll is on the wire.
//
// A device that cannot honor the timeout or the message limit is supposed
// to return PullMessagesFault with MaxTimeout and MaxMessageLimit. Some
// cameras return InvalidParameter instead, with no limits. Either fault
// is retried on the same pull point. Limits in the fault are used when
// they are present, capped to the timeout and limit that were asked.
// Otherwise the next tries are five seconds and one message, then one
// second and one message. The pair that succeeds is stored and used for
// later pulls. A pull the device accepts is not retried. Any other fault
// is returned. Pull does not create a new subscription.
func (s *Subscription) Pull(ctx context.Context) (PullResult, error) {
	if err := s.ready(); err != nil {
		return PullResult{}, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return PullResult{}, errSubscriptionClosed
	}
	point, ok := s.currentLocked()
	if !ok {
		s.mu.Unlock()
		return PullResult{}, errNoPullPoint
	}
	askedTimeout, askedLimit := s.pullTimeout, s.limit
	httpTimeout := s.httpTimeout
	ctx, cancel := context.WithTimeout(ctx, httpTimeout)
	if s.pulls == nil {
		s.pulls = map[uint64]context.CancelFunc{}
	}
	s.next++
	id := s.next
	s.pulls[id] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pulls, id)
		s.mu.Unlock()
		cancel()
	}()

	timeout, limit, step := askedTimeout, askedLimit, 0
	var body []byte
	ctx = soap.WithResponseBody(ctx, func(b []byte) { body = append(body[:0], b...) })
	resp, err := s.pullCall(ctx, point, timeout, limit, httpTimeout)
	for attempts := 1; attempts < 4 && ctx.Err() == nil && err != nil && retryablePullFault(err); attempts++ {
		nextTimeout, nextLimit, nextStep, ok := nextPull(err, timeout, limit, timeout, limit, step)
		if !ok {
			break
		}
		timeout, limit, step = nextTimeout, nextLimit, nextStep
		resp, err = s.pullCall(ctx, point, timeout, limit, httpTimeout)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if point.gen != s.gen || s.closed {
		if err != nil {
			return PullResult{}, fmt.Errorf("onvif: pull messages: %w: %w", errReplaced, err)
		}
		return PullResult{}, fmt.Errorf("onvif: pull messages: %w", errReplaced)
	}
	if err != nil {
		s.pullFailed = true
		return PullResult{}, fmt.Errorf("onvif: pull messages: %w", err)
	}
	if timeout != s.pullTimeout || limit != s.limit {
		s.pullTimeout = timeout
		s.limit = limit
		if s.httpTimeout <= s.pullTimeout {
			s.httpTimeout = s.pullTimeout + httpTimeoutMargin
		}
	}
	res := s.finishPull(resp)
	res.Notifications = notificationsFor(res.Messages, body)
	return res, nil
}

// notificationsFor reads the notifications from the response body. A
// caller that does not pass the body through gets the decoded topics.
func notificationsFor(msgs []schema.WsntNotificationMessageHolderType, body []byte) []Notification {
	if len(body) > 0 {
		if out := parseNotifications(body); len(out) > 0 {
			return out
		}
	}
	if len(msgs) == 0 {
		return nil
	}
	out := make([]Notification, len(msgs))
	for i, m := range msgs {
		if m.Topic != nil {
			out[i].Topic = strings.Join(strings.Fields(m.Topic.Value), " ")
		}
	}
	return out
}

func (s *Subscription) pullCall(ctx context.Context, point pullPoint, timeout time.Duration, limit int, httpTimeout time.Duration) (*event.PullMessagesResponse, error) {
	if httpTimeout <= timeout {
		httpTimeout = timeout + httpTimeoutMargin
	}
	callCtx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()
	req := event.PullMessagesRequest{
		Timeout:      formatDuration(timeout),
		MessageLimit: limit,
	}
	return event.PullMessages(callCtx, s.pullCaller(point), req)
}

// nextPull chooses the next Timeout and MessageLimit after a retryable
// fault. asked is the stored pair, tried is the pair that just failed.
// step is how far the fixed fallback list has been walked.
func nextPull(err error, askedTimeout time.Duration, askedLimit int, tried time.Duration, triedLimit, step int) (time.Duration, int, int, bool) {
	if maxTimeout, maxLimit, ok := faultPullLimits(err); ok {
		timeout := capDuration(askedTimeout, maxTimeout)
		limit := capLimit(askedLimit, maxLimit)
		if timeout <= 0 || limit <= 0 || (timeout == tried && limit == triedLimit) {
			return 0, 0, step, false
		}
		return timeout, limit, step, true
	}
	fallbacks := [...]struct {
		timeout time.Duration
		limit   int
	}{
		{fallbackPullTimeout, fallbackMessageLimit},
		{shortPullTimeout, fallbackMessageLimit},
	}
	for i := step; i < len(fallbacks); i++ {
		if fallbacks[i].timeout == tried && fallbacks[i].limit == triedLimit {
			continue
		}
		return fallbacks[i].timeout, fallbacks[i].limit, i + 1, true
	}
	return 0, 0, step, false
}

func (s *Subscription) finishPull(resp *event.PullMessagesResponse) PullResult {
	if t, ok := parseDateTime(resp.CurrentTime); ok {
		s.deviceCurrent = t.UTC()
	}
	// This pull point delivered the messages it still held. A later
	// replacement is a new subscription the caller asked for.
	s.pullFailed = false
	gap := s.gapPending
	s.gapPending = false
	msgs := append([]schema.WsntNotificationMessageHolderType(nil), resp.NotificationMessage...)
	issues := resp.DecodeIssues()
	events := make([]Event, 0, len(msgs))
	for _, m := range msgs {
		ev, evIssues := readEvent(m)
		events = append(events, ev)
		issues = append(issues, evIssues...)
	}
	return PullResult{
		Messages:        msgs,
		Events:          events,
		CurrentTime:     parseDeviceTime(resp.CurrentTime),
		TerminationTime: parseDeviceTime(resp.TerminationTime),
		Gap:             gap,
		Issues:          issues,
	}
}

// eventMessage is tt:Message. UtcTime is read as text so a time with no
// zone is kept.
type eventMessage struct {
	soap.Issues
	Source            *schema.ItemList `soap:"Source"`
	Key               *schema.ItemList `soap:"Key"`
	Data              *schema.ItemList `soap:"Data"`
	UtcTime           string           `soap:"UtcTime,attr,xs:string"`
	PropertyOperation string           `soap:"PropertyOperation,attr,xs:string"`
}

func readEvent(m schema.WsntNotificationMessageHolderType) (Event, []DecodeIssue) {
	ev := Event{Message: m.Message.Any.XML}
	if m.Topic != nil {
		ev.Topic = strings.TrimSpace(m.Topic.Value)
		ev.TopicDialect = m.Topic.Dialect
	}
	if m.Message.Any.IsZero() {
		return ev, nil
	}
	var msg eventMessage
	if err := m.Message.Any.Decode(&msg); err != nil {
		return ev, []DecodeIssue{{Path: "NotificationMessage/Message", SchemaType: "tt:Message", Raw: clip(ev.Message)}}
	}
	ev.UtcTime = parseDeviceTime(strings.TrimSpace(msg.UtcTime))
	ev.PropertyOperation = strings.TrimSpace(msg.PropertyOperation)
	ev.Source = simpleItems(msg.Source)
	ev.Key = simpleItems(msg.Key)
	ev.Data = simpleItems(msg.Data)
	return ev, msg.DecodeIssues()
}

func clip(s string) string {
	if len(s) > 64 {
		return s[:64]
	}
	return s
}

func simpleItems(list *schema.ItemList) []EventItem {
	if list == nil || len(list.SimpleItem) == 0 {
		return nil
	}
	out := make([]EventItem, 0, len(list.SimpleItem))
	for _, it := range list.SimpleItem {
		out = append(out, EventItem{Name: it.Name, Value: it.Value})
	}
	return out
}

// Renew extends the pull point. After a relative termination comes back
// shorter than half of the lifetime that was asked, this sends an absolute
// time and keeps doing so. Renew does not wait for a pull in flight.
func (s *Subscription) Renew(ctx context.Context) error {
	if err := s.ready(); err != nil {
		return err
	}
	select {
	case s.lifecycle <- struct{}{}:
		defer func() { <-s.lifecycle }()
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errSubscriptionClosed
	}
	point, ok := s.currentLocked()
	if !ok {
		s.mu.Unlock()
		return errNoPullPoint
	}
	sentRelative := !s.absolute
	term := formatDuration(s.termination)
	if !sentRelative {
		term = s.absoluteTermination()
	}
	s.mu.Unlock()

	req := schema.WsntRenew{
		TerminationTime: schema.WsntAbsoluteOrRelativeTimeType(term),
	}
	resp, err := event.Renew(ctx, s.pullCaller(point), req)
	if err != nil {
		return fmt.Errorf("onvif: renew: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if point.gen == s.gen {
		current := ""
		if resp.CurrentTime != nil {
			current = *resp.CurrentTime
		}
		s.observe(current, resp.TerminationTime, sentRelative)
	}
	return nil
}

// Unsubscribe ends the pull point. A pull in flight is cancelled; it does
// not hold Unsubscribe up.
func (s *Subscription) Unsubscribe(ctx context.Context) error {
	if err := s.ready(); err != nil {
		return err
	}
	select {
	case s.lifecycle <- struct{}{}:
		defer func() { <-s.lifecycle }()
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errSubscriptionClosed
	}
	point, ok := s.currentLocked()
	if !ok {
		s.mu.Unlock()
		return errNoPullPoint
	}
	for _, cancel := range s.pulls {
		cancel()
	}
	s.mu.Unlock()

	if err := s.unsubscribe(ctx, point); err != nil {
		return fmt.Errorf("onvif: unsubscribe: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if point.gen == s.gen {
		s.retireLocked()
		s.closed = true
	}
	return nil
}

func (s *Subscription) ready() error {
	if s == nil || s.caller == nil {
		return errNoCaller
	}
	if s.eventEndpoint == "" {
		return errNoEndpoint
	}
	return nil
}

func (s *Subscription) unsubscribe(ctx context.Context, point pullPoint) error {
	_, err := event.Unsubscribe(ctx, s.pullCaller(point), schema.WsntUnsubscribe{})
	return err
}

// observe records the device clock. When the request was a relative
// termination and the granted lifetime is less than half of what was
// asked, later renewals use an absolute time.
func (s *Subscription) observe(current, termination string, relative bool) {
	if t, ok := parseDateTime(current); ok {
		s.deviceCurrent = t.UTC()
	}
	cur, okC := parseDateTime(current)
	term, okT := parseDateTime(termination)
	s.lease = s.termination
	if okC && okT && term.After(cur) {
		s.lease = term.Sub(cur)
	}
	s.renewAt = time.Now().Add(max(s.lease/2, 100*time.Millisecond))
	if !relative || !okC || !okT || s.termination <= 0 {
		return
	}
	if term.Sub(cur) < s.termination/2 {
		s.absolute = true
	}
}

func (s *Subscription) absoluteTermination() string {
	base := s.deviceCurrent
	if base.IsZero() {
		base = time.Now().UTC()
	}
	return base.Add(s.termination).UTC().Format(xsDateTimeLayout)
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int64(d / time.Second)
	return "PT" + strconv.FormatInt(sec, 10) + "S"
}

// parseDateTime reads xs:dateTime. A time with no zone is read as UTC,
// which is what ONVIF devices mean by it.
func parseDateTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04:05.999999999", s, time.UTC); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func parseDeviceTime(s string) time.Time {
	t, ok := parseDateTime(s)
	if !ok {
		return time.Time{}
	}
	return t.UTC()
}

func retryablePullFault(err error) bool {
	var fault *soap.FaultError
	if !errors.As(err, &fault) {
		return false
	}
	if faultHas(fault, "InvalidParameter") ||
		faultHas(fault, "PullMessagesFault") ||
		faultHas(fault, "PullMessagesFaultResponse") {
		return true
	}
	return detailLocal(fault.Detail) == "PullMessagesFaultResponse"
}

func faultHas(fault *soap.FaultError, local string) bool {
	if fault == nil {
		return false
	}
	if codeLocal(fault.Code) == local {
		return true
	}
	for _, sub := range fault.Subcodes {
		if codeLocal(sub) == local {
			return true
		}
	}
	return false
}

func codeLocal(qname string) string {
	qname = strings.TrimSpace(qname)
	if i := strings.LastIndex(qname, ":"); i >= 0 {
		return qname[i+1:]
	}
	return qname
}

func detailLocal(detail string) string {
	dec := xml.NewDecoder(strings.NewReader(detail))
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		start, ok := tok.(xml.StartElement)
		if ok {
			return start.Name.Local
		}
	}
}

// faultPullLimits reads MaxTimeout and MaxMessageLimit from a
// PullMessagesFault detail. Both must be present and positive.
func faultPullLimits(err error) (time.Duration, int, bool) {
	var fault *soap.FaultError
	if !errors.As(err, &fault) || strings.TrimSpace(fault.Detail) == "" {
		return 0, 0, false
	}
	var timeout, limit string
	dec := xml.NewDecoder(strings.NewReader(fault.Detail))
	var capture string
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "MaxTimeout", "MaxMessageLimit":
				capture = t.Name.Local
			default:
				capture = ""
			}
		case xml.EndElement:
			capture = ""
		case xml.CharData:
			text := strings.TrimSpace(string(t))
			if text == "" || capture == "" {
				continue
			}
			switch capture {
			case "MaxTimeout":
				if timeout == "" {
					timeout = text
				}
			case "MaxMessageLimit":
				if limit == "" {
					limit = text
				}
			}
		}
	}
	if timeout == "" || limit == "" {
		return 0, 0, false
	}
	d, ok := parseXSDuration(timeout)
	if !ok || d <= 0 {
		return 0, 0, false
	}
	n, nerr := strconv.Atoi(limit)
	if nerr != nil || n <= 0 {
		return 0, 0, false
	}
	return d, n, true
}

func capDuration(asked, max time.Duration) time.Duration {
	if max < asked {
		return max
	}
	return asked
}

func capLimit(asked, max int) int {
	if max < asked {
		return max
	}
	return asked
}

// parseXSDuration reads an xs:duration used as a pull timeout.
// Years and months are rejected because they are not a fixed length.
func parseXSDuration(raw string) (time.Duration, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 3 || s[0] != 'P' {
		return 0, false
	}
	s = s[1:]
	var total time.Duration
	saw := false
	inTime := false
	for len(s) > 0 {
		if s[0] == 'T' {
			if inTime {
				return 0, false
			}
			inTime = true
			s = s[1:]
			if s == "" {
				return 0, false
			}
			continue
		}
		i := 0
		for i < len(s) && (s[i] == '.' || (s[i] >= '0' && s[i] <= '9')) {
			i++
		}
		if i == 0 || i == len(s) {
			return 0, false
		}
		num := s[:i]
		unit := s[i]
		s = s[i+1:]
		n, err := strconv.ParseFloat(num, 64)
		if err != nil || n < 0 {
			return 0, false
		}
		var unitDur time.Duration
		switch unit {
		case 'D':
			if inTime {
				return 0, false
			}
			unitDur = 24 * time.Hour
		case 'H':
			if !inTime {
				return 0, false
			}
			unitDur = time.Hour
		case 'M':
			if !inTime {
				return 0, false
			}
			unitDur = time.Minute
		case 'S':
			if !inTime {
				return 0, false
			}
			unitDur = time.Second
		default:
			return 0, false
		}
		total += time.Duration(n * float64(unitDur))
		saw = true
	}
	if !saw {
		return 0, false
	}
	return total, true
}
