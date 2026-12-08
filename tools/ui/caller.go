package main

import (
	"context"
	"fmt"

	"github.com/deepch/onvif"
)

// Service namespaces the page builds sections from. Each one is matched
// exactly as the camera sent it in GetServices.
const (
	namespaceDeviceIO = "http://www.onvif.org/ver10/deviceIO/wsdl"
	namespaceEvents   = "http://www.onvif.org/ver10/events/wsdl"
)

// soapCaller is the Call method the generated svc functions use.
type soapCaller interface {
	Call(ctx context.Context, endpoint, action string, request, response any) error
}

// serviceCaller sends a call to the XAddr the camera returned for one
// service. A generated function passes an empty endpoint and the session
// would route by action. Some actions do not name the bound namespace,
// so the endpoint is filled here instead.
type serviceCaller struct {
	next     soapCaller
	endpoint string
}

func (c serviceCaller) Call(ctx context.Context, endpoint, action string, request, response any) error {
	if endpoint == "" {
		endpoint = c.endpoint
	}
	return c.next.Call(ctx, endpoint, action, request, response)
}

// xaddrOf returns the XAddr the camera sent for namespace, or "".
func xaddrOf(services []onvif.Service, namespace string) string {
	for _, svc := range services {
		if svc.Namespace == namespace && svc.XAddr != "" {
			return svc.XAddr
		}
	}
	return ""
}

// via returns a caller bound to the XAddr of namespace. The device
// service falls back to the address Connect used, because Connect always
// reaches it there. Any other absent namespace is an error and no call
// is sent.
func (a *app) via(session *onvif.Session, namespace string) (soapCaller, error) {
	xaddr := xaddrOf(session.Services(), namespace)
	if xaddr == "" && namespace == namespaceDevice {
		xaddr = a.currentEndpoint()
	}
	if xaddr == "" {
		return nil, fmt.Errorf("the %s service is not bound on this camera", serviceName(namespace))
	}
	return serviceCaller{next: session, endpoint: xaddr}, nil
}
