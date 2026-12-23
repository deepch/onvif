package main

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/media"
	"github.com/deepch/onvif/svc/media2"
)

var errUnsupportedEncoder = errors.New("encoder change outside advertised options for the current codec")

// Check a single option set. Combining maxima from different sets can
// produce a resolution and frame rate pair the camera never offered.
func (r encoderRequest) supported(cur, opt *encoderView, rates []float64, second bool) bool {
	if cur.Encoding == "" || (r.Encoding != "" && r.Encoding != cur.Encoding) || !slices.Contains(opt.Encodings, cur.Encoding) {
		return false
	}
	if (r.Width == 0) != (r.Height == 0) {
		return false
	}
	w, h, fps, bitrate, gov := cur.Width, cur.Height, cur.FrameRate, cur.Bitrate, cur.GovLength
	if r.Width != 0 {
		w, h = r.Width, r.Height
	}
	if r.FrameRate != 0 {
		fps = r.FrameRate
	}
	if r.Bitrate != 0 {
		bitrate = r.Bitrate
	}
	if r.GovLength != 0 {
		gov = r.GovLength
	}
	if (len(opt.Resolutions) > 0 || w != cur.Width || h != cur.Height) && !slices.Contains(opt.Resolutions, fmt.Sprintf("%dx%d", w, h)) {
		return false
	}
	if second {
		if (len(rates) > 0 || fps != cur.FrameRate) && !slices.Contains(rates, fps) {
			return false
		}
	} else if (opt.FrameRateMax > 0 || fps != cur.FrameRate) && (float64(int(fps)) != fps || fps < opt.FrameRateMin || fps > opt.FrameRateMax) {
		return false
	}
	if (opt.BitrateMax > 0 || bitrate != cur.Bitrate) && (bitrate < opt.BitrateMin || bitrate > opt.BitrateMax) {
		return false
	}
	if (opt.GovLengthMax > 0 || gov != cur.GovLength) && (gov < opt.GovLengthMin || gov > opt.GovLengthMax) {
		return false
	}
	return true
}

func updateEncoder(ctx context.Context, c soapCaller, run *toolRun, r encoderRequest, second bool) bool {
	token := schema.ReferenceToken(r.EncoderToken)
	profile := schema.ReferenceToken(r.Token)
	var first schema.VideoEncoderConfiguration
	var next schema.VideoEncoder2Configuration
	var cur *encoderView
	get := "GetVideoEncoderConfiguration"
	if second {
		get += "s"
	}
	read := func() ([]string, error) {
		if second {
			resp, err := media2.GetVideoEncoderConfigurations(ctx, c, media2.GetConfiguration{ConfigurationToken: &token})
			if err != nil {
				return nil, err
			}
			if len(resp.DecodeIssues()) != 0 {
				return nil, errNoEncoder
			}
			for _, config := range resp.Configurations {
				if config.Token == token {
					next = config
					cur = encoder2View(next)
					return []string{encoder2Line(next)}, nil
				}
			}
			return nil, errNoEncoder
		}
		resp, err := media.GetVideoEncoderConfiguration(ctx, c, media.GetVideoEncoderConfigurationRequest{ConfigurationToken: token})
		if err != nil {
			return nil, err
		}
		if len(resp.DecodeIssues()) != 0 || resp.Configuration.Token != token {
			return nil, errNoEncoder
		}
		first = resp.Configuration
		cur = encoderViewOf(first)
		return []string{encoderLine(first)}, nil
	}
	if !run.do(get, read) {
		return false
	}
	if !run.do("GetVideoEncoderConfigurationOptions", func() ([]string, error) {
		if second {
			resp, err := media2.GetVideoEncoderConfigurationOptions(ctx, c, media2.GetConfiguration{ConfigurationToken: &token, ProfileToken: &profile})
			if err != nil {
				return nil, err
			}
			if len(resp.DecodeIssues()) != 0 {
				return nil, errUnsupportedEncoder
			}
			for _, o := range resp.Options {
				opt := &encoderView{Encoding: cur.Encoding}
				lines := options2Lines([]schema.VideoEncoder2ConfigurationOptions{o}, opt)
				if r.supported(cur, opt, floats(string(val(o.FrameRatesSupported))), true) {
					return lines, nil
				}
			}
		} else {
			resp, err := media.GetVideoEncoderConfigurationOptions(ctx, c, media.GetVideoEncoderConfigurationOptionsRequest{ConfigurationToken: &token, ProfileToken: &profile})
			if err != nil {
				return nil, err
			}
			opt := &encoderView{Encoding: cur.Encoding}
			lines := optionsLines(resp.Options, opt)
			if len(resp.DecodeIssues()) == 0 && r.supported(cur, opt, nil, false) {
				return lines, nil
			}
		}
		return nil, errUnsupportedEncoder
	}) {
		return false
	}
	var want *encoderView
	if !run.do("SetVideoEncoderConfiguration", func() ([]string, error) {
		if second {
			applyEncoder2(&next, r)
			want = encoder2View(next)
			_, err := media2.SetVideoEncoderConfiguration(ctx, c, media2.SetVideoEncoderConfigurationRequest{Configuration: next})
			return []string{encoder2Line(next)}, err
		}
		applyEncoder(&first, r)
		want = encoderViewOf(first)
		_, err := media.SetVideoEncoderConfiguration(ctx, c, media.SetVideoEncoderConfigurationRequest{Configuration: first, ForcePersistence: true})
		return []string{encoderLine(first)}, err
	}) {
		return false
	}
	return run.do(get, func() ([]string, error) {
		lines, err := read()
		if err != nil || cur.Encoding != want.Encoding || cur.Width != want.Width || cur.Height != want.Height || cur.FrameRate != want.FrameRate || cur.Bitrate != want.Bitrate || cur.GovLength != want.GovLength {
			return nil, errors.New("write acknowledged but readback failed or differed. Check the camera before retrying")
		}
		return lines, nil
	})
}
