package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type noArgs struct{}
type state struct {
	On bool `json:"on"`
}
type acknowledgement struct {
	Accepted bool `json:"accepted"`
}

func handler(c config) http.Handler {
	o := newOutlet(c)
	server := mcp.NewServer(&mcp.Implementation{Name: "hue-smart-outlet-mcp", Version: "0.1.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "outlet_status", Description: "Read the configured outlet's on/off state."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, state, error) {
			on, err := o.status(ctx)
			return nil, state{on}, err
		})
	addSwitch := func(name, description string, on bool) {
		mcp.AddTool(server, &mcp.Tool{Name: name, Description: description},
			func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, acknowledgement, error) {
				err := o.set(ctx, on)
				return nil, acknowledgement{err == nil}, err
			})
	}
	addSwitch("outlet_on", "Ask Hue to switch the configured outlet on.", true)
	addSwitch("outlet_off", "Ask Hue to switch the configured outlet off.", false)
	endpoint := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: 64 << 10})
	expected := sha256.Sum256([]byte(c.bearer))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		values := r.Header.Values("Authorization")
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		received := sha256.Sum256([]byte(token))
		if len(values) != 1 || !ok || !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(expected[:], received[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="hue-smart-outlet-mcp"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		// This endpoint is for native MCP clients. No browser origin is trusted.
		if len(r.Header.Values("Origin")) != 0 {
			http.Error(w, "browser origins are not supported", http.StatusForbidden)
			return
		}
		endpoint.ServeHTTP(w, r)
	})
}

func main() {
	c, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	server := &http.Server{Addr: c.listen, Handler: handler(c), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listening on %s", listener.Addr())
	log.Fatal(server.Serve(listener))
}
