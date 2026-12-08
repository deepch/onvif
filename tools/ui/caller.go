package main

import (
	"fmt"

	"github.com/deepch/onvif"
)

// Service namespaces the page builds sections from. A camera may spell
// one differently, such as deviceIO; onvif.SameNamespace matches both.
const (
	namespaceDeviceIO = onvif.NamespaceDeviceIO
	namespaceEvents   = onvif.NamespaceEvents
)

// soapCaller is the caller the generated svc functions take.
type soapCaller = onvif.Caller

// xaddrOf returns the XAddr the camera sent for namespace, in any
// spelling the library accepts, or "".
func xaddrOf(services []onvif.Service, namespace string) string {
	for _, svc := range services {
		if svc.Namespace == namespace && svc.XAddr != "" {
			return svc.XAddr
		}
	}
	for _, svc := range services {
		if onvif.SameNamespace(svc.Namespace, namespace) && svc.XAddr != "" {
			return svc.XAddr
		}
	}
	return ""
}

// via returns the session after checking that the camera bound
// namespace. The session routes each call to the service its operation
// belongs to. The device service is always reachable at the address
// Connect used. Any other absent namespace is an error and no call is
// sent.
func (a *app) via(session *onvif.Session, namespace string) (soapCaller, error) {
	if namespace == namespaceDevice {
		return session, nil
	}
	if _, ok := session.XAddr(namespace); !ok {
		return nil, fmt.Errorf("the %s service is not bound on this camera", serviceName(namespace))
	}
	return session, nil
}

// ptr returns a pointer to v, for optional request fields.
func ptr[T any](v T) *T { return &v }

// val returns the value p points to, or the zero value.
func val[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
