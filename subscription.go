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
)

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
type Subscription struct {
	mu sync.Mutex

	caller        soap.Caller
	eventEndpoint string
	pullEndpoint  string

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

	// pullFailed records a pull that returned an error. gapPending is
	// reported on the replacement subscription and on the next pull.
	pullFailed bool
	gapPending bool
	closed     bool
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
}

// PullResult is one PullMessages response.
type PullResult struct {
	Messages []schema.WsntNotificationMessageHolderType
	// Notifications holds each message as the device sent it: the topic,
	// the tt:Message time, PropertyOperation, Source, Key, and Data items,
	// and the raw XML. It follows the order of the response. When the
	// response body could not be read again, only Topic is set.
	Notifications   []Notification
	CurrentTime     time.Time
	TerminationTime time.Time

	// Gap is true when these messages are the first pull after a failed
	// pull and a new subscription. The gap stays visible on this result.
	Gap bool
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
		eventEndpoint: cfg.Endpoint,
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

// Create opens a pull point. A previous pull point on this subscription
// is unsubscribed first. The error from that unsubscribe is ignored so a
// dead pull point does not block the new one.
func (s *Subscription) Create(ctx context.Context) (CreateResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return CreateResult{}, err
	}
	if s.closed {
		return CreateResult{}, errSubscriptionClosed
	}
	if s.pullEndpoint != "" {
		_ = s.unsubscribe(ctx, s.pullEndpoint)
		s.pullEndpoint = ""
	}
	req := event.CreatePullPointSubscriptionRequest{
		InitialTerminationTime: schema.WsntAbsoluteOrRelativeTimeType(formatDuration(s.termination)),
	}
	resp, err := event.CreatePullPointSubscription(ctx, endpointCaller{
		next:     s.caller,
		endpoint: s.eventEndpoint,
	}, req)
	if err != nil {
		return CreateResult{}, fmt.Errorf("onvif: create pull point: %w", err)
	}
	addr := resp.SubscriptionReference.Address.Value
	if addr == "" {
		return CreateResult{}, errNoAddress
	}
	s.observe(resp.CurrentTime, resp.TerminationTime, true)
	s.pullEndpoint = addr
	gap := s.pullFailed || s.gapPending
	s.pullFailed = false
	s.gapPending = gap
	return CreateResult{
		Address:         addr,
		CurrentTime:     parseDeviceTime(resp.CurrentTime),
		TerminationTime: parseDeviceTime(resp.TerminationTime),
		Gap:             gap,
	}, nil
}

// Pull reads notifications from the pull point. Each attempt's context
// deadline is the stored HTTP timeout, which is longer than the Timeout
// element.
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return PullResult{}, err
	}
	if s.closed {
		return PullResult{}, errSubscriptionClosed
	}
	if s.pullEndpoint == "" {
		return PullResult{}, errNoPullPoint
	}
	timeout := s.pullTimeout
	limit := s.limit
	step := 0
	var body []byte
	ctx = soap.WithResponseBody(ctx, func(b []byte) { body = append(body[:0], b...) })
	resp, err := s.pullCall(ctx, timeout, limit)
	for err != nil && retryablePullFault(err) {
		nextTimeout, nextLimit, nextStep, ok := s.nextPull(err, timeout, limit, step)
		if !ok {
			break
		}
		timeout, limit, step = nextTimeout, nextLimit, nextStep
		resp, err = s.pullCall(ctx, timeout, limit)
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
		out[i].Topic = strings.Join(strings.Fields(m.Topic.Value), " ")
	}
	return out
}

func (s *Subscription) pullCall(ctx context.Context, timeout time.Duration, limit int) (*event.PullMessagesResponse, error) {
	if s.httpTimeout <= timeout {
		s.httpTimeout = timeout + httpTimeoutMargin
	}
	callCtx, cancel := context.WithTimeout(ctx, s.httpTimeout)
	defer cancel()
	req := event.PullMessagesRequest{
		Timeout:      formatDuration(timeout),
		MessageLimit: limit,
	}
	return event.PullMessages(callCtx, endpointCaller{
		next:     s.caller,
		endpoint: s.pullEndpoint,
	}, req)
}

