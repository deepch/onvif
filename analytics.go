package onvif

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/analytics"
	"github.com/deepch/onvif/svc/event"
)

// SupportedMetadata lists metadata types available from the analytics service.
func (s *Session) SupportedMetadata(ctx context.Context) ([]analytics.MetadataInfo, error) {
	r, e := analytics.GetSupportedMetadata(ctx, s, analytics.GetSupportedMetadataRequest{})
	if e != nil {
		return nil, e
	}
	return r.AnalyticsModule, nil
}

// Analytics reads modules and rules for a video analytics configuration.
// Modules remain available if the rule engine is unavailable.
func (s *Session) Analytics(ctx context.Context, token string) (modules, rules []schema.Config, err error) {
	if token == "" {
		return nil, nil, errors.New("onvif: empty analytics configuration token")
	}
	m, e := analytics.GetAnalyticsModules(ctx, s, analytics.GetAnalyticsModulesRequest{ConfigurationToken: schema.ReferenceToken(token)})
	if e != nil {
		return nil, nil, e
	}
	r, e := analytics.GetRules(ctx, s, analytics.GetRulesRequest{ConfigurationToken: schema.ReferenceToken(token)})
	if e != nil {
		return m.AnalyticsModule, nil, e
	}
	return m.AnalyticsModule, r.Rule, nil
}

// EventBrokers reads camera broker settings. Treat the results as sensitive.
func (s *Session) EventBrokers(ctx context.Context) ([]event.EventBrokerConfig, error) {
	r, e := event.GetEventBrokers(ctx, s, event.GetEventBrokersRequest{})
	if e != nil {
		return nil, e
	}
	return r.EventBroker, nil
}

// ConfigureBroker instructs the device to publish to the specified broker.
// Validate the destination before calling. The device makes the connection.
func (s *Session) ConfigureBroker(ctx context.Context, c event.EventBrokerConfig) error {
	u, e := url.Parse(c.Address)
	if e != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "mqtt" && u.Scheme != "mqtts" && u.Scheme != "ws" && u.Scheme != "wss") || strings.ContainsAny(c.TopicPrefix, "+#\x00") || c.QoS != nil && (*c.QoS < 0 || *c.QoS > 2) {
		return errors.New("onvif: invalid event broker")
	}
	c.Status = nil
	_, e = event.AddEventBroker(ctx, s, event.AddEventBrokerRequest{EventBroker: c})
	return e
}

// RemoveBroker stops publication to a configured broker.
func (s *Session) RemoveBroker(ctx context.Context, address string) error {
	if address == "" {
		return errors.New("onvif: missing broker address")
	}
	_, e := event.DeleteEventBroker(ctx, s, event.DeleteEventBrokerRequest{Address: address})
	return e
}

// MQTTEvent preserves typed and nested JSON items from Core section 9.12.6.
type MQTTEvent struct {
	Topic   string `json:"-"`
	UtcTime time.Time
	Source  map[string]json.RawMessage
	Data    map[string]json.RawMessage
}

// ParseMQTTEvent decodes an onvif-ej publication, retaining the full broker topic.
func ParseMQTTEvent(topic string, data []byte) (MQTTEvent, error) {
	var msg MQTTEvent
	_, path, ok := strings.Cut("/"+topic, "/onvif-ej/")
	if !ok || path == "" || strings.ContainsAny(topic, "+#\x00") || len(data) > 4<<20 || json.Unmarshal(data, &msg) != nil || msg.UtcTime.IsZero() || msg.Source == nil {
		return MQTTEvent{}, errors.New("onvif: invalid MQTT event")
	}
	msg.Topic = topic
	return msg, nil
}
