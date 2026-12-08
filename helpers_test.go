package onvif

import (
	"encoding/xml"
	"strings"
)

// actionOp builds an operation whose body element is the last segment of
// action in the namespace before it.
func actionOp(endpoint, action string) Operation {
	i := strings.LastIndex(action, "/")
	return Operation{
		Service:  action[:i],
		Name:     action[i+1:],
		Action:   action,
		Input:    xml.Name{Space: action[:i], Local: action[i+1:]},
		Endpoint: endpoint,
	}
}

// addrOf is the address bound for namespace, or "".
func addrOf(s *Session, namespace string) string {
	xaddr, _ := s.XAddr(namespace)
	return xaddr
}
func ptr[T any](v T) *T { return &v }
