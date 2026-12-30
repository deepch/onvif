package virtual_test

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/virtual"
)

// One synthetic black 16x16 baseline IDR and its parameter sets.
const sps = "Z0LACtkewEQAAAMABAAAAwDIPEiZIA=="
const pps = "aMuDyyA="
const idr = "ZYiECvJigACnvg=="

// TestLoopbackCamera is a standalone local demonstration. The server is a
// deliberately narrow test peer, not a production RTSP implementation.
func TestLoopbackCamera(t *testing.T) {
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	uri := "rtsp://" + listener.Addr().String() + "/video"
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, e := listener.Accept()
			if e != nil {
				return
			}
			wg.Go(func() { defer conn.Close(); serveVideo(conn, uri) })
		}
	})
	defer func() { listener.Close(); wg.Wait() }()
	camera := httptest.NewServer(virtual.Camera{Model: "Loopback", StreamURI: uri}.Handler())
	defer camera.Close()
	endpoint := camera.URL + "/onvif/device_service"
	session, e := onvif.Open(onvif.Config{Endpoint: endpoint})
	if e != nil {
		t.Fatal(e)
	}
	defer session.Close()
	if e = session.Connect(t.Context()); e != nil {
		t.Fatal(e)
	}
	list, e := session.Profiles(t.Context())
	if e != nil || len(list.Profiles) == 0 {
		t.Fatal(e)
	}
	stream, e := session.Stream(t.Context(), list.Profiles[0])
	if e != nil || stream.Uri != uri {
		t.Fatal(stream, e)
	}
	t.Logf("SOAP %s RTSP %s", endpoint, uri)
	verifyVideo(t, listener.Addr().String(), stream.Uri)
	if os.Getenv("ONVIF_DEMO") == "1" {
		select {
		case <-time.After(time.Minute):
		case <-t.Context().Done():
		}
	}
}

func serveVideo(conn net.Conn, uri string) {
	conn.SetDeadline(time.Now().Add(8 * time.Second))
	r := bufio.NewReader(io.LimitReader(conn, 32<<10))
	for {
		line, e := r.ReadString('\n')
		if e != nil {
			return
		}
		method, _, _ := strings.Cut(line, " ")
		headers, e := textproto.NewReader(r).ReadMIMEHeader()
		if e != nil {
			return
		}
		seq, e := strconv.ParseUint(headers.Get("CSeq"), 10, 32)
		if e != nil {
			return
		}
		var fields, body string
		switch method {
		case "OPTIONS":
			fields = "Public: OPTIONS, DESCRIBE, SETUP, PLAY, TEARDOWN\r\n"
		case "DESCRIBE":
			fields = "Content-Type: application/sdp\r\nContent-Base: " + uri + "/\r\n"
			body = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=Loopback\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\na=control:*\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 packetization-mode=1;sprop-parameter-sets=" + sps + "," + pps + "\r\na=control:trackID=0\r\n"
		case "SETUP":
			if !strings.Contains(headers.Get("Transport"), "RTP/AVP/TCP") {
				return
			}
			fields = "Session: demo\r\nTransport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n"
		case "PLAY", "TEARDOWN":
			if headers.Get("Session") != "demo" {
				return
			}
			fields = "Session: demo\r\n"
		default:
			return
		}
		if _, e = fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCSeq: %d\r\n%sContent-Length: %d\r\n\r\n%s", seq, fields, len(body), body); e != nil {
			return
		}
		if method == "TEARDOWN" {
			return
		}
		if method == "PLAY" {
			break
		}
	}
	for i := range 50 {
		for j, data := range []string{sps, pps, idr} {
			payload, _ := base64.StdEncoding.DecodeString(data)
			packet := []byte{'$', 0, 0, byte(12 + len(payload)), 0x80, 96, 0, byte(i*3 + j), 0, 0, 0, 0, 0, 0, 0, 1}
			if j == 2 {
				packet[5] |= 128
			}
			binary.BigEndian.PutUint32(packet[8:], uint32(i*3600))
			if _, e := conn.Write(append(packet, payload...)); e != nil {
				return
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func verifyVideo(t *testing.T, addr, uri string) {
	conn, e := net.DialTimeout("tcp", addr, 2*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(4 * time.Second))
	reader := bufio.NewReader(conn)
	for i, method := range []string{"OPTIONS", "DESCRIBE", "SETUP", "PLAY"} {
		target, extra := uri, ""
		if method == "SETUP" {
			target += "/trackID=0"
			extra = "Transport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n"
		}
		if method == "PLAY" {
			extra = "Session: demo\r\n"
		}
		if _, e = fmt.Fprintf(conn, "%s %s RTSP/1.0\r\nCSeq: %d\r\n%s\r\n", method, target, i+1, extra); e != nil {
			t.Fatal(e)
		}
		status, e := reader.ReadString('\n')
		if e != nil || status != "RTSP/1.0 200 OK\r\n" {
			t.Fatal(status, e)
		}
		h, e := textproto.NewReader(reader).ReadMIMEHeader()
		if e != nil {
			t.Fatal(e)
		}
		size, e := strconv.Atoi(h.Get("Content-Length"))
		if e != nil || size < 0 || size > 4096 {
			t.Fatal(size, e)
		}
		b := make([]byte, size)
		if _, e = io.ReadFull(reader, b); e != nil {
			t.Fatal(e)
		}
		if method == "DESCRIBE" && !bytes.Contains(b, []byte("H264/90000")) {
			t.Fatal("missing video track")
		}
	}
	for i := range 6 {
		var header [4]byte
		if _, e = io.ReadFull(reader, header[:]); e != nil {
			t.Fatal(e)
		}
		b := make([]byte, binary.BigEndian.Uint16(header[2:]))
		if _, e = io.ReadFull(reader, b); e != nil {
			t.Fatal(e)
		}
		expected, _ := base64.StdEncoding.DecodeString([]string{sps, pps, idr}[i%3])
		if header[0] != '$' || header[1] != 0 || len(b) < 12 || binary.BigEndian.Uint16(b[2:]) != uint16(i) || binary.BigEndian.Uint32(b[4:]) != uint32(i/3*3600) || !bytes.Equal(b[12:], expected) {
			t.Fatal("bad media packet", i)
		}
	}
}
