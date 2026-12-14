# short

Short links, pastes and files on your own domain (`short.example.com` below).
A small, self-hosted replacement for Kutt, with an MCP server for agents.

Each item is **public** or **protected**:

- A public item is served to anyone, with no auth gateway, at
  `https://short.example.com/<slug>`. A bare machine can run
  `curl -fsSL https://short.example.com/<slug> | bash`.
- A protected item is served only to a signed-in user at
  `https://short.example.com/p/<slug>`. Agents read it through the MCP.

A link answers 302 to its target. A paste is served verbatim. A file is served
inline with `nosniff` and a `sandbox` CSP, so uploaded HTML cannot act as the
UI origin.

## Surfaces

| Listener | Behind                                   | Serves                                                       |
| -------- | ---------------------------------------- | ------------------------------------------------------------ |
| `:8081`  | a reverse proxy that limits paths        | `GET/HEAD /{slug}` for public items, `/healthz`              |
| `:8080`  | a forward-auth gateway                   | UI, `/api`, `/p/{slug}`, `/mcp`, health, Nebartva callbacks  |

The public listener never reads identity headers. A protected or unknown slug
gets 303 to `/p/<slug>`, so the two look the same anonymously.

- **Browser**: Astryx UI and JSON API. short has no login of its own: a
  forward-auth gateway (Authelia, Authentik, oauth2-proxy, ...) signs the
  user in and sets identity headers, which short trusts only from
  `browser.trusted_proxy_ips`, for members of `allowed_groups`. Writes
  need same-origin `Origin`, `Sec-Fetch-Site` and the `X-Short-CSRF` token.
- **MCP** (`/mcp`): agents verified by
  [Nebartva](https://github.com/carlos-sarmiento/nebartva) holding the standing
  `short.access {"resource":"short"}` grant. Tools: `create_link`,
  `create_paste`, `create_file` (base64, at most 8 MiB), `list_items`,
  `get_item`, `update_item`, `delete_item`. New items default to protected.

Slugs match `^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`, are case-insensitive, and
cannot take a reserved path (`api`, `mcp`, `healthz`, `readyz`, `p`,
`assets`, ...). Random slugs are 6 characters from an unambiguous alphabet.

## Configuration

One YAML file, `/run/short/config.yaml` by default. Every key is required
unless marked optional, and unknown keys are rejected (`internal/config`).

```yaml
short:
  listen: 0.0.0.0:8080            # behind the forward-auth gateway
  public_listen: 0.0.0.0:8081     # anonymous GET/HEAD /{slug}
  public_origin: https://short.example.com
  data_dir: /var/lib/short
  csrf_key: <base64 of 32 random bytes>   # head -c 32 /dev/urandom | base64
  max_upload_bytes: 104857600
  browser:
    trusted_proxy_ips: [192.0.2.10]  # the gateway's socket address
    allowed_groups: [admins]
    headers:                         # optional; these are the defaults
      user: Remote-User
      email: Remote-Email            # "none" to ignore
      name: Remote-Name              # "none" to ignore
      groups: Remote-Groups
      group_separator: ","           # one of , | ; or a space
  nebartva:
    authority_url: https://nebartva.example.com
    service_id: short
    service_token: <token>
    validation_token: <token>
```

The `nebartva` block is required: short's MCP server authorizes agents
through a [Nebartva](https://github.com/carlos-sarmiento/nebartva) authority.

### Gateway header settings

| Gateway                             | `user`                 | `groups`                | `group_separator` |
| ----------------------------------- | ---------------------- | ----------------------- | ----------------- |
| Authelia                            | defaults               | defaults                | `,`               |
| Authentik (proxy outpost)           | `X-authentik-username` | `X-authentik-groups`    | `\|`              |
| oauth2-proxy (`--set-xauthrequest`) | `X-Auth-Request-User`  | `X-Auth-Request-Groups` | `,`               |

Set `email` and `name` to the gateway's headers too, or to `none`. The
gateway must overwrite or strip every configured header on requests it
forwards.

Agents and the Nebartva authority cannot sign in through a browser, so the
gateway must let `/mcp` and `/.well-known/nebartva/` through without its
login. Those routes authenticate with Nebartva attestations and tokens and
never read the identity headers, but the gateway should still strip
client-supplied copies of them there.

Mount the file at `/run/short/config.yaml`. Alternatively, the image's
entrypoint runs [kalip-init](https://github.com/carlos-sarmiento/kalip), which
fetches the file from a Kalip server when its `KALIP_INIT_*` variables are
set. Without them it only logs a warning and short reads the mounted file.

## Commands

```sh
short -config FILE                          # serve
short -config FILE snapshot -to DIR         # consistent backup (VACUUM INTO + blobs)
short -config FILE import-kutt -from F.json # import a Kutt links export
```

## Development

```sh
pnpm --dir web install && pnpm --dir web build   # UI into web/dist (embedded)
make check build
```

The image runs as any uid:gid with a read-only root
(`scripts/validate-arbitrary-uid.sh`). CI publishes
`ghcr.io/carlos-sarmiento/short` from `master`.

## Security

See [SECURITY.md](SECURITY.md).

## License

[AGPL-3.0-or-later](LICENSE).
