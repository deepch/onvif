package soap_test

import (
	"encoding/xml"
	"strings"

	"github.com/deepch/onvif/internal/soap"
)

// testOp builds an operation whose body element is the last segment of
// action in the namespace before it. Generated operations carry the WSDL
// input element instead.
func testOp(endpoint, action string) soap.Operation {
	i := strings.LastIndex(action, "/")
	return soap.Operation{
		Service:  action[:i],
		Name:     action[i+1:],
		Action:   action,
		Input:    xml.Name{Space: action[:i], Local: action[i+1:]},
		Endpoint: endpoint,
	}
}
