package onvif

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/event"
)

const (
	eventService = "http://192.0.2.1/onvif/event_service"
	pullPoint1   = "http://192.0.2.1/onvif/events/sub/1"
	pullPoint2   = "http://192.0.2.1/onvif/events/sub/2"
	clockStart   = "2020-06-01T00:00:00Z"
)

type recordedCall struct {
	endpoint    string
	action      string
	request     any
	hasDeadline bool
	remain      time.Duration
}

type fakeCaller struct {
	calls []recordedCall

	onCreate func(n int, response any) error
	onPull   func(n int, response any) error
	onRenew  func(n int, response any) error
	onUnsub  func(n int) error

	nCreate int
	nPull   int
	nRenew  int
	nUnsub  int
}

func (f *fakeCaller) Call(ctx context.Context, op Operation, request, response any) error {
	endpoint, action := op.Endpoint, op.Action
	rec := recordedCall{endpoint: endpoint, action: action, request: request}
	if d, ok := ctx.Deadline(); ok {
		rec.hasDeadline = true
		rec.remain = time.Until(d)
	}
	f.calls = append(f.calls, rec)
	switch action {
	case event.ActionCreatePullPointSubscription:
		f.nCreate++
		if f.onCreate == nil {
			return errors.New("unexpected create")
		}
		return f.onCreate(f.nCreate, response)
	case event.ActionPullMessages:
		f.nPull++
		if f.onPull == nil {
			return errors.New("unexpected pull")
		}
		return f.onPull(f.nPull, response)
	case event.ActionRenew:
		f.nRenew++
		if f.onRenew == nil {
			return errors.New("unexpected renew")
		}
		return f.onRenew(f.nRenew, response)
	case event.ActionUnsubscribe:
		f.nUnsub++
		if f.onUnsub == nil {
			return nil
		}
		return f.onUnsub(f.nUnsub)
	default:
		return fmt.Errorf("unexpected action %s", action)
	}
}

func replyCreate(addr, current, term string) func(int, any) error {
	return func(_ int, response any) error {
		out := response.(*event.CreatePullPointSubscriptionResponse)
		out.SubscriptionReference.Address.Value = addr
		out.CurrentTime = current
		out.TerminationTime = term
		return nil
	}
}

func replyPull(msgs []schema.WsntNotificationMessageHolderType, current, term string) func(int, any) error {
	return func(_ int, response any) error {
		out := response.(*event.PullMessagesResponse)
		out.CurrentTime = current
		out.TerminationTime = term
		out.NotificationMessage = msgs
		return nil
	}
}

func replyRenew(current, term string) func(int, any) error {
	return func(_ int, response any) error {
		out := response.(*schema.WsntRenewResponse)
		out.CurrentTime = &current
		out.TerminationTime = term
		return nil
	}
}

func TestNewSubscriptionDoesNotCallTheDevice(t *testing.T) {
	f := &fakeCaller{}
	s, err := NewSubscription(f, SubscriptionConfig{Endpoint: eventService})
	if err != nil {
		t.Fatal(err)
	}
	if s == nil {
		t.Fatal("nil subscription")
	}
	if len(f.calls) != 0 {
		t.Fatalf("NewSubscription made %d calls", len(f.calls))
	}
	if _, err := NewSubscription(nil, SubscriptionConfig{Endpoint: eventService}); err == nil {
		t.Fatal("nil caller was accepted")
	}
	if _, err := NewSubscription(f, SubscriptionConfig{}); err == nil {
		t.Fatal("empty endpoint was accepted")
	}
}

