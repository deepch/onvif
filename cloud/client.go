// Package cloud implements the ONVIF 25.12 Cloud Integration and Storage
// Configuration Renewal HTTP operations. Supply authentication and trust
// policy through the HTTP transport. Use separate clients for separate origins.
package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client sends requests only to the configured HTTPS base URL.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// DeviceConfiguration holds sensitive sharing data. Byte slices use JSON base64.
type DeviceConfiguration struct {
	ShareToken           []byte                `json:"shareToken"`
	EndpointReferences   []string              `json:"endpointReferences"`
	Uplinks              []Uplink              `json:"uplinkConfigurations"`
	AuthorizationServers []AuthorizationServer `json:"authorizationServerConfigurations"`
	Policies             []Policy              `json:"certPathValidationPolicies"`
}
type Uplink struct {
	RemoteAddress string `json:"remoteAddress"`
	UserLevel     string `json:"userLevel"`
	Policy        string `json:"certPathValidationPolicyAlias"`
}
type AuthorizationServer struct {
	ServerURI string `json:"serverUri"`
	ClientID  string `json:"clientId"`
	Scope     string `json:"scope,omitempty"`
	Policy    string `json:"certPathValidationPolicyAlias"`
}
type Policy struct {
	Alias        string   `json:"alias"`
	TrustAnchors [][]byte `json:"trustAnchors"`
}

// Storage contains temporary credentials. Never log the response.
type Storage struct {
	Region     string `json:"region"`
	StorageURI string `json:"storageUri"`
	User       struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Token    string `json:"token"`
	} `json:"user"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// StatusError exposes only the status and recognized ONVIF error labels.
type StatusError struct {
	Code   int
	Reason string
}

func (e *StatusError) Error() string {
	return strings.TrimSpace(fmt.Sprintf("onvif cloud: HTTP %d %s", e.Code, e.Reason))
}

func (c Client) call(ctx context.Context, path string, in, out any) error {
	u, e := url.Parse(c.BaseURL)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("onvif cloud: invalid HTTPS base URL")
	}
	method := http.MethodGet
	var body io.Reader
	if in != nil {
		b, e := json.Marshal(in)
		if e != nil {
			return e
		}
		body = bytes.NewReader(b)
		method = http.MethodPost
	}
	req, e := http.NewRequestWithContext(ctx, method, u.JoinPath(path).String(), body)
	if e != nil {
		return e
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := http.Client{Timeout: 30 * time.Second}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, e := client.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	const maxBody = 1 << 20
	b, e := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if e != nil {
		return e
	}
	if len(b) > maxBody {
		return errors.New("onvif cloud: oversized response")
	}
	if resp.StatusCode != http.StatusOK {
		status := &StatusError{Code: resp.StatusCode}
		var v struct{ Error string }
		if json.Unmarshal(b, &v) == nil && (v.Error == "Invalid configuration" || v.Error == "Invalid JWT") {
			status.Reason = v.Error
		}
		return status
	}
	if out != nil && (bytes.Equal(bytes.TrimSpace(b), []byte("null")) || json.Unmarshal(b, out) != nil) {
		return errors.New("onvif cloud: invalid JSON response")
	}
	return nil
}

func (c Client) StartDeviceSharing(ctx context.Context, devices []DeviceConfiguration) error {
	invalid := errors.New("onvif cloud: incomplete device configuration")
	if len(devices) == 0 {
		return invalid
	}
	for _, d := range devices {
		if len(d.ShareToken) == 0 || d.EndpointReferences == nil || d.Uplinks == nil || d.AuthorizationServers == nil || d.Policies == nil {
			return invalid
		}
		for _, v := range d.Uplinks {
			if v.RemoteAddress == "" || v.Policy == "" || (v.UserLevel != "Administrator" && v.UserLevel != "Operator" && v.UserLevel != "User") {
				return invalid
			}
		}
		for _, v := range d.AuthorizationServers {
			if v.ServerURI == "" || v.ClientID == "" || v.Policy == "" {
				return invalid
			}
		}
		for _, v := range d.Policies {
			if v.Alias == "" || v.TrustAnchors == nil {
				return invalid
			}
		}
	}
	return c.call(ctx, "startDeviceSharing", map[string]any{"deviceConfigurations": devices}, nil)
}
func (c Client) DeviceSharingCompleted(ctx context.Context, token string, publicKey []byte) error {
	if token == "" || len(publicKey) == 0 {
		return errors.New("onvif cloud: missing sharing token or public key")
	}
	return c.call(ctx, "deviceSharingCompleted", map[string]any{"shareToken": token, "devicePublicKey": publicKey}, nil)
}
func (c Client) AvailableFWImages(ctx context.Context, model string) ([]string, error) {
	if strings.TrimSpace(model) == "" {
		return nil, errors.New("onvif cloud: missing model")
	}
	var versions []string
	e := c.call(ctx, "getAvailableFWImages", map[string]string{"model": model}, &versions)
	return versions, e
}
func (c Client) RenewStorage(ctx context.Context) (Storage, error) {
	var s Storage
	if e := c.call(ctx, "Configuration-Renewal", nil, &s); e != nil {
		return Storage{}, e
	}
	if s.StorageURI == "" || !s.ExpiresAt.IsZero() && !s.ExpiresAt.After(time.Now()) {
		return Storage{}, errors.New("onvif cloud: missing storage URI or expired configuration")
	}
	return s, nil
}