// nextPull chooses the next Timeout and MessageLimit after a retryable
// fault. tried is the pair that just failed. step is how far the fixed
// fallback list has been walked.
func (s *Subscription) nextPull(err error, tried time.Duration, triedLimit, step int) (time.Duration, int, int, bool) {
	if maxTimeout, maxLimit, ok := faultPullLimits(err); ok {
		timeout := capDuration(s.pullTimeout, maxTimeout)
		limit := capLimit(s.limit, maxLimit)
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
	return PullResult{
		Messages:        msgs,
		CurrentTime:     parseDeviceTime(resp.CurrentTime),
		TerminationTime: parseDeviceTime(resp.TerminationTime),
		Gap:             gap,
	}
}

// Renew extends the pull point. After a relative termination comes back
// shorter than half of the lifetime that was asked, this sends an absolute
// time and keeps doing so.
func (s *Subscription) Renew(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	if s.closed {
		return errSubscriptionClosed
	}
	if s.pullEndpoint == "" {
		return errNoPullPoint
	}
	sentRelative := !s.absolute
	term := formatDuration(s.termination)
	if !sentRelative {
		term = s.absoluteTermination()
	}
	req := schema.WsntRenew{
		TerminationTime: schema.WsntAbsoluteOrRelativeTimeType(term),
	}
	resp, err := event.Renew(ctx, endpointCaller{
		next:     s.caller,
		endpoint: s.pullEndpoint,
	}, req)
	if err != nil {
		return fmt.Errorf("onvif: renew: %w", err)
	}
	s.observe(resp.CurrentTime, resp.TerminationTime, sentRelative)
	return nil
}

// Unsubscribe ends the pull point.
func (s *Subscription) Unsubscribe(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	if s.closed {
		return errSubscriptionClosed
	}
	if s.pullEndpoint == "" {
		return errNoPullPoint
	}
	endpoint := s.pullEndpoint
	if err := s.unsubscribe(ctx, endpoint); err != nil {
		return fmt.Errorf("onvif: unsubscribe: %w", err)
	}
	s.pullEndpoint = ""
	s.closed = true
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

func (s *Subscription) unsubscribe(ctx context.Context, endpoint string) error {
	_, err := event.Unsubscribe(ctx, endpointCaller{
		next:     s.caller,
		endpoint: endpoint,
	}, schema.WsntUnsubscribe{})
	return err
}

// observe records the device clock. When the request was a relative
// termination and the granted lifetime is less than half of what was
// asked, later renewals use an absolute time.
func (s *Subscription) observe(current, termination string, relative bool) {
	if t, ok := parseDateTime(current); ok {
		s.deviceCurrent = t.UTC()
	}
	if !relative {
		return
	}
	cur, okC := parseDateTime(current)
	term, okT := parseDateTime(termination)
	if !okC || !okT || s.termination <= 0 {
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

func parseDateTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func parseDeviceTime(s string) time.Time {
	t, ok := parseDateTime(s)
	if !ok {
		return time.Time{}
	}
	return t.UTC()
}

// endpointCaller fills the empty endpoint the generated operations pass.
type endpointCaller struct {
	next     soap.Caller
	endpoint string
}

func (e endpointCaller) Call(ctx context.Context, endpoint, action string, request, response any) error {
	if endpoint == "" {
		endpoint = e.endpoint
	}
	// The pull-point address is used as the request URL. A literal percent
	// in that address must survive the HTTP client's percent-decoding.
	endpoint = preserveLiteralPercent(endpoint)
	return e.next.Call(ctx, endpoint, action, request, response)
}

// preserveLiteralPercent keeps a literal percent sign in a pull-point
// address. Cameras return addresses such as
// PullSubManager_2026-12-08%14:43:55_4, where %14 is three characters and
// not a percent-encoded control character. Encoding each percent as %25
// makes the device, after one decode, see the percent it sent.
func preserveLiteralPercent(raw string) string {
	if !strings.Contains(raw, "%") {
		return raw
	}
	scheme := strings.Index(raw, "://")
	if scheme < 0 {
		return strings.ReplaceAll(raw, "%", "%25")
	}
	rest := raw[scheme+3:]
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return raw
	}
	path := rest[slash:]
	return raw[:scheme+3+slash] + strings.ReplaceAll(path, "%", "%25")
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
