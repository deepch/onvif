package main

import (
	"context"
	"io"
	"mime/multipart"
	"os/exec"

	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/gobwas/ws"
	"github.com/pion/rtp"
)

// videoDecoder sends JPEG frames directly and uses a single FFmpeg process
// for MPEG-4 Part 2 prediction across frames. No camera URL reaches FFmpeg.
func videoDecoder(ctx context.Context, track format.Format, send func(ws.OpCode, []byte)) (func(*rtp.Packet), func(), error) {
	switch f := track.(type) {
	case *format.MJPEG:
		d, e := f.CreateDecoder()
		if e != nil {
			return nil, nil, e
		}
		return func(p *rtp.Packet) {
			if frame, e := d.Decode(p); e == nil {
				send(ws.OpBinary, frame)
			}
		}, func() {}, nil
	case *format.MPEG4Video:
		d, e := f.CreateDecoder()
		if e != nil {
			return nil, nil, e
		}
		run, cancel := context.WithCancel(ctx)
		cmd := exec.CommandContext(run, "ffmpeg", "-nostdin", "-loglevel", "error", "-protocol_whitelist", "pipe", "-threads", "1", "-probesize", "32", "-analyzeduration", "0", "-f", "m4v", "-i", "pipe:0", "-threads", "1", "-f", "mpjpeg", "pipe:1")
		in, e := cmd.StdinPipe()
		if e != nil {
			cancel()
			return nil, nil, e
		}
		out, e := cmd.StdoutPipe()
		if e != nil {
			cancel()
			in.Close()
			return nil, nil, e
		}
		if e = cmd.Start(); e != nil {
			cancel()
			return nil, nil, e
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer cancel()
			r := multipart.NewReader(out, "ffmpeg")
			for {
				part, e := r.NextPart()
				if e != nil {
					return
				}
				const limit = 8 << 20
				b, e := io.ReadAll(io.LimitReader(part, limit+1))
				if e != nil || len(b) > limit {
					return
				}
				send(ws.OpBinary, b)
			}
		}()
		config := f.Config
		return func(p *rtp.Packet) {
			if frame, e := d.Decode(p); e == nil {
				if len(config) > 0 {
					_, _ = in.Write(config)
					config = nil
				}
				_, _ = in.Write(frame)
			}
		}, func() { cancel(); in.Close(); <-done; _ = cmd.Wait() }, nil
	default:
		cb, e := archiveDecoder(track, send)
		return cb, func() {}, e
	}
}
