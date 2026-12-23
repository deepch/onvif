package onvif

import (
	"context"
	"errors"
	"strings"
	"time"
)

// NormalizedTopic removes XML namespace prefixes from a topic path.
// Topic and Raw retain the original vendor data.
func (n Notification) NormalizedTopic() string {
	parts := strings.Split(strings.TrimSpace(n.Topic), "/")
	for i, p := range parts {
		if _, local, ok := strings.Cut(p, ":"); ok {
			parts[i] = local
		}
	}
	return strings.Join(parts, "/")
}

// Reconnect retries service discovery only. It never replays a user command.
func (s *Session) Reconnect(ctx context.Context, attempts int) error {
	if attempts < 1 || attempts > 10 {
		return errors.New("onvif: attempts must be 1..10")
	}
	for i := 0; ; i++ {
		err := s.Connect(ctx)
		if err == nil || i+1 >= attempts || terminal(err) {
			return err
		}
		if err = s.pause(ctx, i); err != nil {
			return err
		}
	}
}
func terminal(err error) bool {
	return errors.Is(err, ErrClosed) || errors.Is(err, ErrNotAuthorized) || errors.Is(err, ErrDestination) || errors.Is(err, ErrActionNotSupported)
}
func (s *Session) pause(ctx context.Context, i int) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return ErrClosed
	case <-time.After(250 * time.Millisecond << min(i, 5)):
		return nil
	}
}

// WatchEvents runs until cancellation, permanent failure or a callback error.
// It renews during long pulls, recreates lost subscriptions and flags the first
// result after interruption. An empty endpoint selects the bound events service.
// The callback executes synchronously and must return promptly on cancellation.
func (s *Session) WatchEvents(ctx context.Context, cfg SubscriptionConfig, handle func(PullResult) error) error {
	if handle == nil {
		return errors.New("onvif: missing event callback")
	}
	if cfg.Endpoint == "" {
		cfg.Endpoint, _ = s.XAddr(NamespaceEvents)
	}
	sub, err := NewSubscription(s, cfg)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = sub.Unsubscribe(cleanup)
	}()
	gap := false
	failures := 0
	for {
		created, e := sub.Create(ctx)
		if e == nil {
			lease := created.TerminationTime.Sub(created.CurrentTime)
			if created.CurrentTime.IsZero() || lease <= 0 {
				lease = sub.termination
			}
			renew := time.Now().Add(lease / 2)
			for {
				result, e2 := sub.pullRenew(ctx, &renew, lease)
				if e2 != nil {
					e = e2
					gap = true
					break
				}
				failures = 0
				result.Gap = result.Gap || gap
				gap = false
				if err := handle(result); err != nil {
					return err
				}
				if len(result.Messages) == 0 {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(50 * time.Millisecond):
					}
				}
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if terminal(e) {
			return e
		}
		if err := s.pause(ctx, failures); err != nil {
			return err
		}
		failures++
	}
}

func (sub *Subscription) pullRenew(ctx context.Context, renew *time.Time, lease time.Duration) (PullResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var result PullResult
	var err error
	done := make(chan struct{})
	go func() { defer close(done); result, err = sub.Pull(ctx) }()
	for {
		select {
		case <-done:
			return result, err
		case <-ctx.Done():
			cancel()
			<-done
			return PullResult{}, ctx.Err()
		case <-time.After(time.Until(*renew)):
			renewCtx, stop := context.WithTimeout(ctx, min(lease/2, 10*time.Second))
			e := sub.Renew(renewCtx)
			stop()
			if e != nil {
				cancel()
				<-done
				return PullResult{}, e
			}
			*renew = time.Now().Add(lease / 2)
		}
	}
}
