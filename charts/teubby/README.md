# teubby Helm chart

Self-host [Teubby](https://github.com/Orysse/teubby) from one `values.yaml`: the back end (Go, SQLite or PostgreSQL, one replica) and the front end (static nginx) behind one public host.

## Prerequisites

- Kubernetes 1.25+, and either a persistent volume provisioner (SQLite, the default: the database lives on a PVC) or a PostgreSQL database (`database.type: postgres`: no volume at all).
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

## Database

`database.type: sqlite` (default) keeps the database in `/data/teubby.db` on a PVC (`back.persistence`), with daily backups next to it.

`database.type: postgres` uses an existing PostgreSQL: no PVC is created or mounted (`back.persistence` is ignored), `/tmp` stays an emptyDir, the schema is created at startup, and backups are the database's job (the back's internal backups are off). The credentials come from `database.existingSecret` (required), mounted as files. Two ways to connect:

- **URI mode** (default: `uriKey: uri`, `host` empty): the Secret's `uriKey` holds a full `postgres://` URI. CloudNativePG writes exactly that in its `<cluster>-app` Secret:

  ```yaml
  database:
    type: postgres
    existingSecret: teubby-pg-app    # CloudNativePG cluster "teubby-pg"
  ```

- **Parts mode** (`host` set, or `uriKey: ""`): the chart passes `host`, `port` (5432), `name`, `sslmode` (`require`) and the user, and mounts the password; the back builds the URL. The user is `database.user`, or else the Secret's `userKey` (`username`); the password is the Secret's `passwordKey` (`password`). `host` and `name` are required. For the Zalando operator, whose Secret `<user>.<cluster>.credentials.postgresql.acid.zalan.do` holds `username` and `password`:

  ```yaml
  database:
    type: postgres
    existingSecret: teubby.teubby-pg.credentials.postgresql.acid.zalan.do
    host: teubby-pg.db.svc.cluster.local   # the cluster's Service
    name: teubby
    # user: teubby                         # or leave empty: read from the Secret's `username`
  ```

With `networkPolicy.enabled`, list the database pods under `networkPolicy.database.to` (port 5432 by default).

### Switching from SQLite to PostgreSQL

`teubby import-sqlite` copies every table in one transaction, moves the id sequences past the imported ids, checks the row count of every table and prints them. It refuses unless the PostgreSQL schema is freshly migrated and empty: only the rooms that `serve` creates at boot (room `default`, declared rooms) may exist, and they are replaced. It works on a copy of the file in `/tmp` (raise `back.tmpSizeLimit` if `teubby.db` is bigger than about 100 MiB) and never writes to the old volume.

Names below use `<release>-teubby`, the chart's full name (just `teubby` when the release is named `teubby`).

1. **Create the database**, e.g. a CloudNativePG `Cluster` named `teubby-pg` (its `teubby-pg-app` Secret appears with it).
2. **Keep the old volume**: once `database.type` is `postgres` the chart stops rendering its PVC, and Helm would delete it on upgrade. Annotate it first (nothing to do if you used `back.persistence.existingClaim`):

   ```sh
   kubectl annotate pvc <release>-teubby-data helm.sh/resource-policy=keep
   ```

3. **Deploy with PostgreSQL and the old volume mounted read-only at `/import`**, at a quiet moment (the import refuses once someone has logged in to the new deployment):

   ```yaml
   database:
     type: postgres
     existingSecret: teubby-pg-app
     import:
       fromClaim: <release>-teubby-data
   ```

4. **Import**:

   ```sh
   kubectl exec deploy/<release>-teubby-back -- teubby import-sqlite /import/teubby.db
   ```

   If it refuses because data arrived meanwhile, empty the database (drop and recreate it, or its tables), restart the back and run it again.
5. **Restart** the back, which still holds the boot-time rooms in memory: `kubectl rollout restart deploy/<release>-teubby-back`.
6. **Clean up**: remove `database.import.fromClaim`, upgrade, check the site, then `kubectl delete pvc <release>-teubby-data`.

## Exposure

Enable one of `ingress` or `httpRoute`. Both send `/ws/`, `/auth/`, `/api/` and `/healthz` to the back and everything else to the front.

The kiosk login page is `GET /player/login` (front); its form posts to `/auth/player/login`, which is under `/auth/` and goes to the back with either option. `httpRoute` also keeps the old `POST /player/login` rule for pages from before 0.9.0 (to be removed after 1.0). Kiosks already logged in keep their 365-day session.

WebSockets: ingress-nginx needs no upgrade configuration, but its default 60 s proxy timeouts cut idle sockets. Set `nginx.ingress.kubernetes.io/proxy-read-timeout: "3600"` and `proxy-send-timeout: "3600"`. The HTTPRoute sets `timeouts.request: 0s` on `/ws/`.

## Rooms and kiosks

```sh
kubectl exec deploy/<release>-back -- teubby player create <name> --room <slug>
```

Then open `https://<host>/player/login` on the kiosk and paste the token.

## NetworkPolicy

`networkPolicy.enabled` creates standard policies: the back accepts 8080 from `networkPolicy.ingressFrom` only and may reach DNS, the public internet on 443 (private ranges excluded), and the peers you list under `networkPolicy.oidc.to` / `networkPolicy.navidrome.to` / `networkPolicy.database.to` (an in-cluster issuer, Navidrome or PostgreSQL). The front accepts the same ingress and has no egress. Set `ingressFrom` to your controller's or gateway's namespace.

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
| `tuning.*` | README defaults | `presenceGrace` 150s, `startTimeout` 45s, `stallTimeout` 30s, `failureBreaker` 3, `playerReload` 4h, `longTrackWarn` 600s, `maxQueue` 500, `maxFolders` 20, `maxFolderItems` 200, `playsRetention` 2160h |
| `extraEnv` | `[]` | extra env entries for the back (`TEUBBY_ADMINS`, ...) |
| `policy` | local accounts, invites, rooms `ui` | rendered as JSON to the policy ConfigMap (`TEUBBY_CONFIG_FILE`); see `values.yaml` |
| `back.image.repository` / `tag` | `ghcr.io/orysse/teubby-back` / appVersion | back image |
| `database.type` | `sqlite` | `sqlite` (PVC) or `postgres` (no PVC), see [Database](#database) |
| `database.existingSecret` | `""` | required with `postgres` |
| `database.uriKey` | `uri` | URI mode: key of a full `postgres://` URI (CloudNativePG) |
| `database.host`, `port`, `name`, `sslmode` | `""`, `5432`, `""`, `require` | parts mode (`host` set or `uriKey: ""`); `host` and `name` required |
| `database.user` / `userKey` / `passwordKey` | `""` / `username` / `password` | parts mode: the user (or its key in the Secret) and the password key |
| `database.import.fromClaim` | `""` | PVC mounted read-only at `/import` for `teubby import-sqlite` |
| `back.persistence.*` | 1Gi, RWO, default class | SQLite only: `enabled`, `existingClaim`, `storageClass`, `size`, `accessModes`, `annotations` |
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
| `networkPolicy.oidc` / `navidrome` / `database` | `to: []`, ports 443 / 4533 / 5432 | extra egress peers |

## Releases

Teubby has one version (the repo's `VERSION`). A tag `vX.Y.Z` on the repo publishes both images as `X.Y.Z` and sets the chart `version` and `appVersion` to `X.Y.Z` before pushing it to `oci://ghcr.io/orysse/charts`, so both image tags default to `appVersion`. Set `back.image.tag` or `front.image.tag` only to pin one.
