package onvif

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/replay"
	"github.com/deepch/onvif/svc/search"
	"net/url"
	"strings"
	"time"
)

// Recordings searches a scope and releases the search token even on cancellation.
// The caller gets partial results with any search or cleanup error. Limit is 1..1000.
func (s *Session) Recordings(ctx context.Context, scope schema.SearchScope, limit int) (out []schema.RecordingInformation, err error) {
	if limit < 1 || limit > 1000 {
		return nil, errors.New("onvif: recording limit must be 1..1000")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	start, e := search.FindRecordings(ctx, s, search.FindRecordingsRequest{Scope: scope, MaxMatches: &limit, KeepAliveTime: "PT30S"})
	if e != nil {
		return nil, e
	}
	token := start.SearchToken
	if token == "" {
		return nil, errors.New("onvif: missing search token")
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		_, e := search.EndSearch(cleanup, s, search.EndSearchRequest{SearchToken: token})
		if e != nil {
			err = errors.Join(err, e)
		}
	}()
	wait := "PT2S"
	for len(out) < limit {
		n := limit - len(out)
		page, e := search.GetRecordingSearchResults(ctx, s, search.GetRecordingSearchResultsRequest{SearchToken: token, MaxResults: &n, WaitTime: &wait})
		if e != nil {
			return out, e
		}
		items := page.ResultList.RecordingInformation
		out = append(out, items[:min(n, len(items))]...)
		if page.ResultList.SearchState == "Completed" {
			break
		}
		if len(items) == 0 {
			select {
			case <-ctx.Done():
				return out, ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	return out, nil
}

// ReplayURI requests a unicast RTSP archive URI. The caller must validate
// its destination and supply the playback range to the RTSP client.
func (s *Session) ReplayURI(ctx context.Context, token string) (string, error) {
	if token == "" {
		return "", errors.New("onvif: empty recording token")
	}
	r, e := replay.GetReplayUri(ctx, s, replay.GetReplayUriRequest{RecordingToken: schema.ReferenceToken(token), StreamSetup: schema.StreamSetup{Stream: mediaStreamUnicast, Transport: schema.Transport{Protocol: mediaTransportRTSP}}})
	if e != nil {
		return "", e
	}
	raw := strings.TrimSpace(r.Uri)
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || (u.Scheme != "rtsp" && u.Scheme != "rtsps") {
		return "", errors.New("onvif: invalid replay URI")
	}
	return raw, nil
}

// Metadata holds one reassembled ONVIF metadata document and its original XML.
type Metadata struct {
	Stream        schema.MetadataStream
	Notifications []Notification
	Raw           string
	Issues        []DecodeIssue
}

// ParseMetadata decodes one complete MetadataStream, without opening RTP sockets.
func ParseMetadata(data []byte) (Metadata, error) {
	if len(data) > soap.MaxDocumentBytes {
		return Metadata{}, soap.ErrDocumentTooLarge
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, e := dec.Token()
		if e != nil {
			return Metadata{}, e
		}
		if root, ok := tok.(xml.StartElement); ok {
			if root.Name.Local != "MetadataStream" {
				return Metadata{}, errors.New("onvif: expected MetadataStream")
			}
			break
		}
	}
	var stream schema.MetadataStream
	issues, err := soap.DecodeValue(data, &stream)
	if err != nil {
		return Metadata{}, err
	}
	return Metadata{Stream: stream, Notifications: parseNotifications(data), Raw: string(data), Issues: issues}, nil
}
