package onvif

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"time"
)

// Notification is one wsnt:NotificationMessage of a pull, read from the
// XML the device sent. The schema types in PullResult.Messages do not
// carry the tt:Message body, so the items and the raw element are kept
// here.
type Notification struct {
	// Topic is the topic expression as sent, such as
	// tns1:RuleEngine/CellMotionDetector/Motion.
	Topic string
	// Time is the UtcTime of tt:Message. It is zero when the device did
	// not send one or sent one that does not parse.
	Time time.Time
	// PropertyOperation is Initialized, Changed, or Deleted when sent.
	PropertyOperation string
	Source            []EventItem
	Key               []EventItem
	Data              []EventItem
	// Raw is the wsnt:NotificationMessage element as the device sent it.
	// Namespace prefixes declared on the envelope are not repeated.
	Raw string
}

// EventItem is one tt:SimpleItem, or one tt:ElementItem whose Value is
// the element content as sent.
type EventItem struct {
	Name  string
	Value string
}

// parseNotifications reads every wsnt:NotificationMessage in a
// PullMessages response body, in document order. A body that is not
// well-formed returns what was read before the error.
func parseNotifications(body []byte) []Notification {
	dec := xml.NewDecoder(bytes.NewReader(body))
	var out []Notification
	for {
		start := dec.InputOffset()
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "NotificationMessage" {
			continue
		}
		n, err := readNotification(dec)
		if err != nil {
			return out
		}
		n.Raw = strings.TrimSpace(string(body[start:dec.InputOffset()]))
		out = append(out, n)
	}
}

// readNotification reads the children of a NotificationMessage whose
// start element was just read, up to and including its end element.
func readNotification(dec *xml.Decoder) (Notification, error) {
	var n Notification
	for {
		tok, err := dec.Token()
		if err != nil {
			return n, err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return n, nil
		case xml.StartElement:
			switch t.Name.Local {
			case "Topic":
				text, err := topicText(dec)
				if err != nil {
					return n, err
				}
				n.Topic = strings.Join(strings.Fields(text), " ")
			case "Message":
				if err := readMessage(dec, &n); err != nil {
					return n, err
				}
			default:
				if err := dec.Skip(); err != nil {
					return n, err
				}
			}
		}
	}
}

// readMessage reads wsnt:Message. The tt:Message inside carries UtcTime,
// PropertyOperation, Source, Key, and Data.
func readMessage(dec *xml.Decoder, n *Notification) error {
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return nil
		case xml.StartElement:
			if t.Name.Local != "Message" {
				if err := dec.Skip(); err != nil {
					return err
				}
				continue
			}
			for _, a := range t.Attr {
				switch a.Name.Local {
				case "UtcTime":
					if when, ok := parseDateTime(strings.TrimSpace(a.Value)); ok {
						n.Time = when.UTC()
					}
				case "PropertyOperation":
					n.PropertyOperation = strings.TrimSpace(a.Value)
				}
			}
			if err := readItemGroups(dec, n); err != nil {
				return err
			}
		}
	}
}

func readItemGroups(dec *xml.Decoder, n *Notification) error {
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return nil
		case xml.StartElement:
			var dst *[]EventItem
			switch t.Name.Local {
			case "Source":
				dst = &n.Source
			case "Key":
				dst = &n.Key
			case "Data":
				dst = &n.Data
			default:
				if err := dec.Skip(); err != nil {
					return err
				}
				continue
			}
			if err := readItems(dec, dst); err != nil {
				return err
			}
		}
	}
}

func readItems(dec *xml.Decoder, dst *[]EventItem) error {
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return nil
		case xml.StartElement:
			name := attr(t, "Name")
			switch t.Name.Local {
			case "SimpleItem":
				*dst = append(*dst, EventItem{Name: name, Value: attr(t, "Value")})
				if err := dec.Skip(); err != nil {
					return err
				}
			case "ElementItem":
				inner, err := innerXML(dec)
				if err != nil {
					return err
				}
				*dst = append(*dst, EventItem{Name: name, Value: inner})
			default:
				if err := dec.Skip(); err != nil {
					return err
				}
			}
		}
	}
}

func attr(se xml.StartElement, local string) string {
	for _, a := range se.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// topicText returns the character data of the element just started,
// and of its children, and consumes its end element.
func topicText(dec *xml.Decoder) (string, error) {
	var b strings.Builder
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.CharData:
			b.Write(t)
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
	}
	return b.String(), nil
}

// innerXML returns the content of the element just started, re-encoded,
// with whitespace between elements removed.
func innerXML(dec *xml.Decoder) (string, error) {
	var b bytes.Buffer
	enc := xml.NewEncoder(&b)
	depth := 1
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return "", io.ErrUnexpectedEOF
		}
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			t.Name.Space = ""
			t.Attr = localAttrs(t.Attr)
			tok = t
		case xml.EndElement:
			depth--
			if depth == 0 {
				if err := enc.Flush(); err != nil {
					return "", err
				}
				return strings.TrimSpace(b.String()), nil
			}
			t.Name.Space = ""
			tok = t
		case xml.CharData:
			if len(bytes.TrimSpace(t)) == 0 {
				continue
			}
		case xml.Comment, xml.ProcInst, xml.Directive:
			continue
		}
		if err := enc.EncodeToken(tok); err != nil {
			return "", err
		}
	}
}

func localAttrs(in []xml.Attr) []xml.Attr {
	out := make([]xml.Attr, 0, len(in))
	for _, a := range in {
		if a.Name.Space == "xmlns" || a.Name.Local == "xmlns" {
			continue
		}
		out = append(out, xml.Attr{Name: xml.Name{Local: a.Name.Local}, Value: a.Value})
	}
	return out
}
