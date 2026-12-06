package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
)

type config struct {
	bridgeURL, key, deviceID, lightID, bearer, listen string
	fingerprint                                       [sha256.Size]byte
}

var resourceID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var bearerSyntax = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)

func loadConfig() (config, error) {
	c := config{
		bridgeURL: os.Getenv("HUE_BRIDGE_URL"), key: os.Getenv("HUE_APP_KEY"),
		deviceID: os.Getenv("HUE_DEVICE_ID"), lightID: os.Getenv("HUE_LIGHT_ID"),
		bearer: os.Getenv("MCP_BEARER_TOKEN"), listen: os.Getenv("MCP_LISTEN_ADDR"),
	}
	u, err := url.Parse(c.bridgeURL)
	if err != nil || u.Scheme != "https" || net.ParseIP(u.Hostname()) == nil || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || strings.Contains(c.bridgeURL, "#") {
		return c, errors.New("HUE_BRIDGE_URL must be an HTTPS origin with a bridge IP address")
	}
	c.bridgeURL = "https://" + u.Host
	if !resourceID.MatchString(c.deviceID) || !resourceID.MatchString(c.lightID) || c.deviceID == c.lightID {
		return c, errors.New("HUE_DEVICE_ID and HUE_LIGHT_ID must be distinct lowercase resource UUIDs")
	}
	if c.key == "" || strings.IndexFunc(c.key, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return c, errors.New("HUE_APP_KEY is required and must be a printable HTTP header value")
	}
	if len(c.bearer) < 32 || !bearerSyntax.MatchString(c.bearer) || c.key == c.bearer {
		return c, errors.New("MCP_BEARER_TOKEN must be a separate bearer token of at least 32 characters")
	}
	fingerprint, err := hex.DecodeString(os.Getenv("HUE_CERT_SHA256"))
	if err != nil || len(fingerprint) != sha256.Size {
		return c, errors.New("HUE_CERT_SHA256 must contain the 64 hex digits of the bridge certificate fingerprint")
	}
	copy(c.fingerprint[:], fingerprint)
	if c.listen == "" {
		c.listen = "127.0.0.1:8080"
	}
	return c, nil
}
