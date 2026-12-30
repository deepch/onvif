package playback

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func packet(channel byte, payload string) []byte {
	b := make([]byte, 32)
	b[0] = '$'
	b[1] = channel
	binary.BigEndian.PutUint16(b[2:], uint16(len(payload)+28))
	b[4] = 0x90
	b[5] = 0x80 | 96
	copy(b[16:], []byte{0xab, 0xac, 0, 3, 0, 0, 0, 1, 128, 0, 0, 0, 0xf0, 7, 0, 0})
	return append(b, payload...)
}
func ExamplePlay_Write() {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var b bytes.Buffer
	e := (Play{Start: start, Scale: -1}).Write(&b, "rtsp://camera/archive", "s1", 7)
	if e != nil {
		panic(e)
	}
	fmt.Println(strings.Contains(b.String(), "Scale: -1.0"))
	// Output: true
}
func TestReplay(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	reference := time.Date(2036, 2, 7, 6, 28, 17, 500000000, time.UTC)
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		r := bufio.NewReader(server)
		for i, scale := range []string{"2.0", "-1.0"} {
			var b strings.Builder
			for {
				line, e := r.ReadString('\n')
				if e != nil {
					done <- e
					return
				}
				if line == "\r\n" {
					break
				}
				b.WriteString(line)
			}
			if !strings.Contains(b.String(), "Scale: "+scale) || !strings.Contains(b.String(), "Require: onvif-replay") || !strings.Contains(b.String(), "Range: clock=20360207T062817.5Z-") {
				done <- errors.New("bad PLAY")
				return
			}
			if _, e := fmt.Fprintf(server, "RTSP/1.0 200 OK\r\nCSeq: %d\r\n\r\n", i+7); e != nil {
				done <- e
				return
			}
			if i == 0 {
				if _, e := server.Write(packet(2, "audio")); e != nil {
					done <- e
					return
				}
			}
		}
		last := packet(4, "<MetadataStream/>")
		last[29] = 8
		_, e := server.Write(last)
		done <- e
	}()
	if e := (Play{Start: reference, Scale: 2}).Write(client, "rtsp://camera/replay", "s1", 7); e != nil {
		t.Fatal(e)
	}
	count := 0
	e := Consume(ctx, client, map[byte]string{2: "PCMU", 4: "vnd.onvif.metadata"}, reference, func(f Frame) error {
		count++
		if f.Status == 200 {
			return nil
		}
		if f.Timing == nil || !f.Timing.UTC.Equal(reference) || !f.Timing.Terminal || !f.Timing.Clean || !f.Timing.End || !f.Timing.Discontinuity || f.Timing.CSeq != 6+f.Channel/2 {
			return errors.New("bad replay extension")
		}
		if f.Channel == 2 {
			if string(f.Packet.Payload) != "audio" {
				return errors.New("bad audio")
			}
			return (Play{Start: reference, Scale: -1, Unpaced: true}).Write(client, "rtsp://camera/replay", "s1", 8)
		}
		if f.Metadata == nil {
			return errors.New("missing metadata")
		}
		return nil
	})
	if !errors.Is(e, io.EOF) || count != 4 {
		t.Fatal(e, count)
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}
func TestInvalidReplay(t *testing.T) {
	now := time.Now()
	for _, p := range []Play{{Start: now, Scale: -1, End: now.Add(time.Hour)}, {Start: now, Scale: 3, Unpaced: true}, {Start: now}} {
		if p.Write(io.Discard, "rtsp://camera/archive", "s1", 1) == nil {
			t.Error("invalid control")
		}
	}
	if (Play{Start: now, Scale: 1}).Write(io.Discard, "rtsp://camera/archive", "s\r\nx", 1) == nil {
		t.Error("unsafe session")
	}
	for _, s := range []string{"RTSP/1.0 456 Unsupported\r\n\r\n", "RTSP/1.0 200 OK\r\nContent-Length: 10000000\r\n\r\n", "$\x01\x00\x01"} {
		if _, e := NewReader(strings.NewReader(s), nil, now).Next(); e == nil {
			t.Error("accepted invalid response")
		}
	}
}
func TestCancelPlayback(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Consume(ctx, a, nil, time.Now(), func(Frame) error { return nil }) }()
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked reader")
	}
}
func FuzzReplay(f *testing.F) {
	f.Add(packet(2, "audio"))
	f.Add([]byte("RTSP/1.0 200 OK\r\n\r\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 100000 {
			return
		}
		_, _ = NewReader(bytes.NewReader(b), map[byte]string{2: "PCMU", 4: "vnd.onvif.metadata"}, time.Unix(1, 0)).Next()
	})
}
func BenchmarkFrames(b *testing.B) {
	for _, n := range []int{100, 1000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			raw := packet(2, strings.Repeat("x", 160))
			tracks := map[byte]string{2: "PCMU"}
			ref := time.Now()
			for range b.N {
				for range n {
					if _, e := NewReader(bytes.NewReader(raw), tracks, ref).Next(); e != nil {
						b.Fatal(e)
					}
				}
			}
		})
	}
}
