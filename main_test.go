package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	deviceID   = "10000000-0000-4000-8000-000000000001"
	lightID    = "20000000-0000-4000-8000-000000000002"
	otherID    = "30000000-0000-4000-8000-000000000003"
	devicePath = "/clip/v2/resource/device/" + deviceID
	lightPath  = "/clip/v2/resource/light/" + lightID
	testKey    = "fixture-bridge-key"
	testBearer = "fixture-mcp-bearer-000000000000000000"
)

type fakeBridge struct {
	mu       sync.Mutex
	requests []string
	on       bool
	fault    string
	redirect string
}

func (b *fakeBridge) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	path := r.Method + " " + r.URL.RequestURI()
	b.requests = append(b.requests, path)
	if r.Header.Get("hue-application-key") != testKey || r.Header.Get("Authorization") != "" {
		t.Error("incorrect credential routing")
		w.WriteHeader(403)
		return
	}
	var item any
	switch path {
	case "GET " + devicePath:
		svc := map[string]string{"rid": lightID, "rtype": "light"}
		services := []map[string]string{svc}
		product := map[string]any{"product_archetype": "plug", "manufacturer_name": "Signify Netherlands B.V.", "certified": true}
		d := map[string]any{"id": deviceID, "type": "device", "metadata": map[string]string{"archetype": "plug"}, "product_data": product}
		switch b.fault {
		case "wrong device":
			d["id"] = otherID
		case "room":
			d["type"] = "room"
		case "bulb":
			product["product_archetype"] = "classic_bulb"
		case "other manufacturer":
			product["manufacturer_name"] = "Other"
		case "uncertified":
			product["certified"] = false
		case "missing service":
			services = nil
		case "group service":
			svc["rtype"] = "grouped_light"
		case "other service":
			svc["rid"] = otherID
		case "two lights":
			services = append(services, map[string]string{"rid": otherID, "rtype": "light"})
		case "no device":
			w.WriteHeader(404)
			return
		case "invalid key":
			w.WriteHeader(403)
			return
		case "Hue error":
			fmt.Fprintf(w, `{"errors":[{"description":%q}],"data":[]}`, testKey)
			return
		case "missing errors":
			io.WriteString(w, `{"data":[{}]}`)
			return
		case "malformed":
			io.WriteString(w, `{`)
			return
		case "redirect read":
			http.Redirect(w, r, b.redirect, 307)
			return
		}
		d["services"] = services
		item = d
	case "GET " + lightPath:
		l := map[string]any{"id": lightID, "type": "light", "on": map[string]bool{"on": b.on}, "owner": reference{deviceID, "device"}}
		switch b.fault {
		case "wrong light":
			l["id"] = otherID
		case "group":
			l["type"] = "grouped_light"
		case "wrong owner":
			l["owner"] = reference{otherID, "device"}
		case "group owner":
			l["owner"] = reference{deviceID, "zone"}
		case "missing state":
			delete(l, "on")
		}
		item = l
	case "PUT " + lightPath:
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Header.Get("Content-Type") != "application/json" {
			t.Error("invalid write")
		}
		switch string(body) {
		case `{"on":{"on":true}}`:
			b.on = true
		case `{"on":{"on":false}}`:
			b.on = false
		default:
			t.Errorf("unexpected switch payload %q", body)
		}
		switch b.fault {
		case "redirect write":
			http.Redirect(w, r, b.redirect, 307)
			return
		case "wrong acknowledgement":
			item = reference{otherID, "light"}
		default:
			item = reference{lightID, "light"}
		}
	default:
		t.Errorf("unexpected Hue request %s", path)
		w.WriteHeader(404)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"errors": []string{}, "data": []any{item}})
}

func (b *fakeBridge) setFault(f string) { b.mu.Lock(); defer b.mu.Unlock(); b.fault = f }
func (b *fakeBridge) takeRequests() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.requests
	b.requests = nil
	return r
}

type bearerTransport struct{}

func (bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+testBearer)
	return http.DefaultTransport.RoundTrip(r)
}

