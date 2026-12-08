package main

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/analytics"
	"github.com/deepch/onvif/svc/media"
	"github.com/deepch/onvif/svc/media2"
)

// analyticsConfigLimit bounds how many analytics configurations one read
// walks. Each one costs four calls.
const analyticsConfigLimit = 4

// readProfileData reads the whole profile and its stream and snapshot
// URIs. The URIs are shown without userinfo or query.
func (a *app) readProfileData(ctx context.Context, run *toolRun, c soapCaller, profile onvif.Profile) {
	pt := schema.ReferenceToken(profile.Token)
	if profile.Service == onvif.NamespaceMedia2 {
		run.do("GetProfiles "+profile.Token, func() ([]string, error) {
			lines, err := flat(media2.GetProfiles(ctx, c, media2.GetProfilesRequest{Token: &pt, Type: []string{"All"}}))
			return trimPrefix(lines, "Profiles."), err
		})
		run.do("GetStreamUri", func() ([]string, error) {
			resp, err := media2.GetStreamUri(ctx, c, media2.GetStreamUriRequest{Protocol: "RTSP", ProfileToken: pt})
			if err != nil {
				return nil, err
			}
			return []string{"Uri: " + shownURI(resp.Uri)}, nil
		})
		run.do("GetSnapshotUri", func() ([]string, error) {
			resp, err := media2.GetSnapshotUri(ctx, c, media2.GetSnapshotUriRequest{ProfileToken: pt})
			if err != nil {
				return nil, err
			}
			return []string{"Uri: " + shownURI(resp.Uri)}, nil
		})
		return
	}
	run.do("GetProfile "+profile.Token, func() ([]string, error) {
		lines, err := flat(media.GetProfile(ctx, c, media.GetProfileRequest{ProfileToken: pt}))
		return trimPrefix(lines, "Profile."), err
	})
	run.do("GetSnapshotUri", func() ([]string, error) {
		resp, err := media.GetSnapshotUri(ctx, c, media.GetSnapshotUriRequest{ProfileToken: pt})
		if err != nil {
			return nil, err
		}
		return []string{"Uri: " + shownURI(resp.MediaUri.Uri)}, nil
	})
}

// trimPrefix drops the response wrapper name from each "Path: value" line.
func trimPrefix(lines []string, prefix string) []string {
	for i, line := range lines {
		lines[i] = strings.TrimPrefix(line, prefix)
	}
	return lines
}

// shownURI removes userinfo and the query, which can hold a password.
func shownURI(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "(empty)"
	}
	uri, _, _ := displayStream(raw)
	if uri == "" {
		return "(not a URL)"
	}
	return uri
}

// readAnalytics lists the analytics configurations of the media service
// and, for each one, the modules and rules it runs and the ones the
// camera supports. It only reads.
func (a *app) readAnalytics(ctx context.Context, session *onvif.Session, run *toolRun) {
	c, ok := a.runVia(session, run, namespaceAnalytics)
	if !ok {
		return
	}
	run.do("GetServiceCapabilities", func() ([]string, error) {
		return flat(analytics.GetServiceCapabilities(ctx, c, analytics.GetServiceCapabilitiesRequest{}))
	})

	var configs []schema.VideoAnalyticsConfiguration
	switch {
	case a.bound(onvif.NamespaceMedia2):
		m, _ := a.via(session, onvif.NamespaceMedia2)
		run.do("GetAnalyticsConfigurations", func() ([]string, error) {
			resp, err := media2.GetAnalyticsConfigurations(ctx, m, media2.GetConfiguration{})
			if err != nil {
				return nil, err
			}
			configs = resp.Configurations
			return analyticsConfigLines(configs), nil
		})
	case a.bound(onvif.NamespaceMedia):
		m, _ := a.via(session, onvif.NamespaceMedia)
		run.do("GetVideoAnalyticsConfigurations", func() ([]string, error) {
			resp, err := media.GetVideoAnalyticsConfigurations(ctx, m, media.GetVideoAnalyticsConfigurationsRequest{})
			if err != nil {
				return nil, err
			}
			configs = resp.Configurations
			return analyticsConfigLines(configs), nil
		})
	}
	if len(configs) == 0 {
		return
	}
	if len(configs) > analyticsConfigLimit {
		configs = configs[:analyticsConfigLimit]
	}
	for _, cfg := range configs {
		tok := cfg.Token
		run.do("GetAnalyticsModules "+string(tok), func() ([]string, error) {
			resp, err := analytics.GetAnalyticsModules(ctx, c, analytics.GetAnalyticsModulesRequest{ConfigurationToken: tok})
			if err != nil {
				return nil, err
			}
			return orNone(configLines(resp.AnalyticsModule), "no analytics modules"), nil
		})
		run.do("GetSupportedAnalyticsModules "+string(tok), func() ([]string, error) {
			resp, err := analytics.GetSupportedAnalyticsModules(ctx, c, analytics.GetSupportedAnalyticsModulesRequest{ConfigurationToken: tok})
			if err != nil {
				return nil, err
			}
			return orNone(descriptionLines(resp.SupportedAnalyticsModules.AnalyticsModuleDescription), "no supported analytics modules"), nil
		})
		run.do("GetRules "+string(tok), func() ([]string, error) {
			resp, err := analytics.GetRules(ctx, c, analytics.GetRulesRequest{ConfigurationToken: tok})
			if err != nil {
				return nil, err
			}
			return orNone(configLines(resp.Rule), "no rules"), nil
		})
		run.do("GetSupportedRules "+string(tok), func() ([]string, error) {
			resp, err := analytics.GetSupportedRules(ctx, c, analytics.GetSupportedRulesRequest{ConfigurationToken: tok})
			if err != nil {
				return nil, err
			}
			return orNone(descriptionLines(resp.SupportedRules.RuleDescription), "no supported rules"), nil
		})
	}
}