func TestCreatePullRenewUnsubscribe(t *testing.T) {
	msg := schema.WsntNotificationMessageHolderType{
		Topic: &schema.WsntTopicExpressionType{Value: "tns1:RuleEngine/Motion"},
	}
	f := &fakeCaller{
		onCreate: replyCreate(pullPoint1, clockStart, "2020-06-01T01:00:00Z"),
		onPull:   replyPull([]schema.WsntNotificationMessageHolderType{msg}, "2020-06-01T00:00:30Z", "2020-06-01T01:00:00Z"),
		onRenew:  replyRenew("2020-06-01T00:01:00Z", "2020-06-01T01:01:00Z"),
	}
	s, err := NewSubscription(f, SubscriptionConfig{Endpoint: eventService})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	created, err := s.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if created.Gap {
		t.Fatal("first subscription reports a gap")
	}
	if created.Address != pullPoint1 {
		t.Fatalf("address %s", created.Address)
	}
	if created.CurrentTime.Format(xsDateTimeLayout) != clockStart {
		t.Fatalf("current %s", created.CurrentTime)
	}

	pulled, err := s.Pull(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pulled.Gap {
		t.Fatal("pull reports a gap")
	}
	if len(pulled.Messages) != 1 || pulled.Messages[0].Topic.Value != msg.Topic.Value {
		t.Fatalf("messages %#v", pulled.Messages)
	}

	if err := s.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Unsubscribe(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pull(ctx); !errors.Is(err, errSubscriptionClosed) {
		t.Fatalf("pull after unsubscribe: %v", err)
	}

	want := []struct {
		action   string
		endpoint string
	}{
		{event.ActionCreatePullPointSubscription, eventService},
		{event.ActionPullMessages, pullPoint1},
		{event.ActionRenew, pullPoint1},
		{event.ActionUnsubscribe, pullPoint1},
	}
	if len(f.calls) != len(want) {
		t.Fatalf("calls = %d, want %d", len(f.calls), len(want))
	}
	for i, w := range want {
		if f.calls[i].action != w.action || f.calls[i].endpoint != w.endpoint {
			t.Fatalf("call %d = %s %s, want %s %s", i, f.calls[i].action, f.calls[i].endpoint, w.action, w.endpoint)
		}
	}

	createReq, ok := f.calls[0].request.(event.CreatePullPointSubscriptionRequest)
	if !ok {
		t.Fatalf("create request %T", f.calls[0].request)
	}
	if string(*createReq.InitialTerminationTime) != "PT3600S" {
		t.Fatalf("initial termination %v", createReq.InitialTerminationTime)
	}
	renewReq, ok := f.calls[2].request.(schema.WsntRenew)
	if !ok {
		t.Fatalf("renew request %T", f.calls[2].request)
	}
	if string(renewReq.TerminationTime) != "PT3600S" {
		t.Fatalf("renew termination %s", renewReq.TerminationTime)
	}
}

func TestPullBeforeCreate(t *testing.T) {
	s, err := NewSubscription(&fakeCaller{}, SubscriptionConfig{Endpoint: eventService})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pull(context.Background()); !errors.Is(err, errNoPullPoint) {
		t.Fatalf("pull: %v", err)
	}
	if err := s.Renew(context.Background()); !errors.Is(err, errNoPullPoint) {
		t.Fatalf("renew: %v", err)
	}
}

func TestHTTPTimeoutLongerThanPullTimeout(t *testing.T) {
	f := &fakeCaller{
		onCreate: replyCreate(pullPoint1, clockStart, "2020-06-01T01:00:00Z"),
		onPull:   replyPull(nil, "2020-06-01T00:00:01Z", "2020-06-01T01:00:00Z"),
	}
	s, err := NewSubscription(f, SubscriptionConfig{
		Endpoint:    eventService,
		PullTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if s.pullTimeout == s.httpTimeout {
		t.Fatal("HTTP timeout equals pull timeout")
	}
	if s.httpTimeout <= s.pullTimeout {
		t.Fatalf("HTTP timeout %s is not longer than pull timeout %s", s.httpTimeout, s.pullTimeout)
	}
	if s.pullTimeout != 20*time.Second {
		t.Fatalf("stored pull timeout %s", s.pullTimeout)
	}
	if s.httpTimeout != s.pullTimeout+httpTimeoutMargin {
		t.Fatalf("stored HTTP timeout %s", s.httpTimeout)
	}

	ctx := context.Background()
	if _, err := s.Create(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pull(ctx); err != nil {
		t.Fatal(err)
	}
	var pull recordedCall
	for _, c := range f.calls {
		if c.action == event.ActionPullMessages {
			pull = c
			continue
		}
		if c.hasDeadline {
			t.Fatalf("%s has an HTTP deadline", c.action)
		}
	}
	if pull.action == "" {
		t.Fatal("no pull call")
	}
	req, ok := pull.request.(event.PullMessagesRequest)
	if !ok {
		t.Fatalf("pull request %T", pull.request)
	}
	if req.Timeout != formatDuration(s.pullTimeout) {
		t.Fatalf("PullMessages Timeout %s, stored pull timeout %s", req.Timeout, s.pullTimeout)
	}
	if req.Timeout == formatDuration(s.httpTimeout) {
		t.Fatal("PullMessages Timeout uses the HTTP timeout")
	}
	if req.MessageLimit != defaultMessageLimit {
		t.Fatalf("message limit %d", req.MessageLimit)
	}
	if !pull.hasDeadline {
		t.Fatal("pull has no HTTP deadline")
	}
	if pull.remain <= s.pullTimeout {
		t.Fatalf("HTTP deadline remaining %s is not longer than pull timeout %s", pull.remain, s.pullTimeout)
	}
	if pull.remain > s.httpTimeout || pull.remain < s.httpTimeout-time.Second {
		t.Fatalf("HTTP deadline remaining %s, stored HTTP timeout %s", pull.remain, s.httpTimeout)
	}

	def, err := NewSubscription(&fakeCaller{}, SubscriptionConfig{Endpoint: eventService})
	if err != nil {
		t.Fatal(err)
	}
	if def.pullTimeout == def.httpTimeout {
		t.Fatal("default HTTP timeout equals pull timeout")
	}
	if def.pullTimeout != time.Minute {
		t.Fatalf("default pull timeout %s", def.pullTimeout)
	}
}

func TestShortenedRelativeTerminationUsesAbsoluteRenew(t *testing.T) {
	// Asked lifetime is 10 minutes. Half is 5 minutes.
	const asked = 10 * time.Minute
	cases := []struct {
		name     string
		term     string
		absolute bool
		want     string
	}{
		{name: "full grant stays relative", term: "2020-06-01T00:10:00Z", want: "PT600S"},
		{name: "exactly half stays relative", term: "2020-06-01T00:05:00Z", want: "PT600S"},
		{name: "under half switches to absolute", term: "2020-06-01T00:04:59Z", absolute: true, want: "2020-06-01T00:10:00Z"},
		{name: "one minute switches to absolute", term: "2020-06-01T00:01:00Z", absolute: true, want: "2020-06-01T00:10:00Z"},
		{name: "termination before current switches", term: "2019-01-01T00:00:00Z", absolute: true, want: "2020-06-01T00:10:00Z"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeCaller{
				onCreate: replyCreate(pullPoint1, clockStart, tc.term),
				onRenew:  replyRenew("2020-06-01T00:10:00Z", "2020-06-01T00:20:00Z"),
			}
			s, err := NewSubscription(f, SubscriptionConfig{
				Endpoint:    eventService,
				Termination: asked,
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if _, err := s.Create(ctx); err != nil {
				t.Fatal(err)
			}
			createReq := f.calls[0].request.(event.CreatePullPointSubscriptionRequest)
			if string(*createReq.InitialTerminationTime) != "PT600S" {
				t.Fatalf("create asked %v", createReq.InitialTerminationTime)
			}
			if err := s.Renew(ctx); err != nil {
				t.Fatal(err)
			}
			renewReq := f.calls[1].request.(schema.WsntRenew)
			got := string(renewReq.TerminationTime)
			if got != tc.want {
				t.Fatalf("renew termination %s, want %s", got, tc.want)
			}
			absolute := got != "" && got[0] != 'P'
			if absolute != tc.absolute {
				t.Fatalf("absolute = %v, want %v (%s)", absolute, tc.absolute, got)
			}
			if tc.absolute {
				if _, err := time.Parse(xsDateTimeLayout, got); err != nil {
					t.Fatalf("absolute time %s: %v", got, err)
				}
			}
		})
	}
}

func TestRenewShortenedBelowHalfSwitchesNextRenew(t *testing.T) {
	f := &fakeCaller{
		onCreate: replyCreate(pullPoint1, clockStart, "2020-06-01T00:10:00Z"),
		onRenew: func(n int, response any) error {
			out := response.(*schema.WsntRenewResponse)
			if n == 1 {
				// Granted one minute of the ten that were asked.
				out.CurrentTime = ptr("2020-06-01T00:10:00Z")
				out.TerminationTime = "2020-06-01T00:11:00Z"
				return nil
			}
			out.CurrentTime = ptr("2020-06-01T00:20:00Z")
			out.TerminationTime = "2020-06-01T00:30:00Z"
			return nil
		},
	}
	s, err := NewSubscription(f, SubscriptionConfig{
		Endpoint:    eventService,
		Termination: 10 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := s.Create(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	first := string(f.calls[1].request.(schema.WsntRenew).TerminationTime)
	second := string(f.calls[2].request.(schema.WsntRenew).TerminationTime)
	if first != "PT600S" {
		t.Fatalf("first renew %s", first)
	}
	if second != "2020-06-01T00:20:00Z" {
		t.Fatalf("next renew %s", second)
	}
}

func TestGapAfterFailedPullAndNewSubscription(t *testing.T) {
	pullErr := errors.New("camera dropped the pull")
	msg := schema.WsntNotificationMessageHolderType{
		Topic: &schema.WsntTopicExpressionType{Value: "tns1:VideoSource/MotionAlarm"},
	}
	f := &fakeCaller{
		onCreate: func(n int, response any) error {
			out := response.(*event.CreatePullPointSubscriptionResponse)
			out.CurrentTime = clockStart
			out.TerminationTime = "2020-06-01T01:00:00Z"
			if n == 1 {
				out.SubscriptionReference.Address.Value = pullPoint1
				return nil
			}
			out.SubscriptionReference.Address.Value = pullPoint2
			return nil
		},
		onPull: func(n int, response any) error {
			if n == 1 {
				return pullErr
			}
			out := response.(*event.PullMessagesResponse)
			out.CurrentTime = "2020-06-01T00:02:00Z"
			out.TerminationTime = "2020-06-01T01:00:00Z"
			if n == 2 {
				out.NotificationMessage = []schema.WsntNotificationMessageHolderType{msg}
			}
			return nil
		},
		onUnsub: func(int) error {
			return errors.New("old pull point is already gone")
		},
	}
	s, err := NewSubscription(f, SubscriptionConfig{Endpoint: eventService})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	first, err := s.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.Gap {
		t.Fatal("first subscription reports a gap")
	}

	pulled, err := s.Pull(ctx)
	if !errors.Is(err, pullErr) {
		t.Fatalf("pull error %v", err)
	}
	if pulled.Gap || len(pulled.Messages) != 0 {
		t.Fatalf("failed pull returned %#v", pulled)
	}

	second, err := s.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !second.Gap {
		t.Fatal("gap hidden on the new subscription")
	}
	if second.Address != pullPoint2 {
		t.Fatalf("new address %s", second.Address)
	}

	next, err := s.Pull(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !next.Gap {
		t.Fatal("gap hidden on the pull after the new subscription")
	}
	if len(next.Messages) != 1 || next.Messages[0].Topic.Value != msg.Topic.Value {
		t.Fatalf("messages %#v", next.Messages)
	}

	after, err := s.Pull(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after.Gap {
		t.Fatal("later pull repeats the gap")
	}

	want := []struct {
		action   string
		endpoint string
	}{
		{event.ActionCreatePullPointSubscription, eventService},
		{event.ActionPullMessages, pullPoint1},
		{event.ActionUnsubscribe, pullPoint1},
		{event.ActionCreatePullPointSubscription, eventService},
		{event.ActionPullMessages, pullPoint2},
		{event.ActionPullMessages, pullPoint2},
	}
	if len(f.calls) != len(want) {
		t.Fatalf("calls = %d, want %d", len(f.calls), len(want))
	}
	for i, w := range want {
		if f.calls[i].action != w.action || f.calls[i].endpoint != w.endpoint {
			t.Fatalf("call %d = %s %s, want %s %s", i, f.calls[i].action, f.calls[i].endpoint, w.action, w.endpoint)
		}
	}
}

func TestRetriedPullOnTheSamePointIsNotAGap(t *testing.T) {
	pullErr := errors.New("transient pull failure")
	nPull := 0
	f := &fakeCaller{
		onCreate: func(n int, response any) error {
			out := response.(*event.CreatePullPointSubscriptionResponse)
			out.CurrentTime = clockStart
			out.TerminationTime = "2020-06-01T01:00:00Z"
			if n == 1 {
				out.SubscriptionReference.Address.Value = pullPoint1
				return nil
			}
			out.SubscriptionReference.Address.Value = pullPoint2
			return nil
		},
		onPull: func(_ int, response any) error {
			nPull++
			if nPull == 1 {
				return pullErr
			}
			out := response.(*event.PullMessagesResponse)
			out.CurrentTime = "2020-06-01T00:00:20Z"
			out.TerminationTime = "2020-06-01T01:00:00Z"
			return nil
		},
	}
	s, err := NewSubscription(f, SubscriptionConfig{Endpoint: eventService})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := s.Create(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pull(ctx); !errors.Is(err, pullErr) {
		t.Fatalf("pull error %v", err)
	}
	retried, err := s.Pull(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if retried.Gap {
		t.Fatal("retry on the same pull point reports a gap")
	}
	replaced, err := s.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if replaced.Gap {
		t.Fatal("replacement after a successful retry reports a gap")
	}
}