// Start the actual shipped executable with an isolated, fixture-only environment.
func startServer(t *testing.T, binary, bridge, pin string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	cmd := exec.CommandContext(ctx, binary)
	cmd.Env = []string{"MCP_LISTEN_ADDR=127.0.0.1:0", "HUE_BRIDGE_URL=" + bridge, "HUE_CERT_SHA256=" + pin,
		"HUE_DEVICE_ID=" + deviceID, "HUE_LIGHT_ID=" + lightID, "HUE_APP_KEY=" + testKey, "MCP_BEARER_TOKEN=" + testBearer}
	output, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); cmd.Wait() })
	line, err := bufio.NewReader(output).ReadString('\n')
	if err != nil {
		t.Fatalf("server startup: %s (%v)", line, err)
	}
	_, addr, ok := strings.Cut(strings.TrimSpace(line), "listening on ")
	if !ok {
		t.Fatalf("unexpected startup: %s", line)
	}
	return "http://" + addr + "/mcp"
}

func session(t *testing.T, ctx context.Context, url string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "outlet-test", Version: "1"}, nil)
	s, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: bearerTransport{}}, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestMCP(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "hue-smart-outlet-mcp")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %s (%v)", output, err)
	}
	sink := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("bridge redirect followed") }))
	defer sink.Close()
	b := &fakeBridge{redirect: sink.URL}
	bridge := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { b.serve(t, w, r) }))
	defer bridge.Close()
	pin := fmt.Sprintf("%x", sha256.Sum256(bridge.Certificate().Raw))
	endpoint := startServer(t, binary, bridge.URL, pin)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	t.Run("authorization before dispatch", func(t *testing.T) {
		payload := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"outlet_on","arguments":{}}}`
		for _, method := range []string{"POST", "GET", "DELETE"} {
			for _, tc := range []struct {
				auth, origin string
				want         int
			}{
				{"", "", 401}, {"Bearer wrong", "", 401}, {"Bearer " + testKey, "", 401}, {"Bearer " + testBearer, "https://untrusted.invalid", 403},
			} {
				req, _ := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json, text/event-stream")
				if tc.auth != "" {
					req.Header.Set("Authorization", tc.auth)
				}
				if tc.origin != "" {
					req.Header.Set("Origin", tc.origin)
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != tc.want {
					t.Fatalf("%s: got %d want %d", method, resp.StatusCode, tc.want)
				}
			}
		}
		if got := b.takeRequests(); len(got) != 0 {
			t.Fatalf("unexpected Hue traffic: %v", got)
		}
	})
	s := session(t, ctx, endpoint)
	list, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		data, _ := json.Marshal(tool.InputSchema)
		var schema struct {
			Type                 string
			AdditionalProperties *bool
			Properties           map[string]any
		}
		if json.Unmarshal(data, &schema) != nil || schema.Type != "object" || schema.AdditionalProperties == nil || *schema.AdditionalProperties || len(schema.Properties) != 0 {
			t.Fatalf("unexpected schema: %s", data)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"outlet_off", "outlet_on", "outlet_status"}) {
		t.Fatal(names)
	}
	call := func(t *testing.T, name string, want string) {
		t.Helper()
		result, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(result.StructuredContent)
		if result.IsError || string(data) != want {
			t.Fatalf("%s: got %+v, want %s", name, result, want)
		}
	}
	reads := []string{"GET " + devicePath, "GET " + lightPath}
	t.Run("switch and read back", func(t *testing.T) {
		for _, tc := range []struct{ tool, want string }{
			{"outlet_status", `{"on":false}`}, {"outlet_on", `{"accepted":true}`}, {"outlet_status", `{"on":true}`},
			{"outlet_off", `{"accepted":true}`}, {"outlet_status", `{"on":false}`},
		} {
			call(t, tc.tool, tc.want)
			expected := slices.Clone(reads)
			if tc.tool != "outlet_status" {
				expected = append(expected, "PUT "+lightPath)
			}
			if got := b.takeRequests(); !slices.Equal(expected, got) {
				t.Fatalf("%s: %+v", tc.tool, got)
			}
		}
	})
	t.Run("reject target arguments", func(t *testing.T) {
		for _, name := range names {
			for _, key := range []string{"target", "device_id", "light_id", "grouped_light", "on"} {
				result, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{key: otherID}})
				if err == nil && !result.IsError {
					t.Fatalf("%s accepted %s", name, key)
				}
			}
		}
		if got := b.takeRequests(); len(got) != 0 {
			t.Fatalf("unexpected Hue traffic: %v", got)
		}
	})
	for _, fault := range []string{"wrong device", "room", "bulb", "other manufacturer", "uncertified", "missing service",
		"group service", "other service", "two lights", "no device", "invalid key", "Hue error", "missing errors", "malformed",
		"redirect read", "wrong light", "group", "wrong owner", "group owner", "missing state", "redirect write", "wrong acknowledgement"} {
		t.Run(fault, func(t *testing.T) {
			b.setFault(fault)
			result, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "outlet_on", Arguments: map[string]any{}})
			if err != nil || !result.IsError {
				t.Fatalf("want tool error, got %+v, %v", result, err)
			}
			data, _ := json.Marshal(result)
			if strings.Contains(string(data), testKey) || strings.Contains(string(data), testBearer) {
				t.Fatal("credential in error")
			}
			got := b.takeRequests()
			if fault == "redirect write" || fault == "wrong acknowledgement" {
				if !reflect.DeepEqual(got, append(slices.Clone(reads), "PUT "+lightPath)) {
					t.Fatal(got)
				}
			} else if !slices.Equal(got, reads[:1]) && !slices.Equal(got, reads) {
				t.Fatal(got)
			}
		})
	}
	t.Run("wrong TLS pin", func(t *testing.T) {
		endpoint := startServer(t, binary, bridge.URL, strings.Repeat("0", 64))
		ss := session(t, ctx, endpoint)
		result, err := ss.CallTool(ctx, &mcp.CallToolParams{Name: "outlet_off", Arguments: map[string]any{}})
		if err != nil || !result.IsError {
			t.Fatalf("expected TLS error: %+v %v", result, err)
		}
		if got := b.takeRequests(); len(got) != 0 {
			t.Fatalf("TLS verification leaked HTTP request: %v", got)
		}
	})
}

func TestConfig(t *testing.T) {
	for k, v := range map[string]string{"HUE_BRIDGE_URL": "https://192.0.2.1", "HUE_DEVICE_ID": deviceID, "HUE_LIGHT_ID": lightID,
		"HUE_APP_KEY": testKey, "HUE_CERT_SHA256": strings.Repeat("a", 64), "MCP_BEARER_TOKEN": testBearer, "MCP_LISTEN_ADDR": ""} {
		t.Setenv(k, v)
	}
	c, err := loadConfig()
	if err != nil || c.listen != "127.0.0.1:8080" {
		t.Fatal("default configuration")
	}
	for _, tc := range []struct{ k, v string }{
		{"HUE_BRIDGE_URL", "http://192.0.2.1"}, {"HUE_BRIDGE_URL", "https://user@192.0.2.1"}, {"HUE_BRIDGE_URL", "https://192.0.2.1/lights"},
		{"HUE_DEVICE_ID", ""}, {"HUE_LIGHT_ID", "../grouped_light/1"}, {"HUE_LIGHT_ID", deviceID}, {"HUE_CERT_SHA256", "bad"},
		{"HUE_APP_KEY", ""}, {"MCP_BEARER_TOKEN", ""}, {"MCP_BEARER_TOKEN", "too-short"}, {"HUE_APP_KEY", testBearer},
	} {
		t.Run(tc.k, func(t *testing.T) {
			t.Setenv(tc.k, tc.v)
			if _, err := loadConfig(); err == nil {
				t.Fatal("accepted invalid configuration")
			}
		})
	}
}
