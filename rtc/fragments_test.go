package rtc

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"testing"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/internal/soap"
	"github.com/pion/webrtc/v4"
)

func compressed(data []byte) []byte {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	w.Write(data)
	w.Close()
	return b.Bytes()
}

func TestFragments(t *testing.T) {
	const xml = "<MetadataStream/>"
	good := compressed([]byte(xml))
	corrupt := bytes.Clone(good)
	corrupt[len(good)-8] ^= 1
	ch := make(chan webrtc.DataChannelMessage, len(good)+10)
	for _, b := range good {
		ch <- webrtc.DataChannelMessage{Data: []byte{b}}
	}
	ch <- webrtc.DataChannelMessage{IsString: true, Data: good}
	for _, data := range [][]byte{corrupt, good[:15], good, bytes.Repeat([]byte{31}, soap.MaxDocumentBytes+1), compressed(bytes.Repeat([]byte("x"), soap.MaxDocumentBytes+1)), good[:3]} {
		ch <- webrtc.DataChannelMessage{Data: data}
	}
	close(ch)
	want := []error{nil, errProtocol, gzip.ErrChecksum, io.ErrUnexpectedEOF, nil, soap.ErrDocumentTooLarge, soap.ErrDocumentTooLarge, io.ErrUnexpectedEOF}
	(&fragments{messages: ch}).run(func(doc onvif.Metadata, err error) {
		if len(want) == 0 || !errors.Is(err, want[0]) || err == nil && doc.Raw != xml {
			t.Fatalf("unexpected result with %d remaining: %v", len(want), err)
		}
		want = want[1:]
	})
	if len(want) != 0 {
		t.Fatal(want)
	}
}

func FuzzFragments(f *testing.F) {
	f.Add(compressed([]byte("<MetadataStream/>")), uint16(4))
	f.Fuzz(func(t *testing.T, data []byte, split uint16) {
		i := min(len(data), int(split))
		ch := make(chan webrtc.DataChannelMessage, 2)
		ch <- webrtc.DataChannelMessage{Data: data[:i]}
		ch <- webrtc.DataChannelMessage{Data: data[i:]}
		close(ch)
		(&fragments{messages: ch}).run(func(doc onvif.Metadata, err error) {
			if err == nil && doc.Raw == "" {
				t.Fatal("empty result")
			}
		})
	})
}
