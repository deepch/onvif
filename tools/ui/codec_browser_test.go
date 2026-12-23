package main

import (
	"bytes"
	"encoding/json"
	"github.com/deepch/vdk/format/mp4"
	"github.com/deepch/vdk/format/rtsp"
	"github.com/gobwas/ws/wsutil"
	"io"
	"os"
	"testing"
	"time"
)

func TestCodecBrowser(t *testing.T) {
	dir := os.Getenv("CODEC_FIXTURES")
	if dir == "" {
		t.Skip("requires generated MP4 files")
	}
	var first *scriptClient
	for _, name := range []string{"640", "480", "320"} {
		f, e := os.Open(dir + "/" + name + ".mp4")
		if e != nil {
			t.Fatal(e)
		}
		defer f.Close()
		d := mp4.NewDemuxer(f)
		c := &scriptClient{}
		c.streams, e = d.Streams()
		if e != nil {
			t.Fatal(e)
		}
		for {
			p, e := d.ReadPacket()
			if e == io.EOF {
				break
			}
			if e != nil {
				t.Fatal(e)
			}
			c.packets = append(c.packets, p)
		}
		if first != nil {
			c.next = first
			c.errAt = len(c.packets)
			c.readErr = rtsp.ErrCodecDataChange
		}
		first = c
	}
	m, codec, init, e := newLiveMuxer(first.streams)
	if e != nil {
		t.Fatal(e)
	}
	var buf bytes.Buffer
	wsutil.WriteServerText(&buf, []byte(codec))
	wsutil.WriteServerBinary(&buf, init)
	newApp().playPackets(newViewer(), first, &buf, m, init, "", time.Now())
	out, e := os.Create(dir + "/frames.json")
	if e != nil {
		t.Fatal(e)
	}
	defer out.Close()
	if e = json.NewEncoder(out).Encode(serverFrames(t, buf.Bytes())); e != nil {
		t.Fatal(e)
	}
}
