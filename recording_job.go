package onvif

import (
	"context"
	"errors"
	"strings"

	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/recording"
)

// SetRecordingActive changes an existing recording job to Active or Idle.
// The request is never retried here. Check RecordingJobState for actual state.
func (s *Session) SetRecordingActive(ctx context.Context, job string, active bool) error {
	if strings.TrimSpace(job) == "" {
		return errors.New("onvif: missing recording job")
	}
	mode := schema.RecordingJobMode("Idle")
	if active {
		mode = "Active"
	}
	_, e := recording.SetRecordingJobMode(ctx, s, recording.SetRecordingJobModeRequest{JobToken: schema.RecordingJobReference(job), Mode: mode})
	return e
}

// RecordingJobState reads the state of a configured device recording job.
func (s *Session) RecordingJobState(ctx context.Context, job string) (schema.RecordingJobStateInformation, error) {
	if strings.TrimSpace(job) == "" {
		return schema.RecordingJobStateInformation{}, errors.New("onvif: missing recording job")
	}
	r, e := recording.GetRecordingJobState(ctx, s, recording.GetRecordingJobStateRequest{JobToken: schema.RecordingJobReference(job)})
	if e != nil {
		return schema.RecordingJobStateInformation{}, e
	}
	return r.State, nil
}
