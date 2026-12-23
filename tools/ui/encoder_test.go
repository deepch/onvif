package main

import (
	"context"
	"errors"
	"testing"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/media"
)

type mediaEncoderFixture struct {
	config        schema.VideoEncoderConfiguration
	reads, writes int
}

func (f *mediaEncoderFixture) Call(_ context.Context, _ onvif.Operation, req, resp any) error {
	switch out := resp.(type) {
	case *media.GetVideoEncoderConfigurationResponse:
		f.reads++
		out.Configuration = f.config
		out.Configuration.RateControl = ptr(*f.config.RateControl)
	case *media.GetVideoEncoderConfigurationOptionsResponse:
		out.Options.H264 = &schema.H264Options{FrameRateRange: schema.IntRange{Min: 1, Max: 30}}
	case *media.SetVideoEncoderConfigurationResponse:
		set := req.(media.SetVideoEncoderConfigurationRequest)
		if !set.ForcePersistence || set.Configuration.Token != "main" {
			return errors.New("wrong configuration")
		}
		f.writes++
		f.config = set.Configuration
	default:
		return errors.New("unexpected call")
	}
	return nil
}

func TestMediaEncoderUpdate(t *testing.T) {
	f := &mediaEncoderFixture{config: schema.VideoEncoderConfiguration{Token: "main", Encoding: "H264", RateControl: &schema.VideoRateControl{FrameRateLimit: 15}}}
	a := newApp()
	if !updateEncoder(t.Context(), f, a.newRun("encoder"), encoderRequest{EncoderToken: "main", FrameRate: 25}, false) || f.reads != 2 || f.writes != 1 || f.config.RateControl.FrameRateLimit != 25 {
		t.Fatal("Media1 write or verification failed")
	}
}
