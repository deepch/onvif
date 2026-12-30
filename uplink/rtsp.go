package uplink

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

const contentType = "application/x-rtsp-tunnelled"

var errTunnel = errors.New("uplink: RTSP tunnel failed")

type tunnel struct {
	io.ReadCloser
	write  *io.PipeWriter
	cancel context.CancelFunc
}

func (t *tunnel) Close() error {
	t.cancel()
	t.write.Close()
	return t.ReadCloser.Close()
}
func (t *tunnel) Write(p []byte) (int, error) {
	if len(p) > 4<<20 {
		return 0, errTunnel
	}
	_, e := t.write.Write(base64.StdEncoding.AppendEncode(nil, p))
	if e != nil {
		return 0, e
	}
	return len(p), nil
}

// OpenRTSP opens a paired GET and POST on one reverse HTTP/2 connection.
// Each Write carries a complete RTSP request or interleaved binary frame.
// The caller owns the returned stream and must close it.
func OpenRTSP(ctx context.Context, cc *http.ClientConn, endpoint string) (io.ReadWriteCloser, error) {
	if cc == nil {
		return nil, errTunnel
	}
	ctx, cancel := context.WithCancel(ctx)
	get, e := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if e != nil || get.URL.User != nil || get.URL.Host == "" || (get.URL.Scheme != "http" && get.URL.Scheme != "https") {
		cancel()
		return nil, errTunnel
	}
	get.Header.Set("Accept", contentType)
	get.Header.Set("X-Sessioncookie", rand.Text())
	get.Header.Set("Cache-Control", "no-cache")
	resp, e := cc.RoundTrip(get)
	if e != nil {
		cancel()
		return nil, e
	}
	if resp.StatusCode != 200 {
		cancel()
		resp.Body.Close()
		return nil, errTunnel
	}
	reader, writer := io.Pipe()
	post := get.Clone(ctx)
	post.Method = "POST"
	post.Body = reader
	post.ContentLength = 1 << 40
	post.Header.Set("Content-Type", contentType)
	go func() {
		defer cancel()
		defer reader.Close()
		r, e := cc.RoundTrip(post)
		if e != nil {
			return
		}
		defer r.Body.Close()
		if r.StatusCode == 200 {
			_, _ = io.Copy(io.Discard, r.Body)
		}
	}()
	return &tunnel{resp.Body, writer, cancel}, nil
}

// RTSPHandler pairs HTTP requests for one authorized device uplink. Use a
// separate instance per device. Serve must return on cancellation or EOF.
type RTSPHandler struct {
	Serve   func(context.Context, io.Reader, io.Writer)
	mu      sync.Mutex
	pending map[string]*pairing
}
type pairing struct {
	request chan *http.Request
	done    chan struct{}
}
type flushWriter struct{ http.ResponseWriter }

func (w flushWriter) Write(p []byte) (int, error) {
	n, e := w.ResponseWriter.Write(p)
	if e == nil {
		e = http.NewResponseController(w.ResponseWriter).Flush()
	}
	return n, e
}
func (h *RTSPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	cookie := r.Header.Get("X-Sessioncookie")
	if cookie == "" || len(cookie) > 128 || r.ProtoMajor != 2 || h.Serve == nil {
		http.Error(w, "invalid tunnel", 400)
		return
	}
	key := r.Host + "\n" + r.URL.RequestURI() + "\n" + cookie
	if r.Method == "POST" {
		if r.Header.Get("Content-Type") != contentType {
			http.Error(w, "invalid content type", 415)
			return
		}
		h.mu.Lock()
		pair := h.pending[key]
		delete(h.pending, key)
		h.mu.Unlock()
		if pair == nil {
			http.Error(w, "missing session", 404)
			return
		}
		pair.request <- r
		select {
		case <-r.Context().Done():
		case <-pair.done:
		}
		return
	}
	if r.Method != "GET" {
		http.Error(w, "expected GET or POST", 405)
		return
	}
	pair := &pairing{make(chan *http.Request, 1), make(chan struct{})}
	defer close(pair.done)
	h.mu.Lock()
	if h.pending == nil {
		h.pending = make(map[string]*pairing)
	}
	if h.pending[key] != nil || len(h.pending) >= 128 {
		h.mu.Unlock()
		http.Error(w, "session unavailable", 409)
		return
	}
	h.pending[key] = pair
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if h.pending[key] == pair {
			delete(h.pending, key)
		}
		h.mu.Unlock()
	}()
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	if http.NewResponseController(w).Flush() != nil {
		return
	}
	select {
	case <-r.Context().Done():
	case <-time.After(10 * time.Second):
	case post := <-pair.request:
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(post.Context(), cancel)
		defer stop()
		unblock := context.AfterFunc(ctx, func() { post.Body.Close() })
		defer unblock()
		h.Serve(ctx, &decoder{in: bufio.NewReader(post.Body)}, flushWriter{w})
	}
}

// RTSP clients can pad each request separately. Decode one quartet at a time
// so a second padded request does not look like trailing data.
type decoder struct {
	in      io.Reader
	tail    []byte
	buf     [3]byte
	quartet [4]byte
}

func (d *decoder) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(d.tail) == 0 {
		q := d.quartet[:]
		if _, e := io.ReadFull(d.in, q[:]); e != nil {
			return 0, e
		}
		data, e := base64.StdEncoding.AppendDecode(d.buf[:0], q[:])
		if e != nil {
			return 0, e
		}
		if len(data) == 0 {
			return 0, errTunnel
		}
		d.tail = data
	}
	n := copy(p, d.tail)
	d.tail = d.tail[n:]
	return n, nil
}
