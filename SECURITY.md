# Security policy

## Reporting a vulnerability

Please report security problems privately through GitHub's private
vulnerability reporting:

<https://github.com/carlos-sarmiento/short/security/advisories/new>

Do not open a public issue for a vulnerability. Include the affected version
or commit, a description of the problem, and steps to reproduce it if you have
them. You will get an acknowledgement, and a fix will be published as a new
release.

## Deployment assumptions

short trusts its browser identity headers only from
`browser.trusted_proxy_ips`. The UI listener must be reachable only through
a forward-auth gateway that overwrites or strips client-supplied copies of
every configured header: `user`, `groups`, and `email` and `name` unless they
are set to `none`. The public listener never reads identity headers.

`/mcp` and `/.well-known/nebartva/` on the UI listener must bypass the
gateway's login: agents and the Nebartva authority call them with Nebartva
attestations and tokens, and those routes never read identity headers. The
gateway should still strip client-supplied identity headers on them.

CSRF tokens are an HMAC of the origin and the user, keyed by `csrf_key`.
Changing `csrf_key` invalidates every token.

## Supported versions

Only the latest commit on `master` and the most recent
`ghcr.io/carlos-sarmiento/short` image receive security fixes.
