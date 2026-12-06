# Hue Smart Outlet MCP

A Streamable HTTP MCP server for one Philips Hue smart plug. A native MCP client connects to `http://127.0.0.1:8080/mcp` and sends `Authorization: Bearer <token>` on every request.

| Tool | Arguments | Result |
| --- | --- | --- |
| `outlet_status` | `{}` | `{"on":true}` or `{"on":false}`, as reported by the bridge |
| `outlet_on` | `{}` | `{"accepted":true}` when Hue acknowledges the request |
| `outlet_off` | `{}` | `{"accepted":true}` when Hue acknowledges the request |

An acknowledgement means the bridge accepted the switch request. Use `outlet_status` to read the reported state. If a write times out, its outcome may be unknown.

## Prepare the bridge

1. Identify the local HTTPS address of your own Hue Bridge. Obtain a dedicated application key through Hue's physical link-button pairing flow. The returned `username` is the v2 application key. [Hue getting started](https://developers.meethue.com/develop/hue-api-v2/getting-started/)
2. Export the bridge's leaf certificate from an **independently authenticated** connection (for example, a browser connection whose certificate validates for the bridge's Hue hostname). Save the PEM certificate locally as `bridge.pem`. Compute its SHA-256 fingerprint with the command below. An unverified first connection to an IP cannot establish the bridge's identity. The server uses the pin to authenticate the bridge at its LAN IP, checks certificate validity dates and requires TLS 1.2 or later. After renewal, verify and replace the pin. [Hue HTTPS guidance](https://developers.meethue.com/develop/application-design-guidance/using-https/)
3. Using an authenticated Hue API client during setup, read `GET /clip/v2/resource/device` with the `hue-application-key` header. Identify the physical plug by its configured Hue name and location. Its device record must have `product_data.product_archetype = plug`, a recognized Hue manufacturer (Signify Netherlands B.V. or Philips), and `certified = true`. Copy its `id` into `HUE_DEVICE_ID`. Copy the `rid` of its sole `services[]` entry of type `light` into `HUE_LIGHT_ID`. Read `GET /clip/v2/resource/light/<HUE_LIGHT_ID>` and check that its `owner` is that device. Re-pairing or moving the outlet to a new bridge may require new IDs. [Hue resource reference](https://developers.meethue.com/develop/hue-api-v2/api-reference/) · [Example Hue smart plug device record](https://github.com/niomwungeri-fabrice/hue-v2-api#managing-devices-with-hue-v2-api)

```sh
openssl x509 -in bridge.pem -outform DER | openssl dgst -sha256
```

## Run with Docker Compose

From the repository directory, create a private configuration file.

```sh
umask 077
cp .env.example .env
openssl rand -hex 32
```

Edit `.env`. Set `MCP_BEARER_TOKEN` to the freshly generated value. Supply your bridge URL, the 64 hex digits of the certificate fingerprint, application key and both lowercase UUIDs. The bridge address must be reachable from the container. Then start the server.

```sh
docker compose up --build -d
```

Configure your native MCP client for **Streamable HTTP**, URL `http://127.0.0.1:8080/mcp`, and the MCP bearer. For example, in a Codex CLI shell with that same token exported as `MCP_BEARER_TOKEN`, run the following.

```sh
codex mcp add hue-outlet --url http://127.0.0.1:8080/mcp --bearer-token-env-var MCP_BEARER_TOKEN
```

Only the host loopback port is published. Browser requests carrying an `Origin` header are rejected. For a trusted remote native client, put an authenticated HTTPS reverse proxy in front of the loopback listener and require TLS to carry the bearer. Stop the service with `docker compose down`.

## Scope and credentials

Each call reads only the two configured v2 resource URLs. The server checks the plug's product data, its single light service, the light's type, ID, owner and switch state. A failed check stops the operation before a write. Switching sends only `{"on":{"on":true}}` or `{"on":{"on":false}}` to the fixed light URL. The service rejects tool arguments, never enumerates devices at runtime and never follows bridge redirects.

The single-outlet boundary is enforced by this server. The Hue bridge key can have broader permissions if used directly. Give MCP clients only the separate MCP bearer. Keep the bridge key, bearer and `.env` private. Docker administrators can inspect container environment variables.

## Local development

With Go 1.25+ and the variables from `.env` exported, run `go run .`. The native binary binds to `127.0.0.1:8080` by default. `MCP_LISTEN_ADDR` overrides its listen address. Run `go test ./...` for the local HTTPS bridge fixture and MCP client tests. The tests use generated test credentials and loopback sockets.
