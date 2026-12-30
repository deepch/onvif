package uplink

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTunneledRTSP(t *testing.T) {
	for _, scheme := range []string{"https", "wss"} {
		t.Run(scheme, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			links := make(chan *http.ClientConn, 1)
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				cc, e := Accept(w, r, func(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer valid" })
				if e != nil {
					t.Error(e)
					return
				}
				links <- cc
			}))
			defer srv.Close()
			ended := make(chan struct{})
			handler := &RTSPHandler{Serve: func(ctx context.Context, in io.Reader, out io.Writer) {
				defer close(ended)
				reader := bufio.NewReader(in)
				for i := 1; ; i++ {
					line, e := reader.ReadString('\n')
					if e != nil {
						return
					}
					if line != "OPTIONS * RTSP/1.0\r\n" {
						t.Errorf("unexpected line %q", line)
						return
					}
					seq, _ := reader.ReadString('\n')
					sep, _ := reader.ReadString('\n')
					if seq != fmt.Sprintf("CSeq: %d\r\n", i) || sep != "\r\n" {
						t.Error("bad request")
						return
					}
					if _, e = fmt.Fprintf(out, "RTSP/1.0 200 OK\r\nCSeq: %d\r\n\r\n", i); e != nil {
						return
					}
				}
			}}
			d := Device{Handler: handler, URL: scheme + srv.URL[5:], Token: func(context.Context) (string, error) { return "valid", nil }, TLS: srv.Client().Transport.(*http.Transport).TLSClientConfig}
			done := make(chan error, 1)
			go func() { done <- d.Serve(ctx) }()
			var cc *http.ClientConn
			select {
			case cc = <-links:
			case e := <-done:
				t.Fatal(e)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			defer cc.Close()
			stream, e := OpenRTSP(ctx, cc, "http://device.invalid/rtsp")
			if e != nil {
				t.Fatal(e)
			}
			defer stream.Close()
			for i := 1; i <= 5; i++ {
				if _, e = fmt.Fprintf(stream, "OPTIONS * RTSP/1.0\r\nCSeq: %d\r\n\r\n", i); e != nil {
					t.Fatal(e)
				}
				want := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %d\r\n\r\n", i)
				b := make([]byte, len(want))
				if _, e = io.ReadFull(stream, b); e != nil || string(b) != want {
					t.Fatal(string(b), e)
				}
			}
			stream.Close()
			select {
			case <-ended:
			case <-time.After(time.Second):
				t.Fatal("tunnel leak")
			}
			cancel()
			select {
			case e := <-done:
				if !errors.Is(e, context.Canceled) {
					t.Fatal(e)
				}
			case <-time.After(time.Second):
				t.Fatal("device leak")
			}
		})
	}
}
func FuzzTunnel(f *testing.F) {
	f.Add([]byte("GET /"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 4096 {
			return
		}
		encoded := base64.StdEncoding.EncodeToString(b)
		result, e := io.ReadAll(&decoder{in: strings.NewReader(encoded + encoded)})
		if e != nil || !bytes.Equal(result, bytes.Repeat(b, 2)) {
			t.Fatal(e)
		}
	})
}
func TestRejectUpgrade(t *testing.T) {
	for _, u := range []string{"https://device.invalid", "http://device.invalid"} {
		r := httptest.NewRequest("GET", u, nil)
		r.Header.Set("Upgrade", protocol)
		if _, e := Accept(httptest.NewRecorder(), r, nil); e == nil {
			t.Fatal("accepted invalid upgrade")
		}
	}
	if _, e := io.ReadAll(&decoder{in: strings.NewReader("!!!!")}); e == nil {
		t.Fatal("accepted malformed data")
	}
}

func BenchmarkTunnel(b *testing.B) {
	for _, n := range []int{100, 1000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			sample := base64.StdEncoding.EncodeToString([]byte("OPTIONS * RTSP/1.0\r\nCSeq: 1\r\n\r\n"))
			for range b.N {
				for range n {
					if _, e := io.Copy(io.Discard, &decoder{in: strings.NewReader(sample)}); e != nil {
						b.Fatal(e)
					}
				}
			}
		})
	}
}