func analyticsConfigLines(configs []schema.VideoAnalyticsConfiguration) []string {
	lines := []string{}
	for _, cfg := range configs {
		head := string(cfg.Token)
		lines = append(lines, head+" · Name: "+string(cfg.Name), fmt.Sprintf("%s · UseCount: %d", head, cfg.UseCount))
		for _, m := range cfg.AnalyticsEngineConfiguration.AnalyticsModule {
			lines = append(lines, head+" · Module: "+m.Name+" ("+m.Type+")")
		}
		for _, r := range cfg.RuleEngineConfiguration.Rule {
			lines = append(lines, head+" · Rule: "+r.Name+" ("+r.Type+")")
		}
	}
	return orNone(lines, "no analytics configurations")
}

// configLines shows each module or rule with its type and parameters.
func configLines(list []schema.Config) []string {
	lines := []string{}
	for _, m := range list {
		lines = append(lines, m.Name+" · Type: "+m.Type)
		for _, item := range m.Parameters.SimpleItem {
			lines = append(lines, m.Name+" · "+item.Name+": "+item.Value)
		}
		for _, item := range m.Parameters.ElementItem {
			lines = append(lines, m.Name+" · "+item.Name+": (element)")
		}
	}
	return lines
}

// descriptionLines shows each supported module or rule and the type of
// each of its parameters.
func descriptionLines(list []schema.ConfigDescription) []string {
	lines := []string{}
	for _, d := range list {
		lines = append(lines, d.Name+" · fixed: "+fmt.Sprint(val(d.Fixed)))
		for _, p := range d.Parameters.SimpleItemDescription {
			lines = append(lines, d.Name+" · "+p.Name+": "+p.Type)
		}
		for _, p := range d.Parameters.ElementItemDescription {
			lines = append(lines, d.Name+" · "+p.Name+": "+p.Type+" (element)")
		}
	}
	return lines
}

// readService calls every read-only Get of one service the camera
// returned, the same list the full test uses. A Get that needs a token
// uses a token from the cached profiles or from an earlier answer.
func (a *app) readService(ctx context.Context, session *onvif.Session, run *toolRun, namespace string) {
	if namespace == "" {
		run.view.Error = "no service was named"
		return
	}
	if namespace != namespaceDevice && xaddrOf(session.Services(), namespace) == "" {
		run.view.Error = "the " + serviceWord(namespace) + " service is not bound on this camera"
		return
	}
	run.view.Service = namespace
	plan := planFull(fullOps, map[string]bool{strings.ToLower(namespace): true})
	var tokens fullTokens
	a.mu.Lock()
	for _, p := range a.profiles {
		tokens.addProfile(p.Service, p.Token)
	}
	for _, d := range a.details {
		addToken(&tokens.videoSource, d.VideoSource)
		addToken(&tokens.ptzNode, d.PTZNode)
	}
	a.mu.Unlock()
	ran := 0
	for _, op := range plan {
		if !strings.EqualFold(op.namespace, namespace) {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		ran++
		if op.skip != "" {
			run.view.Items = append(run.view.Items, toolItem{Operation: op.name, Lines: []string{"Skipped: " + op.skip}})
			continue
		}
		tok := ""
		if op.need != "" {
			tok = tokens.token(op.need, op.namespace)
			if tok == "" {
				run.view.Items = append(run.view.Items, toolItem{Operation: op.name, Lines: []string{"Skipped: no " + op.need + " is known"}})
				continue
			}
		}
		op := op
		run.do(op.name, func() (lines []string, err error) {
			defer func() {
				if p := recover(); p != nil {
					lines, err = nil, fmt.Errorf("panic: %v", p)
				}
			}()
			resp, err := op.call(ctx, session, tok)
			if err != nil {
				return nil, err
			}
			tokens.harvest(resp)
			return flatAny(resp), nil
		})
	}
	if ran == 0 {
		run.view.Error = "this program has no read-only Get for this service"
	}
}

// flatAny is flat for an answer of any type.
func flatAny(resp any) []string {
	v := reflect.ValueOf(resp)
	if !v.IsValid() || (v.Kind() == reflect.Pointer && v.IsNil()) {
		return []string{"empty response"}
	}
	lines := []string{}
	flatten(v, "", &lines)
	return orNone(lines, "empty response")
}
