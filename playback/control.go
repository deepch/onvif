// Package playback handles ONVIF replay control and interleaved RTP on a
// previously established RTSP session. It does not dial or authenticate.
package playback

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Play describes one absolute seek. Negative Scale requests reverse playback.
// Unpaced requests Rate-Control: no and requires a scale of 1 or -1.
type Play struct {
	Start, End time.Time
	Scale      float64
	Unpaced    bool
}

// Write sends a complete PLAY request in one write. Use the aggregate RTSP
// control URI, the SETUP session identifier without parameters and a new CSeq.
func (p Play) Write(w io.Writer, uri, session string, seq uint32) error {
	u, e := url.Parse(uri)
	if e != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Scheme != "rtsp" && u.Scheme != "rtsps" || strings.ContainsAny(uri, " \r\n\t") || seq == 0 || session == "" || strings.Trim(session, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789$-_.+") != "" {
		return errors.New("playback: invalid URI, session or sequence")
	}
	if p.Start.IsZero() || math.IsNaN(p.Scale) || math.IsInf(p.Scale, 0) || p.Scale == 0 || p.Unpaced && math.Abs(p.Scale) != 1 {
		return errors.New("playback: invalid start or scale")
	}
	const clock = "20060102T150405.999999999Z"
	interval := p.Start.UTC().Format(clock) + "-"
	if !p.End.IsZero() {
		if p.End.Equal(p.Start) || p.End.Before(p.Start) != (p.Scale < 0) {
			return errors.New("playback: range direction disagrees with scale")
		}
		interval += p.End.UTC().Format(clock)
	}
	rate := "yes"
	if p.Unpaced {
		rate = "no"
	}
	scale := strconv.FormatFloat(p.Scale, 'f', -1, 64)
	if !strings.Contains(scale, ".") {
		scale += ".0"
	}
	data := fmt.Sprintf("PLAY %s RTSP/1.0\r\nCSeq: %d\r\nSession: %s\r\nRequire: onvif-replay\r\nRange: clock=%s\r\nScale: %s\r\nRate-Control: %s\r\n\r\n", uri, seq, session, interval, scale, rate)
	n, e := io.WriteString(w, data)
	if e == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return e
}
