package onvif

import (
	"context"
	"errors"
	"fmt"
	"strconv"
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
// holds it. When the device shortens a relative termination to less than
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
	Messages        []schema.WsntNotificationMessageHolderType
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

// Pull reads notifications from the pull point. The call context deadline
// is the stored HTTP timeout, which is longer than the Timeout element.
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
	if s.httpTimeout <= s.pullTimeout {
		s.httpTimeout = s.pullTimeout + httpTimeoutMargin
	}
	req := event.PullMessagesRequest{
		Timeout:      formatDuration(s.pullTimeout),
		MessageLimit: s.limit,
	}
	callCtx, cancel := context.WithTimeout(ctx, s.httpTimeout)
	defer cancel()
	resp, err := event.PullMessages(callCtx, endpointCaller{
		next:     s.caller,
		endpoint: s.pullEndpoint,
	}, req)
	if err != nil {
		s.pullFailed = true
		return PullResult{}, fmt.Errorf("onvif: pull messages: %w", err)
	}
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
	}, nil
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
	return e.next.Call(ctx, endpoint, action, request, response)
}
