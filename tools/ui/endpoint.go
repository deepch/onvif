package main

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

// deviceEndpoint turns the address the developer typed into the absolute
// URL Open receives. A host or IP becomes
// http://host/onvif/device_service. An absolute http or https URL is
// returned unchanged. This program does that rewrite. The library does not.
func deviceEndpoint(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("address is empty")
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || !u.IsAbs() || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return "", errors.New("address must be an absolute http or https URL")
		}
		return raw, nil
	}
	if strings.ContainsAny(raw, " /?#@") {
		return "", errors.New("address must be a host or an absolute http or https URL")
	}
	endpoint := "http://" + bracketHost(raw) + "/onvif/device_service"
	u, err := url.Parse(endpoint)
	if err != nil || !u.IsAbs() || u.Hostname() == "" {
		return "", errors.New("address must be a host or an absolute http or https URL")
	}
	return endpoint, nil
}

func bracketHost(host string) string {
	if strings.HasPrefix(host, "[") || strings.Count(host, ":") <= 1 {
		return host
	}
	return "[" + host + "]"
}

// dialerURL is the RTSP URL passed to the dialer. When the stream URI has
// no userinfo, the session username and password are added on this copy
// only. The URI shown on the page is left unchanged.
func dialerURL(streamURI, username, password string) (string, error) {
	raw := strings.TrimSpace(streamURI)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "rtsp" && u.Scheme != "rtsps") {
		return "", errors.New("stream URI must be an absolute rtsp or rtsps URL")
	}
	if u.User != nil || (username == "" && password == "") {
		return raw, nil
	}
	u.User = url.UserPassword(username, password)
	return u.String(), nil
}

// displayStream is the stream URI the page may show. Userinfo is removed
// and a query is shown as "?…", because some cameras put a password there.
// A URI that does not parse is not shown at all.
func displayStream(raw string) (uri, host, path string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", "", ""
	}
	hasQuery := u.RawQuery != "" || u.ForceQuery
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	uri = u.String()
	path = u.EscapedPath()
	if hasQuery {
		uri += "?…"
		path += "?…"
	}
	return uri, u.Host, path
}

// parseLoopback requires a loopback IP and a port. Names and wildcard
// addresses are rejected so the program cannot listen on another interface.
func parseLoopback(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", errors.New("listen address must be host:port")
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", errors.New("listen address must be a loopback IP")
	}
	if port == "" {
		return "", errors.New("listen address must include a port")
	}
	return net.JoinHostPort(ip.String(), port), nil
}

func safeURI(raw string) string {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" {
		return "[invalid URL]"
	}
	if u.User != nil {
		u.User = url.User("REDACTED")
	}
	if u.RawQuery != "" {
		u.RawQuery = "REDACTED"
	}
	u.Fragment = ""
	return u.String()
}
func sameCamera(endpoint, stream string) bool {
	base, e := url.Parse(endpoint)
	if e != nil || base.Hostname() == "" {
		return false
	}
	u, e := url.Parse(stream)
	return e == nil && strings.EqualFold(base.Hostname(), u.Hostname())
}
