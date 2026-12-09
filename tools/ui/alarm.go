package main

import "strings"

// alarmTopicWords mark a topic as an alarm topic when the topic string
// contains one of them, compared case-insensitively.
var alarmTopicWords = []string{"motion", "alarm", "tamper", "crossed", "intrusion"}

// alarmStateNames are the boolean items that carry the state of an alarm
// topic, compared case-insensitively.
var alarmStateNames = map[string]bool{
	"state":        true,
	"value":        true,
	"ismotion":     true,
	"logicalstate": true,
	"active":       true,
}

func alarmTopic(topic string) bool {
	t := strings.ToLower(topic)
	for _, w := range alarmTopicWords {
		if strings.Contains(t, w) {
			return true
		}
	}
	return false
}

// alarmBool reads true, 1, on and false, 0, off. Cameras send both the
// words and the digits.
func alarmBool(value string) (on, ok bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "on":
		return true, true
	case "false", "0", "off":
		return false, true
	}
	return false, false
}

// alarmState finds the state item of an alarm topic: Data first, then
// Key and Source. ok is false for a topic that is not an alarm topic or
// has no boolean state item; such a message never changes the frame.
func alarmState(it eventItem) (on bool, name string, ok bool) {
	if !alarmTopic(it.Topic) {
		return false, "", false
	}
	for _, group := range [][]eventPair{it.Data, it.Key, it.Source} {
		for _, p := range group {
			if !alarmStateNames[strings.ToLower(p.Name)] {
				continue
			}
			if v, isBool := alarmBool(p.Value); isBool {
				return v, p.Name, true
			}
		}
	}
	return false, "", false
}

// alarmKey keeps one state per topic and source, so two channels of the
// same topic do not clear each other.
func alarmKey(it eventItem) string {
	var b strings.Builder
	b.WriteString(it.Topic)
	for _, p := range it.Source {
		b.WriteString("\x00")
		b.WriteString(p.Name)
		b.WriteString("=")
		b.WriteString(p.Value)
	}
	return b.String()
}

// applyAlarms marks the alarm state of items, which are newest first,
// and applies them to s oldest first. A Deleted operation clears its
// topic.
func applyAlarms(s *eventSnapshot, items []eventItem) {
	for i := len(items) - 1; i >= 0; i-- {
		it := &items[i]
		if strings.EqualFold(it.Operation, "Deleted") {
			if alarmTopic(it.Topic) {
				delete(s.active, alarmKey(*it))
				if len(it.Source) == 0 {
					for k := range s.active {
						if k == it.Topic || strings.HasPrefix(k, it.Topic+"\x00") {
							delete(s.active, k)
						}
					}
				}
				it.Alarm = "clear"
			}
			continue
		}
		on, name, ok := alarmState(*it)
		if !ok {
			continue
		}
		it.AlarmItem = name
		if on {
			it.Alarm = "active"
			if s.active == nil {
				s.active = map[string]bool{}
			}
			s.active[alarmKey(*it)] = true
		} else {
			it.Alarm = "clear"
			delete(s.active, alarmKey(*it))
		}
	}
	s.Alarm = len(s.active) > 0
}

// clearAlarms turns the frame off: the feed stopped or failed, so the
// state of the camera is no longer known.
func clearAlarms(s *eventSnapshot) {
	s.active = nil
	s.Alarm = false
}
