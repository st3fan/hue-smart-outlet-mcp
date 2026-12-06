package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type outlet struct {
	client                                      *http.Client
	key, deviceID, lightID, deviceURL, lightURL string
}

func newOutlet(c config) *outlet {
	transport := &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS12,
		// Authenticate a bridge addressed by IP using its operator-verified leaf
		// certificate. Hue certificates do not necessarily name the LAN IP.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				return errors.New("bridge certificate missing")
			}
			cert := state.PeerCertificates[0]
			now := time.Now()
			if sha256.Sum256(cert.Raw) != c.fingerprint || now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
				return errors.New("bridge certificate verification failed")
			}
			return nil
		},
	}}
	return &outlet{client: &http.Client{Transport: transport, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		key: c.key, deviceID: c.deviceID, lightID: c.lightID,
		deviceURL: c.bridgeURL + "/clip/v2/resource/device/" + c.deviceID,
		lightURL:  c.bridgeURL + "/clip/v2/resource/light/" + c.lightID}
}

type reference struct {
	RID   string `json:"rid"`
	RType string `json:"rtype"`
}
type device struct {
	ID      string
	Type    string
	Product struct {
		Archetype    string `json:"product_archetype"`
		Manufacturer string `json:"manufacturer_name"`
		Certified    bool   `json:"certified"`
	} `json:"product_data"`
	Services []reference
}
type light struct {
	ID    string
	Type  string
	Owner reference
	On    struct{ On *bool }
}

// The three call sites supply only URLs fixed at startup. Hue error descriptions
// and HTTP bodies may contain private information and never cross the MCP boundary.
func requestOne[T any](ctx context.Context, o *outlet, method, endpoint, body string) (T, error) {
	var zero T
	req, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(body))
	if err != nil {
		return zero, errors.New("invalid Hue request")
	}
	req.Header.Set("hue-application-key", o.key)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return zero, errors.New("Hue connection failed (check address, TLS pin and bridge availability)")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return zero, fmt.Errorf("Hue returned HTTP %d", resp.StatusCode)
	}
	const maxBody = 128 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	var envelope struct {
		Errors []json.RawMessage
		Data   []T
	}
	if err != nil || len(data) > maxBody || json.Unmarshal(data, &envelope) != nil ||
		envelope.Errors == nil || len(envelope.Errors) != 0 || len(envelope.Data) != 1 {
		return zero, errors.New("invalid or unsuccessful Hue response")
	}
	return envelope.Data[0], nil
}

func (o *outlet) status(ctx context.Context) (bool, error) {
	d, err := requestOne[device](ctx, o, http.MethodGet, o.deviceURL, "")
	if err != nil {
		return false, err
	}
	if d.Type != "device" || d.ID != o.deviceID || d.Product.Archetype != "plug" || !d.Product.Certified ||
		(d.Product.Manufacturer != "Signify Netherlands B.V." && d.Product.Manufacturer != "Philips") {
		return false, errors.New("configured device is not a recognized Hue smart plug")
	}
	lights := 0
	for _, s := range d.Services {
		if s.RType == "light" {
			if s.RID != o.lightID {
				return false, errors.New("device has a different light service")
			}
			lights++
		}
	}
	if lights != 1 {
		return false, errors.New("device must have exactly one matching light service")
	}
	l, err := requestOne[light](ctx, o, http.MethodGet, o.lightURL, "")
	if err != nil {
		return false, err
	}
	if l.Type != "light" || l.ID != o.lightID || l.Owner != (reference{o.deviceID, "device"}) || l.On.On == nil {
		return false, errors.New("light identity, ownership or switch state could not be verified")
	}
	return *l.On.On, nil
}

func (o *outlet) set(ctx context.Context, on bool) error {
	if _, err := o.status(ctx); err != nil {
		return err
	}
	body := fmt.Sprintf(`{"on":{"on":%t}}`, on)
	ack, err := requestOne[reference](ctx, o, http.MethodPut, o.lightURL, body)
	if err != nil || ack != (reference{o.lightID, "light"}) {
		return errors.New("switch request was not confirmed by Hue; check outlet_status")
	}
	return nil
}
