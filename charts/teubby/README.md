# teubby Helm chart

Self-host [Teubby](https://github.com/Orysse/teubby) from one `values.yaml`: the back end (Go, SQLite, one replica) and the front end (static nginx) behind one public host.

## Prerequisites

- Kubernetes 1.25+, a persistent volume provisioner (the SQLite database lives on a PVC).
- An OIDC provider (the back end requires one today): a client with callback URL `https://<host>/auth/callback` and a Secret with its client id and secret.
- An Ingress controller or a Gateway API gateway.

```sh
kubectl create secret generic teubby-oidc --from-literal=client_id=... --from-literal=client_secret=...
```

## Install from OCI

```sh
helm install teubby oci://ghcr.io/orysse/charts/teubby --version 0.9.0 \
  --set publicOrigin=https://teubby.example.com \
  --set oidc.issuer=https://auth.example.com \
  --set oidc.existingSecret=teubby-oidc \
  --set ingress.enabled=true --set ingress.className=nginx \
  --set ingress.tls.secretName=teubby-tls
```

or `helm install teubby oci://ghcr.io/orysse/charts/teubby --version 0.9.0 -f values.yaml`. See [examples/lab-assistants.values.yaml](examples/lab-assistants.values.yaml) for a full OIDC-only setup with declared rooms.

## Flux HelmRelease

```yaml
apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata: { name: teubby, namespace: teubby }
spec:
  interval: 1h
  url: oci://ghcr.io/orysse/charts/teubby
  ref: { semver: ">=0.9.0 <1.0.0" }
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata: { name: teubby, namespace: teubby }
spec:
  interval: 1h
  chartRef: { kind: OCIRepository, name: teubby }
  values:
    publicOrigin: https://teubby.example.com
    trustedProxies: [10.42.0.0/16]
    oidc: { issuer: https://auth.example.com, existingSecret: teubby-oidc }
    httpRoute:
      enabled: true
      parentRefs: [{ name: public, namespace: gateway, sectionName: teubby }]
```

## Secrets

Only `existingSecret` references: no secret value goes in `values.yaml`. The OIDC, Spotify and Navidrome secrets are mounted as files and the client ids are read with `secretKeyRef`. Rotating a secret needs `kubectl rollout restart deploy/<release>-back`; a change of `policy` restarts the back by itself (checksum annotation).

```sh
kubectl create secret generic teubby-token-key --from-literal=key="$(openssl rand -base64 32)"
```

`tokenKey` encrypts users' Spotify refresh tokens and is required with `spotify.enabled`. Back it up with the database.

## Exposure

Enable one of `ingress` or `httpRoute`. Both send `/ws/`, `/auth/`, `/api/` and `/healthz` to the back and everything else to the front.

**`/player/login` (the kiosk login) needs a method match.** The page is `GET /player/login` (front), the form submits `POST /player/login` (back). The front's nginx only serves static files (it answers 403 to anything but GET, it does not proxy), and an Ingress cannot route by method. So:

- `httpRoute` routes `/player/login` to the back for POST only. Everything works.
- `ingress` routes `/player/login` (Exact) to the back, so the POST works and the GET page does not (the back answers 405). With plain Ingress the kiosk cannot use the login page. Workarounds: use `httpRoute`, or add a controller-specific rule outside the chart (for ingress-nginx, a `server-snippet` sending GET `/player/login` to the front, when snippets are allowed).

WebSockets: ingress-nginx needs no upgrade configuration, but its default 60 s proxy timeouts cut idle sockets. Set `nginx.ingress.kubernetes.io/proxy-read-timeout: "3600"` and `proxy-send-timeout: "3600"`. The HTTPRoute sets `timeouts.request: 0s` on `/ws/`.

## Rooms and kiosks

```sh
kubectl exec deploy/<release>-back -- teubby player create <name> --room <slug>
```

Then open `https://<host>/player/login` on the kiosk and paste the token.

## NetworkPolicy

`networkPolicy.enabled` creates standard policies: the back accepts 8080 from `networkPolicy.ingressFrom` only and may reach DNS, the public internet on 443 (private ranges excluded), and the peers you list under `networkPolicy.oidc.to` / `networkPolicy.navidrome.to` (an in-cluster issuer or Navidrome). The front accepts the same ingress and has no egress. Set `ingressFrom` to your controller's or gateway's namespace.

## Values reference

| Key | Default | Description |
|---|---|---|
| `publicOrigin` | `""` (required) | `scheme://host[:port]` of the site |
| `trustedProxies` | `[]` | CIDRs whose `X-Forwarded-For` is trusted |
| `timezone` | `UTC` | `TZ` of both containers |
| `oidc.issuer` | `""` (required) | OIDC issuer URL |
| `oidc.existingSecret` | `""` (required) | Secret with the client id and secret |
| `oidc.clientIdKey` / `clientSecretKey` | `client_id` / `client_secret` | keys in that Secret |
| `spotify.enabled` | `false` | Spotify playlist imports |
| `spotify.existingSecret` | `""` | required when enabled |
| `spotify.clientIdKey` / `clientSecretKey` | `client_id` / `client_secret` | keys in that Secret |
| `tokenKey.existingSecret` / `key` | `""` / `key` | Spotify token encryption key; required with Spotify |
| `navidrome.enabled` | `false` | Navidrome source |
| `navidrome.url` / `user` | `""` | base URL and service account |
| `navidrome.existingSecret` / `passwordKey` | `""` / `password` | Secret with the account password |
| `navidrome.defaultGainDb` | `-6` | gain (-20 to 0) for songs without ReplayGain |
| `tuning.*` | README defaults | `presenceGrace` 150s, `startTimeout` 45s, `stallTimeout` 30s, `failureBreaker` 3, `playerReload` 4h, `longTrackWarn` 600s, `maxQueue` 30, `maxFolders` 20, `maxFolderItems` 200, `playsRetention` 2160h |
| `extraEnv` | `[]` | extra env entries for the back (`TEUBBY_ADMINS`, ...) |
| `policy` | local accounts, invites, rooms `ui` | rendered as JSON to the policy ConfigMap (`TEUBBY_CONFIG_FILE`); see `values.yaml` |
| `back.image.repository` / `tag` | `ghcr.io/orysse/teubby-back` / appVersion | back image |
| `back.persistence.*` | 1Gi, RWO, default class | `enabled`, `existingClaim`, `storageClass`, `size`, `accessModes`, `annotations` |
| `back.resources` | 192Mi request, 1Gi limit | yt-dlp and deno need the memory |
| `back.tmpSizeLimit` | `128Mi` | `/tmp` emptyDir |
| `front.replicas` | `1` | front replicas (the back is always 1) |
| `front.image.repository` / `tag` | `ghcr.io/orysse/teubby-front` / appVersion | front image |
| `front.resources`, `front.tmpSizeLimit` | 16Mi request, 64Mi limit; `16Mi` | |
| `back.* / front.*` | | `podAnnotations`, `podLabels`, `nodeSelector`, `tolerations`, `affinity`, `service.port`, `service.annotations` |
| `podSecurityContext`, `containerSecurityContext` | uid 65534, read-only root, no capabilities | both pods |
| `imagePullSecrets`, `nameOverride`, `fullnameOverride` | | |
| `ingress.enabled` | `false` | standard Ingress |
| `ingress.className`, `annotations`, `host`, `tls.secretName` | | host defaults to the one of `publicOrigin` |
| `httpRoute.enabled` | `false` | Gateway API HTTPRoute |
| `httpRoute.parentRefs` | `[]` | required when enabled |
| `httpRoute.hostname` | host of `publicOrigin` | |
| `httpRoute.responseHeaders` | HSTS, nosniff, referrer policy | set on every rule |
| `networkPolicy.enabled` | `false` | standard NetworkPolicies |
| `networkPolicy.ingressFrom` | `ingress-nginx` namespace | peers allowed to reach the pods |
| `networkPolicy.oidc` / `navidrome` | `to: []`, ports 443 / 4533 | extra egress peers |

## Releases

Teubby has one version (the repo's `VERSION`). A tag `vX.Y.Z` on the repo publishes both images as `X.Y.Z` and sets the chart `version` and `appVersion` to `X.Y.Z` before pushing it to `oci://ghcr.io/orysse/charts`, so both image tags default to `appVersion`. Set `back.image.tag` or `front.image.tag` only to pin one.
