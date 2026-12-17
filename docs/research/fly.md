# Fly.io Machines and the cloud-machine image: research (retrieved 2026-12-16)

Scope: questions 1–6 of the contracts-phase brief (Machines REST API, tokens, scale to zero, sizes and prices, the
machine image, own Linux machine). Method: primary sources were downloaded on 2026-12-16 into the research scratch
directory and read as data (nothing in them was executed or installed). No Fly.io account was used, so no
authenticated API call was made; the only live API calls were the unauthenticated `GET /v1/platform/regions` (HTTP
200) and an unauthenticated `GET /v1/apps?org_slug=personal` (HTTP 401). Keys in brackets, such as [F-spec], point to
the Sources list at the end. As of today `fly.io/docs/*` redirects (301) to `docs.fly.io/*`, and `docs.machines.dev`
redirects to `https://docs.fly.io/api/machines`, which links the spec at `https://docs.fly.io/api/machines/openapi.json`.

The owner's 2026-12-16 plan change (WebDAV, app passwords, in-browser editing, open in app) does not touch Fly: WebDAV
lives in the Worker, and the cloud machine sees WebDAV edits only as ordinary commits through sync.

## Answers

### 1. Machines REST API

#### 1.1 Base URL, authentication, limits, errors

- Public base URL `https://api.machines.dev` (all paths start with `/v1`); internal base URL `http://_api.internal:4280`
  from inside the organization's private WireGuard network [F-work]. The spec's only server is `https://api.machines.dev`
  [F-spec].
- Header: `Authorization: Bearer <token>`. Tokens from `fly tokens create` begin with `FlyV1 ` and are sent as
  `Authorization: FlyV1 fm2_...`; pasting the whole string after `Bearer` is also accepted [F-work]. The spec declares
  one scheme, `FlyBearerAuth` (HTTP bearer) [F-spec]. flyctl sends `FlyV1 ` + comma-joined macaroons, and `Bearer ` for
  non-macaroon (user/OAuth) tokens (fly-go `tokens/tokens.go:235-260`). The token returned by the deploy-token endpoint
  already includes the `FlyV1 ` prefix and is "ready to be used as an `Authorization` header value" [F-spec
  `CreateAppDeployTokenResponse`].
- Rate limits: per action (create, start, …), per Machine or App: 1 req/s with short bursts to 3 req/s; Get Machine
  5 req/s, bursts to 10 req/s; app deletions 100 per minute [F-work].
- Errors: `ErrorResponse {error, status, details(deprecated)}`; `status` is one of `unknown`, `insufficient_capacity`,
  `volume_placement_capacity`, `exec_request_too_large`, `exec_output_too_large`, `name_taken` [F-spec
  `main.statusCode`]. Create and update "can fail … you might need to retry the request, or to fall back to another
  region" [F-spec `Machines_create`, F-mres].

#### 1.2 Endpoints (all under `https://api.machines.dev`)

| Operation | Method and path | Request (key fields) | Response / notes |
| - | - | - | - |
| Create app | `POST /v1/apps` | body `{name*, org_slug*, network?, enable_subdomains?, idempotency_key?}`; header `Idempotency-Key` (must match the body value if both are sent). `org_slug` may be `"personal"`. | `201 {id, created_at}` (`id` is the app **name**); `422` with `status: name_taken` [F-spec] |
| List apps | `GET /v1/apps?org_slug=*` | `limit` 1–5000 enables paging, `cursor` (expires 30 min), `app_role` | `{apps[], next_cursor, total_apps}` [F-spec] |
| Get / delete app | `GET`, `DELETE /v1/apps/{app}` | | `App {id, name, status: pending/deployed/suspended, machine_count, volume_count, organization, network}`; delete → `202` [F-spec] |
| List machines | `GET /v1/apps/{app}/machines` | `include_deleted`, `include_leases`, `region`, `state` (comma list), `summary`, `metadata.{key}=value` (exact, ANDed), `limit` 1–1000 + `cursor` (from the `fly-next-cursor` response header) | `Machine[]` [F-spec] |
| Get machine | `GET /v1/apps/{app}/machines/{id}` | `version`, `include_leases` | `Machine {id, name, state, region, config, image_ref, version, events (≤5 newest), host_status, private_ip, created_at, updated_at, nonce, lease}` [F-spec] |
| Create machine | `POST /v1/apps/{app}/machines` | `{config*, region?, name?, skip_launch?, lease_ttl?, min_secrets_version?, skip_secrets?, skip_service_registration?}` (region is top level, not in `config`) | `200 Machine`; boots unless `skip_launch` (then ends `stopped`) [F-spec, F-mres] |
| Update machine | `POST /v1/apps/{app}/machines/{id}` | `{config* (replaces the whole config), current_version?, min_secrets_version?, skip_launch?, skip_secrets?}`; `region`, `name`, `lease_ttl` ignored | `200 Machine`; `409` if `current_version` is stale; reboots a running machine (see 1.4) [F-spec, F-mres] |
| Start | `POST …/{id}/start` | none | `{previous_state, migrated, new_host}` [F-spec] |
| Stop | `POST …/{id}/stop` | optional `{signal, timeout}` (Go duration) | defaults: `config.stop_config`, else `SIGINT` / `5s` [F-spec `StopRequest`] |
| Suspend | `POST …/{id}/suspend` | none | requirements in 1.4 |
| Restart | `POST …/{id}/restart?timeout=&signal=` | | [F-spec] |
| Wait | `GET …/{id}/wait?state=&timeout=&version=&from_event_id=` | `state` ∈ `started, stopped, suspended, destroyed, failed, archived, settled` (repeatable or comma list; `settled` = any of started, stopped, suspended, failed, destroyed, archived; default `started`); `timeout` seconds, default 60 | blocks up to 60 s; `200 {ok, state, version, event_id}` [F-spec]. The older reference page says the version (`instance_id`) is required when waiting for `stopped`, and timeout is a whole number 1–60 [F-mres] |
| Delete machine | `DELETE …/{id}?force=` | | only `stopped, suspended, failed, pending, archived` without `force` (else `412`); `409` if someone else holds a lease; deleting `destroying/destroyed` is a no-op [F-spec] |
| Leases | `POST`, `GET`, `DELETE …/{id}/lease` | `POST {ttl (s, default 60), description}` (or `?ttl=`); header `fly-machine-lease-nonce` refreshes an existing lease; `DELETE` requires the nonce header | `201 {status, data {nonce, expires_at (unix s), owner (email), description, version}}`; `409` held by someone else, `403` nonce mismatch, `404` no lease [F-spec] |
| Events | `GET …/{id}/events?limit=` | default 20, max 50 | `MachineEvent[]` (1.6) [F-spec] |
| Metadata | `GET`/`PATCH …/{id}/metadata`; `GET`/`POST`/`DELETE …/{id}/metadata/{key}` | string map | metadata changes do not create a new Machine version [F-runtime] |
| Exec | `POST …/{id}/exec` | `{command[], stdin?, timeout (s, default 10, max 600), container?}` | `{stdout, stderr, exit_code, exit_signal}`; `412` if not running [F-spec] |
| Processes | `GET …/{id}/ps?sort_by=&order=` | | `ProcessStat[]` [F-spec] |
| Memory (hot) | `GET`/`PUT …/{id}/memory`, `POST …/memory/reclaim` | `PUT {limit_mb}` ≥128, ≤ `guest.max_memory_mb` (else `memory_mb`) | started Firecracker machines only; the limit "lasts until the Machine stops or is updated"; `409` while leased, `429` host short of memory [F-spec] |
| App secrets | `GET /v1/apps/{app}/secrets?min_version=&show_secrets=`; `POST /v1/apps/{app}/secrets`; `GET`/`POST`/`DELETE /v1/apps/{app}/secrets/{name}`; `POST …/secrets/{name}/create` | bulk `{values: {NAME: "value" or null}}`; single `{value}` | returns the app's secrets `version` (1.7) [F-spec] |
| Volumes | `GET`/`POST /v1/apps/{app}/volumes`; `GET`/`PUT`/`DELETE …/volumes/{id}`; `PUT …/{id}/extend {size_gb}`; `GET`/`POST …/{id}/snapshots` | `CreateVolumeRequest` (1.8) | `Volume`; extend returns `needs_restart` [F-spec] |
| Regions | `GET /v1/platform/regions` | no auth (`security: []`) | `{Regions[], nearest}` (1.9) [F-spec, F-regions-api] |
| Placement check | `POST /v1/platform/placements` | `{org_slug*, compute, region, count, volume_size_bytes}` | simulates placement against capacity and limits [F-spec] |
| Deploy token | `POST /v1/apps/{app}/deploy_token` | `{expiry?}` (Go duration, e.g. `720h`; default: as long as the calling token) | `{token}` with `FlyV1 ` prefix, "derived from the token used to make this request and limited to the app, plus the organization's WireGuard and remote builder features" [F-spec] |
| Token info | `GET /v1/tokens/current` | | `{tokens[] {org_slug, organization, apps? (if app-restricted), token_id, user (hash), restricted_to_machine?}}`; tokens not scoped to an organization are left out [F-spec] |

Operations outside this API (organization listing, custom networks) still need the internal GraphQL API, which has
no stability guarantee; Fly recommends shelling out to flyctl instead [F-manage]. `GET /v1/tokens/current` returns the
org slug of an org token, so Lunafold does not need GraphQL to find it.

#### 1.3 Machine config fields the runner uses (`fly.MachineConfig`, [F-spec])

| Field | Meaning and limits |
| - | - |
| `image` | the only required field; any registry reference, e.g. `registry-1.docker.io/library/ubuntu:latest` [F-mres] |
| `guest {cpu_kind, cpus, memory_mb, max_memory_mb, kernel_args}` | `cpu_kind` `shared` or `performance` ("Performance CPUs must be enabled for the organization"); `cpus` 1, 2, 4, 6, 8, 10, 12, 14, 16, 32, 64, 128, at most 8 shared / 16 performance unless the org limit is higher; `memory_mb` multiple of 256 (shared) or 1024 (performance), 256–2048 MiB per shared CPU, 2048–8192 MiB per performance CPU; default without `guest`: shared, 1 CPU, 256 MiB. (The sizing guide says performance memory must be a multiple of 2048 [F-sizing]; fly-go uses the same per-CPU bounds, `machine_types.go:637-642`.) `gpu_kind`/`gpus` are rejected. |
| `env` | string map of plain environment variables |
| `restart {policy, max_retries}` | `no`, `always`, `on-failure` (default when unset); see §3 |
| `auto_destroy` | destroy the Machine when its main process completes; default false |
| `init {exec, entrypoint, cmd, swap_size_mb}` | `exec` replaces ENTRYPOINT+CMD; `entrypoint`/`cmd` replace either; `swap_size_mb` adds swap, and "Machines with swap cannot be suspended"; `init.tty` and `init.kernel_args` currently have no effect |
| `mounts [{volume, path, extend_threshold_percent, add_size_gb, size_gb_limit}]` | at most one volume, on the same host; "the mounted volume cannot be changed by updating the Machine" |
| `metadata` | string map; Fly itself uses keys such as `fly_platform_version`, `fly_process_group` [F-manage] |
| `stop_config {signal, timeout}` | signal default `SIGINT`; timeout default `5s`, at most 5 minutes (1 minute for spot) |
| `services` | omit: a Machine without services is not managed by Fly Proxy at all (no autostop/autostart, no inbound) [F-manage]; Machines are closed to the internet by default [F-mres] |
| `files [{guest_path, raw_value \| secret_name, mode}]` | writes a file at boot; `secret_name` must hold base64 content [F-spec, F-secrets] |
| `rootfs {persist, size_gb}` | **Beta, "may be removed"**: `persist` `never` (default, reset on every start), `restart` (kept across stops/restarts, reset on update), `always`; `size_gb` ≤ 50 |
| `cache_disk {path, size_mb}` | "semi-durable" cache disk, 16–51200 MiB, may start empty at any time; price not documented |
| also | `checks`, `dns`, `processes`, `containers`, `schedule` (hourly/daily/weekly/monthly), `statics`, `standbys`, `metrics`, `spot` |

Example create body for Lunafold (values illustrative; field names verified against [F-spec]):

```json
{
  "name": "lunafold-runner",
  "region": "iad",
  "skip_launch": true,
  "config": {
    "image": "ghcr.io/hazemdawahi/lunafold-machine:0.1.0",
    "guest": { "cpu_kind": "shared", "cpus": 2, "memory_mb": 4096 },
    "env": { "LUNAFOLD_ROUTER_URL": "https://<router>", "LUNAFOLD_IDLE_EXIT": "600", "LUNAFOLD_PATH_MODE": "mirror" },
    "restart": { "policy": "on-failure", "max_retries": 3 },
    "stop_config": { "signal": "SIGTERM", "timeout": "30s" },
    "auto_destroy": false,
    "metadata": { "lunafold_role": "runner" }
  }
}
```

#### 1.4 Lifecycle: states, start, stop, suspend, wait, update and resize, delete

- States. Persistent: `created`, `started`, `stopped`, `suspended`, `archived`, `failed`. Transient: `creating`,
  `starting`, `stopping`, `restarting`, `suspending`, `destroying`, `launch_failed`, `updating`, `replacing`. Terminal:
  `destroyed`, `replaced` (old versions only), `migrated` [F-states]. The API's `Machine.state` list also has
  `replaced`, `migrating`, `pending` [F-spec]. "Stuck" guidance: `starting/stopping/restarting/destroying` > 5 min,
  `updating` > 10 min [F-states].
- Start: stopped Machines "are completely reset to their original state" (rootfs reset unless `rootfs.persist`);
  suspended ones try to resume from the snapshot, else cold boot without a rootfs reset [F-mres].
- Stop: shuts down without destroying; stopping a suspended Machine discards its snapshot [F-mres].
- Archive: "Stopped Machines without attached volumes or a persistent root filesystem can be automatically archived
  after exceeding the archive threshold … the next start rebuilds the Machine, possibly on another host with a new
  private IP" [F-states]. The threshold is not documented.
- Suspend requirements: memory ≤ 2 GB ("For larger memory sizes, suspend is discouraged"), no swap, no schedule, updated
  since 2024-06-20 20:00 UTC. The snapshot is not guaranteed (discarded on deploy/update, host migration, loss,
  maintenance, or after the suspension threshold); suspend does not reset rootfs; the clock can lag until NTP syncs;
  some logs may be lost; TCP connections may break; "design for both resume and cold start paths" [F-suspend].
  Suspended Machines that exceed the suspension threshold are stopped automatically [F-states]. A Machine may suspend
  itself without a token through a Unix socket: `curl --unix-socket /.fly/api -X POST
  http://flaps/v1/apps/$FLY_APP_NAME/machines/$FLY_MACHINE_ID/suspend` [F-suspend] (only suspend is documented for the
  socket).
- Wait: see the table in 1.2. `from_event_id` lets a caller wait for a *later* state change [F-spec].
- Update and resize: "You need to specify the entire Machine config … we don't support partial updates": GET the
  Machine, modify `config`, POST `{config}`; "Always start from a fresh GET" [F-mres, F-manage]. "If the Machine is running
  and the request is successful, it will reboot; if the Machine isn't running, and you don't want it to start up, set
  `skip_launch`" [F-mres]; "Updating a Machine's config triggers a stop/start cycle. It's not a hot reload" [F-manage].
  Each update creates a new version (`FLY_MACHINE_VERSION` changes) [F-runtime]. Resizing = updating `guest`; "Updating
  a machine replaces the VM with a new one, but machine ID stays the same" [F-sizing]. Region and name never change
  [F-spec]. Memory only can be raised or lowered without a restart via `PUT …/memory` up to `guest.max_memory_mb`
  (1.2).
- Delete: see 1.2. A Machine with `restart.policy: always` never reaches `stopped` on its own [F-restart].

#### 1.5 Leases (nonce)

A lease is an exclusive lock on modifying a Machine. `POST …/lease` returns `data.nonce`; send it as header
`fly-machine-lease-nonce` on every later call to that Machine while the lease is held; refresh by POSTing again with
the nonce header; release with `DELETE …/lease` + nonce. While another client holds a lease, mutating calls fail
(`409` on delete; update requires the nonce) [F-spec, F-mres]. Create Machine with `lease_ttl` returns `nonce` in the
Machine object [F-spec]. The memory endpoints return `409` while any lease is held, even with the nonce [F-spec].

#### 1.6 Events and logs

- Events: `GET …/{id}/events?limit=` (default 20, max 50); each `MachineEvent {id (ULID), type, status, source,
  request, timestamp (Unix ms)}`; `type` such as `launch, start, stop, exit, restart, update, suspension,
  cancel_suspension, migration, metadata_update, archive, destroy`; `source` `user` (API), `flyd` (host manager, e.g.
  exits/restarts) or `proxy` [F-spec]. For `exit` events `request.exit_event = {exit_code, guest_exit_code,
  guest_signal, oom_killed, requested_stop, restarting, signal, exited_at}` and `request.restart_count` (fly-go
  `machine_types.go:308-379`).
- Logs: there is no logs endpoint in the Machines API. `fly logs` uses `GET /api/v1/apps/{app}/logs` with
  `Authorization: <token>`, query `region`, `instance` (Machine ID), `next_token` (nanosecond Unix timestamp; paging
  cursor); response JSON:API `{data[], meta.next_token}`; default the most recent 100 lines from the last 24 h;
  history ≈ 7 days; "isn't officially supported for external use, but it's mostly stable: flyctl depends on it"
  [F-logs]. The host is flyctl's API base `https://api.fly.io` (flyctl `internal/config/config.go:57`; fly-go
  `resource_logs.go:31`). Alternatives: NATS subjects `logs.<app>.<region>.<instance>` (experimental, no history) or the
  Fly Log Shipper [F-logs]. Logs are the main process's stdout/stderr, captured by Fly's injected init [F-logov].

#### 1.7 App secrets

- Yes, the Machines API has secrets endpoints today (table in 1.2). Bulk update: `POST /v1/apps/{app}/secrets
  {"values": {"NAME": "value", "OLD": null}}` (null deletes; names: letters, digits, underscores; unlisted secrets
  untouched) → `{secrets[] (name, digest, value), version}` [F-spec `AppSecretsUpdateRequest`, `AppSecretsUpdateResp`].
  `POST …/secrets/{name}/create` creates only if absent (`409` otherwise). Reading values (`show_secrets=true`) is only
  allowed from a Machine of the app; otherwise `403` [F-spec].
- Delivery: secrets sit in an encrypted vault; the API servers can only encrypt; when a Machine launches, the host gets
  a temporary token, decrypts the app's secrets and injects them as **environment variables at boot** [F-secrets].
  `files[].secret_name` can write a (base64) secret to a file instead [F-secrets, F-spec].
- When changes apply: "Running Machines don't pick up the change on their own: create or update Machines with
  `min_secrets_version` set to the returned `version` for them to see it" [F-spec, on every secrets write]. The
  secrets guide says a staged secret "will be available only on Machines that are started or updated after" it was set
  [F-secrets]; only create/update with `min_secrets_version` is documented as a guarantee. `fly secrets set` updates
  only Machines that Fly Launch manages, "not ones made with `fly machine run`"; running ones restart, stopped ones stay
  stopped [F-secrets-set]. Machines created from scratch through the API are "detached" from `fly deploy`/`fly scale`
  unless they carry `fly_platform_version` and `fly_process_group` metadata [F-manage]. flyctl's own deploy, scale and
  image-update paths pass `MinSecretsVersion` (flyctl `internal/command/deploy/machines_launchinput.go:36,95,236`).

#### 1.8 Volumes

- Create: `POST /v1/apps/{app}/volumes {name* (≤30 lowercase letters, digits, underscores), size_gb* (1 … org max,
  500 by default), region, encrypted (default true), fstype (ext4|raw), compute (guest hints for placement),
  snapshot_retention (1–60 days, default 5), auto_backup_enabled (default true), require_unique_zone, snapshot_id,
  source_volume_id}` [F-spec].
- Attach: only through `config.mounts` when the Machine is created; one volume per Machine and one Machine per volume;
  the volume is a slice of an NVMe drive on that host ("not network storage"); the Machine is placed on the volume's
  host; the mount cannot be changed by an update; no replication; daily snapshots kept 5 days by default [F-vol,
  F-spec]. Volumes can be extended, never shrunk; max size 500 GB [F-vol].
- Price: $0.15/GB-month of provisioned capacity, billed while detached or attached to a stopped Machine; snapshots
  $0.08/GB-month after the first 10 GB free each month [F-rpricing, F-pricing]. Free plan: volumes up to 5 GB [F-free].
- I/O limits apply to volumes **and** the rootfs, by Machine size: shared-cpu-1x/2x 4000 IOPS 16 MiB/s; shared-cpu-4x/8x
  8000 IOPS 32 MiB/s; performance-1x 12000/48 MiB/s; performance-2x/4x 16000/64 MiB/s; performance-8x/16x 32000/128 MiB/s
  [F-vol].

#### 1.9 Regions

`GET /v1/platform/regions` (no token) returned 17 regions today: `ams arn cdg dfw ewr fra gru iad jnb lax lhr nrt ord
sin sjc syd yyz`, each with `code, name, deprecated, geo_region, latitude, longitude, gateway_available,
requires_paid_plan, mpg_available`, plus `nearest` [F-regions-api]. **11 of 17 are flagged `deprecated: true`**: `ams,
arn, cdg, dfw, ewr, gru, jnb, lax, ord, syd, yyz`; not deprecated: `fra, iad, lhr, nrt, sin, sjc`. The spec defines
`deprecated` as "Avoid creating new resources in it" [F-spec `main.regionRow`]. The regions doc page still lists all 17
without that flag [F-regions]. No region requires a paid plan today. `nearest` can itself be a deprecated region
(observed today). Create Machine also accepts comma lists and region groups (`any, us, na, sa, eu, apac, africa,
asia_pacific, europe, north_america, south_america`) [F-spec].

#### 1.10 Images: public GHCR vs registry.fly.io, architecture, size

- Public images pull directly by reference; Fly's own docs run `fly machine run ghcr.io/livebook-dev/livebook:0.11.4`
  [F-run]. The Machines API spec has **no field for registry credentials** on Machines (checked every schema property
  for registry/auth/pull/credential) [F-spec]; private images are served through Fly's registry: each app has
  `registry.fly.io/<app>`, access is scoped per organization (any app in the org can use another app's image), push
  after `fly auth docker` [F-registry], which runs `docker login --username=x --password-stdin registry.fly.io` with the
  token (flyctl `internal/command/auth/docker.go`, `runDocker`). Registry storage and pulls are free today; images not
  used by any existing Machine may be deleted [F-builders].
- Architecture: Machines are x86_64 (the docs' `uname -a` shows `x86_64` [F-overview]); Fly builders "run on Linux
  x86_64" [F-builders]; flyctl builds `linux/amd64` (flyctl `internal/build/imgsrc/dockerfile_builder.go:387`). No arm64
  Machine option exists in `MachineGuest`. The image must contain `linux/amd64`.
- Size: "Machines have an 8GB rootfs limit"; "Uncompressed images on standard Machines are limited to 8 GB"
  [F-trouble]; `config.rootfs.size_gb` (beta) allows up to 50 [F-spec].
- GHCR side: "When you first publish a package, the default visibility is private"; public Container-registry packages
  "allow anonymous access and can be pulled without authentication" [GH-reg, GH-vis]. A package linked to a repository
  inherits its access permissions **but not its visibility**; link it with the label
  `org.opencontainers.image.source` [GH-vis, GH-reg].

### 2. Tokens

| Token | With flyctl | Without flyctl | Scope | Create apps | Start/stop/update Machines | Set secrets |
| - | - | - | - | - | - | - |
| Org-scoped ("Org deploy token") | `fly tokens create org [-o <slug>] [--name] [--expiry]` (uses the saved `fly auth login` session or `-t <token>`) [F-tok-org] | dashboard: pick the organization → **Tokens** → create [F-tokens] | one organization "and all of its apps and resources" [F-tok-org] | yes: org management; Fly's review-apps guide uses `fly tokens org` so CI can "deploy and manage new review apps" [F-review] | yes | yes |
| App-scoped deploy token | `fly tokens create deploy -a <app>` (alias `fly tokens deploy`) [F-tok-deploy] | dashboard: app → **Tokens** [F-tokens]; or `POST /v1/apps/{app}/deploy_token` with a broader token [F-spec] | one existing app "and its resources", plus the org's WireGuard and remote-builder features [F-tokens, F-spec] | no (scope is a single existing app; not live-tested) | yes ("manage and deploy one app") [F-tok-deploy]; Fly calls it "the safest option for API access" [F-manage] | within its documented scope ("one app and its resources"); not live-tested |
| Read-only org | `fly tokens create readonly` [F-tokens] | not documented | read one org | no | no | no |
| ssh / machine-exec | `fly tokens create ssh` / `machine-exec` | | SSH or exec on one app | no | no | no |
| User auth token | `fly auth token` | — | everything the user can do; "very short-lived", created at each `fly auth login`; Fly says use deploy or org tokens instead [F-tokens] | | | |

- Format: printed as `FlyV1 fm2_...`; "The `FlyV1` prefix and the space after it are part of the token" [F-tokens,
  F-tok-org]. Default expiry 20 years (`175200h0m0s`) unless `--expiry` [F-tok-create, F-tokens]. Tokens can be listed
  and revoked with `fly tokens list [--scope org]` / `fly tokens revoke <id>` or in the dashboard [F-tokens]. Tokens can
  be narrowed offline with `fly tokens attenuate` (macaroon caveats) [F-tok-attenuate].
- flyctl creates both kinds through the GraphQL mutation `createLimitedAccessToken` with profile `deploy_organization`
  (org) or `deploy` (app) (flyctl `internal/command/tokens/create.go:323-354, 548-569`; `gql/genqclient.graphql:205-211`).
- Org roles: Members can create/destroy apps and manage secrets, volumes and Machines; only Admins handle billing and
  members [F-roles].

### 3. Scale to zero for a Machine with no services

- With no `services`, Fly Proxy "doesn't manage it at all. It won't auto-stop or auto-start — it just runs until you
  stop it via the API, or it exits on its own. Its lifecycle is governed entirely by its restart policy" [F-manage].
- Restart policies (per Machine): `no` — never restart when the main process exits, clean or crash; `always` — always
  restart, "never let it enter a stopped state, even when the main process exits cleanly" (default for `fly m run`);
  `on-failure` (`on-fail` in flyctl) — restart only on a non-zero exit, up to `max_retries` (default 10) within a
  5-minute window, then let it stop; default when no policy is set and for scheduled Machines [F-restart, F-spec].
- So with `on-failure` (or `no`), **main process exits 0 → the Machine goes to `stopped`** and costs only rootfs
  storage; a crash (non-zero, including OOM) is restarted up to `max_retries` times. The `exit` event records
  `exit_code`/`oom_killed` (1.6).
- Billing: running Machines are billed per second; "Stopped or suspended Machine: $0.15/GB/month of rootfs" (only the
  rootfs, sized from the OCI image) [F-rpricing]; "Suspended machines cost the same as stopped machines: storage only"
  [F-suspend]. A suspended Machine still reserves host capacity [F-suspend].
- Start latency: resume from suspend "a few hundred ms"; cold start "~2+ seconds for common apps" [F-suspend]. Not
  documented: time to pull a ~2 GB image on a new host (after archiving or migration) and the archive threshold.
- Free plan without a card: "Fly.io stops each Machine after 5 minutes of continuous runtime, even if it's busy" [F-free].

### 4. Sizes and prices today (USD, Ashburn `iad` / Secaucus `ewr` base prices; month = 30 days)

Preset prices from [F-pricing]; "Every preset takes more RAM at $6.00 per GB per month, up to 128GB" (= $0.008333 per
GB-hour) [F-pricing]. Memory limits per CPU from [F-spec]/fly-go.

| Preset (base RAM) | CPU / RAM range | Per hour | Per month |
| - | - | - | - |
| shared-cpu-1x · 256MB | 1 shared; 256–2048 MB | $0.0030 | $2.19 |
| shared-cpu-2x · 512MB | 2 shared; 512–4096 MB | $0.0061 | $4.39 |
| shared-cpu-4x · 1GB | 4 shared; 1024–8192 MB | $0.0122 | $8.78 |
| shared-cpu-6x · 1.5GB | | $0.0183 | $13.16 |
| shared-cpu-8x · 2GB | 8 shared; 2048–16384 MB | $0.0244 | $17.55 |
| performance-1x · 2GB | 1 dedicated; 2048–8192 MB | $0.0458 | $33.00 |
| performance-2x · 4GB | 2; 4096–16384 MB | $0.0917 | $66.00 |
| performance-4x · 8GB | 4; 8192–32768 MB | $0.1833 | $132.01 |
| performance-6x · 12GB | | $0.2750 | $198.01 |
| performance-8x · 16GB | 8; 16384–65536 MB | $0.3667 | $264.01 |
| performance-10x/12x/14x/16x | 20/24/28/32 GB base | $0.4584 / $0.5500 / $0.6417 / $0.7334 | $330.01 / $396.02 / $462.02 / $528.02 |

Sizes relevant to Lunafold (computed from the table: preset + extra RAM × $6/GB-month; the docs confirm the 2 GB
shared-cpu-2x figure [F-rpricing]):

| Size | Per hour | Per month (always on) |
| - | - | - |
| shared-cpu-2x · 2 GB (DESIGN "small") | $0.0186 | $13.39 |
| shared-cpu-2x · 4 GB | $0.0353 | $25.39 |
| shared-cpu-4x · 4 GB | $0.0372 | $26.78 |
| performance-2x · 4 GB (DESIGN "medium") | $0.0917 | $66.00 |
| performance-4x · 8 GB (DESIGN "large") | $0.1833 | $132.01 |

- Region multipliers apply to CPU and RAM only: `ewr`/`iad` 1.000, `ams`/`arn` 1.038, `yyz` 1.115, `cdg`/`lhr` 1.135,
  `fra` 1.154, `sjc` 1.192, `lax` 1.200, `dfw`/`ord` 1.250, `sin`/`syd` 1.269, `jnb` 1.303, `nrt` 1.308, `gru` 1.615
  [F-pricing].
- Storage and network: stopped/suspended rootfs $0.15/GB-month; volumes $0.15/GB-month (provisioned); snapshots
  $0.08/GB-month (first 10 GB free); outbound data to the internet $0.02/GB (North America, Europe), $0.04/GB (Asia
  Pacific, Oceania, South America), $0.12/GB (Africa, India); inbound free; private-network traffic between regions
  $0.006/$0.015/$0.050 per GB by the same groups; dedicated IPv4 $2/month (not needed) [F-rpricing, F-pricing].
- CPU classes: a `shared` vCPU gets a 5 ms per 80 ms quota (6.25%) with a burst balance (initial 5 s, max 500 s);
  quotas are shared across the Machine's vCPUs (shared-cpu-2x = 10 ms per 80 ms); `performance` vCPUs get 100% [F-cpu].
- Plans: Free (personal org): $5 of usage per month with a card; up to 3 Machines, **no performance Machines**, volumes
  ≤ 5 GB; without a card a one-time $1 credit for 7 days and the 5-minute runtime cap. Developer: no fee, pay per use, up
  to 100 Machines. Team: $250/month incl. $150 usage [F-free, F-pricing].

### 5. The cloud-machine image

#### 5.1 How Anthropic runs Claude Code in containers

- Reference container (`anthropics/claude-code` `.devcontainer/`, commit ffdfe9fa): `FROM node:20` (`Dockerfile:1`);
  apt tools incl. git, gh, jq, iptables/ipset for a firewall (`:9-28`); `USER node` (`:58`);
  `NPM_CONFIG_PREFIX=/usr/local/share/npm-global` (`:61-62`); Claude installed with
  `npm install -g @anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}` as the non-root user (`:82`); a sudoers entry lets
  `node` run only `init-firewall.sh` (`:85-91`). `devcontainer.json`: `runArgs --cap-add=NET_ADMIN --cap-add=NET_RAW`
  (`:12-15`), `remoteUser: node` (`:43`), `containerEnv` `NODE_OPTIONS=--max-old-space-size=4096`,
  `CLAUDE_CONFIG_DIR=/home/node/.claude` (`:48-52`), firewall in `postStartCommand` (`:55`) [C-repo]. Docs call it "a
  working example rather than a maintained base image"; the Dev Container Feature
  `ghcr.io/anthropics/devcontainer-features/claude-code:1.0` installs the latest Claude Code (and Node if missing)
  [C-dev].
- Version pinning: "To pin a specific Claude Code version for reproducible builds, install it from your Dockerfile with
  `npm install -g @anthropic-ai/claude-code@X.Y.Z` … and set `DISABLE_AUTOUPDATER` to `1`" [C-dev]. `DISABLE_UPDATES=1`
  also blocks `claude update`/`claude install` ("Use when distributing Claude Code through your own channels") [C-env].
- npm vs native: the npm package "installs the same native binary as the standalone installer", through a per-platform
  optional dependency and a postinstall link; "The installed `claude` binary does not itself invoke Node"; optional
  dependencies must be allowed; don't install with `sudo` [C-setup]. In 2.1.351 `package.json:8` is `"postinstall":
  "node install.cjs"`, `optionalDependencies` list `linux-x64`, `linux-arm64` and `-musl` variants (`:23-32`); the
  placeholder `bin/claude.exe` prints "npm 12 and later skip install scripts by default" and the fix `npm i -g
  @anthropic-ai/claude-code --allow-scripts=@anthropic-ai/claude-code` (`bin/claude.exe:4-8`) [C-npm]. Node bundles
  npm 10.9.9 (22.24.0), 11.21.3 (24.24.0, 26.15.0); npm `latest` is 12.2.3 [N-index, npm-meta]. Native binary sizes
  (unpacked): `@anthropic-ai/claude-code-linux-x64@2.1.351` 316,925,258 B, `-linux-arm64` 339,929,322 B
  [npm-meta]. dist-tags: `latest` 2.1.351, `stable` 2.1.345 [npm-meta].
- Other install routes: native installer `curl -fsSL https://claude.ai/install.sh | bash [-s stable|<version>]`
  (launcher `~/.local/bin/claude` → `~/.local/share/claude/versions/`, auto-updates); signed apt repo
  `deb [signed-by=/etc/apt/keyrings/claude-code.asc] https://downloads.claude.ai/claude-code/apt/stable stable main`
  (key fingerprint `31DDDE24DDFAB679F42D7BD2BAA929FF1A7ECACE`; `stable` ≈ one week behind; no self-update) [C-setup].
- Requirements: Debian 10+, x64 or ARM64, **4 GB+ RAM** [C-setup].
- Non-root and bypass: "The CLI rejects this flag [`--dangerously-skip-permissions`] when launched as root, so confirm
  `remoteUser` is set to a non-root account"; with bypass, a container still cannot stop a malicious project from
  exfiltrating anything inside it, "including the Claude Code credentials stored in `~/.claude`" [C-dev]. Managed
  setting `permissions.disableBypassPermissionsMode: "disable"` forbids it [C-dev]. The ACP adapter (0.118.1) clamps
  `bypassPermissions` to `default` when running as root unless `IS_SANDBOX` is set (`dist/permissions/modes.js:1-3`)
  [C-acp]; `IS_SANDBOX` is not on the Claude Code env-var page [C-env].
- ACP adapter facts that change the image: `@agentclientprotocol/claude-agent-acp@0.118.1` needs Node ≥ 22
  (`package.json:68`) and pins `@anthropic-ai/claude-agent-sdk` 0.3.347 (`:72`) [C-acp], whose optional dependencies
  carry their own native Claude binary (linux-x64 313,025,869 B unpacked) [C-sdk, npm-meta]. The adapter spawns
  `CLAUDE_CODE_EXECUTABLE` if set, else the SDK's platform package (`dist/claude-cli.js:17-31`); a CLI named there must be
  ≥ 2.1.327 (`:63-68`, `:113-124`); the error text for a missing binary suggests "Reinstall … without --omit=optional, or
  set CLAUDE_CODE_EXECUTABLE" (`:165-166`) [C-acp].
- Noticed in passing (for the Claude state research): `CLAUDE_CODE_PROJECT_DIR_NAME`, "Set together with
  `CLAUDE_CONFIG_DIR` to choose the `projects/` directory name … in place of one derived from the working directory
  path" [C-env].

#### 5.2 Debian package data

Release status: Debian 13 **trixie** is stable (13.0 on 2025-08-09, 13.8 on 2026-11-21; EOL 2028-08-09, LTS to
2030-06-30). Debian 12 **bookworm** is oldstable, regular support ended **2026-07-11**, "under LTS support" to
2028-06-30 [D-rel]. Package indexes used: bookworm main (Release dated 2026-07-11) + bookworm-updates + bookworm-security
(2026-12-17), trixie main (2026-11-21) + trixie-updates + trixie-security (2026-12-17), amd64; every `Packages.xz`
matched the SHA256 in its fresh `Release` file [D-idx]. Base sets: the official `bookworm/slim` (88 packages) and
`trixie/slim` (78) rootfs manifests [D-slim].

Headless LibreOffice in Debian is the `-nogui` family (no package is named `headless`): `libreoffice-core-nogui`,
`libreoffice-calc-nogui`, `-writer-nogui`, `-impress-nogui`, `-draw-nogui`, `-math-nogui`, `-base-nogui`,
`-report-builder-bin-nogui`, metapackage `libreoffice-nogui`; `libreoffice-core-nogui` conflicts with
`libreoffice-core` [D-idx].

Single packages (Installed-Size / .deb size):

| Package | bookworm | trixie |
| - | - | - |
| libreoffice-calc-nogui | 4:7.4.7-1+deb12u14, 24,251 KiB / 7.08 MB | 4:26.8.3.1-0+deb13u1 (trixie-security), 28,170 KiB / 8.34 MB |
| libreoffice-core-nogui | 105,524 KiB / 28.8 MB | 116,497 KiB / 30.6 MB |
| libreoffice-calc (GUI) | 30,637 KiB / 7.41 MB | 29,206 KiB / 8.58 MB |
| poppler-utils | 22.12.0-2+deb12u3, 716 KiB | 25.03.0-5+deb13u4, 723 KiB |
| qpdf | 11.3.0-1+deb12u1, 314 KiB | 12.2.0-1, 341 KiB |
| tini | 0.19.0-1+b3, 731 KiB | 0.19.0-3+b8, 765 KiB |
| python3 | 3.11.2 | 3.13.5 |

What each set adds on top of the slim image with `--no-install-recommends` (dependency closure computed from the
indexes: first alternative, Recommends excluded, sizes summed; an estimate of what apt does, rows are not additive):

| Set | bookworm-slim: pkgs, installed, download | trixie-slim: pkgs, installed, download |
| - | - | - |
| libreoffice-calc-nogui | 134, 364.8 MiB, 120.9 MiB | 153, 390.3 MiB, 119.8 MiB |
| libreoffice-calc (GUI) | 155, 418.3 MiB, 132.2 MiB | 173, 441.7 MiB, 131.4 MiB |
| calc + writer nogui | 140, 394.8 MiB, 129.7 MiB | 159, 422.8 MiB, 129.6 MiB |
| calc + writer + impress nogui | 154, 412.2 MiB, 134.8 MiB | 175, 448.4 MiB, 134.9 MiB |
| libreoffice-nogui (everything headless) | 172, 448.4 MiB, 143.8 MiB | 192, 485.4 MiB, 144.7 MiB |
| poppler-utils | 32, 27.6 MiB, 10.8 MiB | 74, 55.7 MiB, 19.8 MiB |
| qpdf | 3, 3.8 MiB, 1.1 MiB | 9, 12.2 MiB, 3.7 MiB |
| tini | 1, 0.7 MiB, 0.3 MiB | 1, 0.7 MiB, 0.3 MiB |
| pandoc (docx skill) | 4, 165.9 MiB, 20.9 MiB (2.17.1.1) | 6, 190.8 MiB, 25.8 MiB (3.1.11.1) |
| tesseract-ocr (optional OCR) | 62, 96.1 MiB, 31.5 MiB | 71, 100.6 MiB, 31.6 MiB |
| python3 + venv + pip | 34, 48.7 MiB, 15.5 MiB | 23, 39.2 MiB, 11.9 MiB |
| git ripgrep jq curl openssh-client zip unzip ca-certificates procps less | 43, 123.7 MiB, 26.2 MiB | 52, 134.8 MiB, 29.6 MiB |
| all of the above except pandoc/tesseract + fonts-liberation2 + fonts-dejavu-core | 205, 567.9 MiB, 169.9 MiB | 219, 608.5 MiB, 170.9 MiB |

Largest contributors (trixie): libreoffice-core-nogui 113 MiB, git 48 MiB, libreoffice-common 46 MiB, libicu76 36 MiB,
libreoffice-writer-nogui 30 MiB, libperl5.40 28 MiB. `fonts-liberation2` is only a Recommends of `libreoffice-common`
[D-idx], so `--no-install-recommends` drops it unless listed. Debian 12+ marks the system Python "externally managed"
(PEP 668), so `pip install` needs a venv [D-pep668].

#### 5.3 What Anthropic's document skills expect (anthropics/skills @ c82f95bc)

- xlsx: "`openpyxl`, `pandas`, and `markitdown` are preinstalled" (`skills/xlsx/SKILL.md:16`, `:102-104`); LibreOffice
  `soffice` for formula recalculation (`scripts/recalc.py`).
- pdf: `pypdf` (`SKILL.md:16`), `pdfplumber` (`:83`), `reportlab` (`:125`), `pypdfium2` (`REFERENCE.md:12`), `pandas`;
  CLI `pdftotext`/`pdftoppm` (poppler-utils) and `qpdf`; optional OCR "Requires: pip install pytesseract pdf2image"
  (`SKILL.md:235`, plus the `tesseract-ocr` binary).
- docx: "`docx` (npm, preinstalled …) · `pandoc` · LibreOffice (`soffice`) · `pdftoppm` (Poppler)"
  (`skills/docx/SKILL.md:90-92`). No `python-docx` mention.
- pptx: "`pptxgenjs` (npm, preinstalled …) · `python-pptx`, `Pillow`, `defusedxml`, `lxml` (pip …) · LibreOffice ·
  `pdftoppm`" (`skills/pptx/SKILL.md:269-271`); icons via `react-icons` + `sharp` (`:53`).
- The shared `scripts/office/soffice.py` sets `SAL_USE_VCLPLUGIN=svp` (`:34`) and only builds an `LD_PRELOAD` socket shim
  (needs a C compiler) when AF_UNIX sockets are blocked (`:1-4`, `:38`, `:137-146`) [skills].
- Latest PyPI versions today [PyPI]: openpyxl 3.1.5, pandas 3.1.2 (Python ≥ 3.11), numpy 2.5.5 (**≥ 3.12**, so not on
  bookworm's 3.11), markitdown 0.1.10 (3.10–3.14), pypdf 7.4.0, pdfplumber 0.11.11, reportlab 5.1.3, pypdfium2 5.15.2,
  python-pptx 1.0.2, pillow 13.0.0 (≥ 3.11), defusedxml 0.7.1, lxml 6.2.1, xlsxwriter 3.3.6, python-docx 1.2.0,
  pytesseract 0.3.13, pdf2image 1.17.1.

#### 5.4 tini vs `docker --init`

- `docker run --init` runs Docker's `docker-init` as PID 1, "backed by tini" [K-run:1044-1053]; Compose `init: true`
  does the same ("The init binary that is used is platform specific") [K-compose container-spec.md:671-684]. tini's README
  says tini is included in Docker ≥ 1.13 via `--init` [tini].
- On Fly there is no Docker: Fly injects its own init that runs ENTRYPOINT + CMD and captures output [F-logov], so an
  image's tini is not PID 1 there. tini then needs `-s` (or `TINI_SUBREAPER`) to reap zombies; `-g` (or
  `TINI_KILL_PROCESS_GROUP`) forwards signals to the child's whole process group; it warns if neither PID 1 nor a
  subreaper [tini]. tini's latest release is v0.19.0 (2020-04-19) [tini-rel]; Debian ships it as `tini` (5.2).

### 6. Own Linux machine with Docker

- `docker run`: `--restart` policies `no` (default), `on-failure[:max-retries]`, `always`, `unless-stopped` ("Similar to
  `always`, except that when the container is stopped (manually or otherwise), it isn't restarted even after Docker
  daemon restarts"); restart delay doubles from 100 ms to a 1-minute cap and resets after 10 s of uptime [K-run:1150-1200];
  a policy only takes effect after the container ran ≥ 10 s [K-restart]. `--env-file` lines are `VAR=value`, bare `VAR`
  (copied from the caller's environment), `#` comments [K-run:608-660]. Named volume: `-v lunafold-data:/data`.
  Example:
  `docker run -d --name lunafold-machine --restart unless-stopped --env-file ~/.lunafold/machine.env -v lunafold-data:/data --stop-timeout 30 ghcr.io/hazemdawahi/lunafold-machine:<version>`
- Compose equivalent: `restart: unless-stopped` [K-compose 05-services.md:233-250], `env_file: ./machine.env` (relative
  to the compose file; list form allowed) [K-compose container-spec.md:436-462], `volumes: [lunafold-data:/data]` plus a
  top-level `volumes: {lunafold-data: {}}` [container-spec.md:1447-1475], `stop_grace_period: 30s` (default 10 s)
  [:1324-1337], `pull_policy` (`missing` default; `always`, `daily`, `every_<duration>` …) [:1186-1207].
- Multi-arch: `docker buildx build --platform linux/amd64,linux/arm64 .` needs the containerd image store (Docker
  Desktop default) or a `docker-container` builder (`--push` to a registry); QEMU emulators are bundled with BuildKit
  and Docker Desktop; emulated builds are slower [K-buildx:60-104, :112-133]. Base tags exist for both arches today:
  `node:24-trixie-slim`, `node:26-trixie-slim`, `node:22-trixie-slim`, `golang:1.27.5-trixie`, `debian:trixie-slim`
  [Hub]. Current action releases: docker/build-push-action v7.4.0, setup-buildx-action v4.4.1, setup-qemu-action
  v4.4.0, login-action v4.8.0, metadata-action v6.2.0 [GH-act].
- SSH-driven install: Docker supports remote engines over SSH via `docker context create --docker
  host=ssh://user@host …` or `DOCKER_HOST=ssh://user@host` (OpenSSH `ControlPersist` recommended) [K-ssh:20-80]. The
  plain alternative needs no local Docker: `ssh user@host 'sh -s' < install.sh`, with secrets sent on stdin into a
  `umask 077` file (never on the remote command line, where `ps` shows them).

## Implications for Lunafold (changes to docs/DESIGN.md)

1. **§10 base image: bookworm → trixie.** Bookworm's regular security support ended 2026-07-11 (LTS only) and its
   Python 3.11 cannot take numpy 2.5. Use `node:24-trixie-slim` (or `node:26-trixie-slim`) instead of "Debian
   bookworm-slim + Node 22": Node 22 reaches EOL on 2027-04-30; 24 is LTS to 2028-04-30, 26 to 2029-04-30 [N-sched].
   Keep the bundled npm 11 or pass `--allow-scripts=@anthropic-ai/claude-code` (npm 12 skips postinstall). Pin bases
   by digest.
2. **§10 package list.** Replace "LibreOffice Calc headless (VERIFY size; maybe -full)" with
   `libreoffice-calc-nogui libreoffice-writer-nogui libreoffice-impress-nogui fonts-liberation2 fonts-dejavu-core`
   (writer/impress are needed by the docx/pptx skills' `soffice` conversions; ≈ 450 MiB installed), plus `pandoc`
   (docx skill, ≈ 190 MiB), `poppler-utils qpdf tini git ripgrep jq curl ca-certificates openssh-client zip unzip
   procps less python3 python3-venv`. Python in a venv (`/opt/lunafold/venv`, on `PATH`): `openpyxl pandas markitdown
   pypdf pdfplumber reportlab pypdfium2 python-pptx pillow defusedxml lxml`, keep `xlsxwriter python-docx` from the
   brief; npm globals `docx pptxgenjs`. OCR (`tesseract-ocr pytesseract pdf2image`, ≈ 100 MiB) is COULD. Expected image:
   ≈ 0.6 GiB apt + 0.2 GiB pandoc + Python/npm + 0.3 GiB Claude binary + base ≈ 1.5–2 GB uncompressed: under Fly's
   8 GB rootfs limit; ≈ $0.25–0.30/month while stopped.
3. **§10 Claude install.** `npm install -g @anthropic-ai/claude-code@<pin>` with postinstall allowed, plus
   `DISABLE_UPDATES=1` (immutable image) and `DISABLE_AUTOUPDATER=1`. Install `@agentclientprotocol/claude-agent-acp@<pin>`
   with `--omit=optional` and set `CLAUDE_CODE_EXECUTABLE` to the installed `claude` to avoid a second ~313 MB binary;
   pin the CLI to the version paired with the adapter's SDK (≥ 2.1.327 is a hard floor). If C1's tests show skew
   problems, drop the optimization and ship both binaries.
4. **§10 user and entrypoint.** Keep non-root `luna` (uid 1000): the CLI rejects bypass as root and the adapter clamps
   it. Use `ENTRYPOINT ["/usr/bin/tini", "-s", "-g", "--", "lunafold", "runner"]`: `-s` because Fly's init is PID 1,
   `-g` so a stop signal reaches the agent processes. Do not add `docker run --init` on top. The runner must exit 0 on
   SIGTERM/SIGINT after flushing.
5. **§10 Fly provider (Machines API).** Base `https://api.machines.dev/v1`; send the stored token verbatim as
   `Authorization` (it starts with `FlyV1 `). Operations: status = `GET machine` (`state`); start = `POST start` then
   `GET wait?state=started&timeout=60`, looped until the 90 s start timeout; stop = `POST stop {"signal":"SIGTERM",
   "timeout":"30s"}`; resize = GET config, change `guest`, `POST update` with `current_version` (and
   `skip_launch: true` when stopped), only at a safe point because a running Machine reboots; destroy = `DELETE
   machine?force=true` then `DELETE app`. Config: no `services`, no IPs, `restart {policy: on-failure, max_retries: 3}`,
   `stop_config {SIGTERM, 30s}` (Fly's default 5 s is shorter than the flush budget; max 5 min), `auto_destroy: false`,
   `metadata {lunafold_role: runner, …}`, explicit `region`. Handle `insufficient_capacity` by retrying in another
   non-deprecated region. Respect 1 req/s per action (use `wait`, not tight polling). Leases: optional; take one around
   resize/update so a user's flyctl cannot race (memory endpoints refuse while leased). Diagnostics: `GET events`
   (`exit_event.exit_code`, `oom_killed`) for "machine fails to start"; logs only via the unofficial
   `https://api.fly.io/api/v1/apps/{app}/logs?instance=<id>`.
6. **§7 scale to zero is confirmed** with `on-failure`: the runner exits 0 after `LUNAFOLD_IDLE_EXIT` → `stopped`; a
   crash restarts up to 3 times. Suspend is not worth it in v1: it needs ≤ 2 GB RAM (below Claude Code's 4 GB minimum),
   snapshots are not guaranteed, and it bills the same as stop. Keep it as a COULD for a ≤ 2 GB size, with the token-less
   `/.fly/api` self-suspend.
7. **§10 sizes.** Claude Code needs 4 GB+ RAM, so "small (shared-cpu-2x, 2 GB)" is under the floor. Proposed: small =
   shared-cpu-2x · 4096 MB ($0.0353/h, $25.39 always-on) or shared-cpu-4x · 4096 MB ($0.0372/h, twice the burst-CPU
   baseline); medium = performance-2x · 4096 MB ($0.0917/h); large = performance-4x · 8192 MB ($0.1833/h). Shared vCPUs
   are throttled to 6.25% each after their burst balance, and disk throughput is 16 MiB/s on shared-cpu-2x (32 MiB/s on
   shared-cpu-4x). Performance sizes are unavailable on the Free plan: the UI must hide or explain them. Prices are for
   `iad`; show the region multiplier.
8. **§10/§12 region.** Never rely on the default placement (it follows the API server's location, and today 11 of 17
   regions are deprecated, including some `nearest` answers). Setup picks the nearest non-deprecated region from `GET
   /v1/platform/regions` by latitude/longitude, user-overridable; store it in the deployment config.
9. **§11/§12 tokens.** Setup takes an org token (from `fly tokens create org` when flyctl is logged in, else pasted from
   dashboard → organization → Tokens), checks it with `GET /v1/tokens/current` (gets `org_slug`), creates the app
   (`POST /v1/apps` with an `Idempotency-Key`), the Machine (`skip_launch: true`), the secrets, then mints an app-scoped
   token with `POST /v1/apps/{app}/deploy_token` and stores only that one as the Worker secret; the org token is never
   stored. This answers "app-scoped if possible": yes. Setup must check billing: on the Free plan without a card every
   Machine is stopped after 5 minutes.
10. **§10/§11 secrets.** `LUNAFOLD_MACHINE_TOKEN` and `CLAUDE_CODE_OAUTH_TOKEN`/`ANTHROPIC_API_KEY` are app secrets
    (env at boot). After any change: `POST /v1/apps/{app}/secrets` → `version` → `POST update` with the unchanged config,
    `min_secrets_version: version`, and `skip_launch: true` if stopped (a running Machine restarts: do it at a safe
    point). A user's own `fly secrets set` will not touch Lunafold's API-created Machine. Changing the agent credential
    from the phone would pass it through the Worker, which §11 forbids: allow it only from the laptop CLI (or record
    the exception in DECISIONS.md).
11. **§10 state cache on Fly.** The rootfs is reset at every start (`persist: never`), so every cold start re-syncs the
    space and re-runs `machine-setup.sh`. Choose one: no volume (simplest; survives host loss; Machine may be archived
    and rebuilt elsewhere after long idle), a volume for `/data` (must be chosen at create time; pins the Machine to one
    host; $0.15/GB-month; Free plan ≤ 5 GB), or `rootfs.persist: "restart"` (beta). Recommendation: v1 default without
    a volume, with an opt-in volume at setup; contracts should keep `/data` a disposable cache so a lost host only
    costs a re-sync.
12. **§10 own machine.** `--restart unless-stopped` restarts even after exit 0, so own-machine mode must set
    `LUNAFOLD_IDLE_EXIT=0` (no idle exit) or it will churn. Give `deploy/` a compose file with `restart:
    unless-stopped`, `env_file` (mode 600), named volume `lunafold-data:/data`, `stop_grace_period: 30s`, pinned image
    tag. The copy-paste one-liner must not contain secrets (shell history): use a one-time enrollment code that the
    runner exchanges for its machine token; the agent credential goes in over SSH stdin or a local prompt.
13. **§2 publishing.** Build `linux/amd64` (required by Fly) and `linux/arm64` (own machines, local E2E on the arm64
    Mac) with buildx; cross-compile the Go binary in a `--platform=$BUILDPLATFORM` stage with `GOARCH=$TARGETARCH`.
    Add `LABEL org.opencontainers.image.source=https://github.com/hazemdawahi/lunafold`, and **make the GHCR package
    public**: new packages are private, and Fly Machines cannot be given registry credentials. Fallback if it must
    stay private: setup pushes a copy to `registry.fly.io/<app>`. `deploy/` needs no `fly.toml`: the Machine is
    API-managed and stays detached from `fly deploy`.

## Open risks and unknowns

- Deploy tokens minted by `POST /v1/apps/{app}/deploy_token` are "derived from the token used to make this request";
  whether revoking that parent org token also revokes the derived token is not documented. Until tested, do not tell
  users to revoke the setup token.
- Not live-tested (no Fly account): a deploy token's right to set secrets and update Machines through the Machines API,
  and that it cannot create apps.
- Cold-start time for a ~2 GB image on a fresh host (first start, after archiving, after migration) is unmeasured; the
  archive threshold is undocumented. The 90 s start timeout must be validated in the chaos phase.
- Meaning of `deprecated` regions for existing Machines (migration, shutdown dates) is not documented; the docs page
  and the API disagree today.
- Spec vs guide conflict on performance memory steps (1024 vs 2048 MiB). The proposed sizes (4096, 8192) satisfy both.
- Waiting for `stopped`: the older guide says the version is required; the spec makes it optional. Always pass it.
- `rootfs.persist`/`size_gb` are beta and "may be removed"; `cache_disk` pricing is undocumented; billing of
  `max_memory_mb` headroom is undocumented.
- Whether a plain `start` (without `min_secrets_version`) of a stopped Machine always sees the newest secrets:
  documented as "available on Machines that are started … after", guaranteed only via create/update.
- Fly's init behaviour as a reaper is undocumented, hence `tini -s`.
- The logs HTTP API is unofficial; NATS is experimental.
- `CLAUDE_CODE_EXECUTABLE` pairing between the adapter's SDK version and a separately pinned CLI is only guarded by the
  ≥ 2.1.327 floor; behaviour across newer pairs is untested.
- `IS_SANDBOX` is undocumented for the Claude CLI; do not run as root.
- GHCR anonymous pull rate limits are not documented in the pages read.
- Package sizes are closure estimates from index data, not a built image; the real image size must be measured by C1.

## Sources

Fly.io (retrieved 2026-12-16)
- [F-spec] https://docs.fly.io/api/machines/openapi.json — OpenAPI 3.1.0, `info.version` 1.0, Last-Modified Tue, 15 Dec
  2026 16:17:36 GMT, sha256 e7f175d6c39157c0ac1083e1b69ee8152a5ee21d97e7e8618e0431831842564b (found via
  https://docs.machines.dev → https://docs.fly.io/api/machines)
- [F-work] https://docs.fly.io/machines/api/working-with-machines-api
- [F-mres] https://docs.fly.io/machines/api/machines-resource
- [F-states] https://docs.fly.io/machines/machine-states
- [F-restart] https://docs.fly.io/machines/guides-examples/machine-restart-policy
- [F-manage] https://docs.fly.io/machines/guides-examples/managing-machines-with-the-api
- [F-suspend] https://docs.fly.io/reference/suspend-resume
- [F-secrets] https://docs.fly.io/apps/secrets
- [F-secrets-set] https://docs.fly.io/flyctl/cmd/fly_secrets_set
- [F-tokens] https://docs.fly.io/security/tokens
- [F-tok-org] https://docs.fly.io/flyctl/cmd/fly_tokens_create_org
- [F-tok-deploy] https://docs.fly.io/flyctl/cmd/fly_tokens_create_deploy
- [F-tok-create] https://docs.fly.io/flyctl/cmd/fly_tokens_create
- [F-tok-attenuate] https://docs.fly.io/flyctl/cmd/fly_tokens_attenuate
- [F-roles] https://docs.fly.io/security/org-roles-permissions
- [F-review] https://docs.fly.io/blueprints/review-apps-guide#set-your-fly-api-token
- [F-pricing] https://fly.io/pricing.md (canonical https://fly.io/pricing/), sha256
  2204cc3d223d7f5b133601284e99f927100b607536ae4989350f6a4d79d6c25c
- [F-rpricing] https://docs.fly.io/about/pricing
- [F-free] https://docs.fly.io/about/free-plan
- [F-cpu] https://docs.fly.io/machines/cpu-performance
- [F-sizing] https://docs.fly.io/machines/guides-examples/machine-sizing
- [F-vol] https://docs.fly.io/volumes/overview
- [F-logs] https://docs.fly.io/monitoring/logs-api-options
- [F-logov] https://docs.fly.io/monitoring/logging-overview
- [F-registry] https://docs.fly.io/blueprints/using-the-fly-docker-registry
- [F-run] https://docs.fly.io/machines/flyctl/fly-machine-run#use-an-existing-image
- [F-trouble] https://docs.fly.io/getting-started/troubleshooting#image-size-limit;
  https://docs.fly.io/flyctl/integrating#notes-on-caching
- [F-builders] https://docs.fly.io/about/pricing#app-builders
- [F-overview] https://docs.fly.io/machines/overview
- [F-runtime] https://docs.fly.io/machines/runtime-environment
- [F-regions] https://docs.fly.io/reference/regions
- [F-regions-api] https://api.machines.dev/v1/platform/regions (live, unauthenticated, HTTP 200, 17 regions)
- [flyctl] https://github.com/superfly/flyctl @ 6f7501650dabf197fb055f698fa7014628571554 (2026-12-16): files cited inline
- [fly-go] https://github.com/superfly/fly-go @ c4501e250f9e599622e7a0cb3acb47a2f5f6c41f (2026-12-16): files cited inline

Claude Code and skills
- [C-setup] https://code.claude.com/docs/en/setup
- [C-dev] https://code.claude.com/docs/en/devcontainer
- [C-env] https://code.claude.com/docs/en/env-vars
- [C-repo] https://github.com/anthropics/claude-code @ ffdfe9fa4d4611a6faddfbbfc16d3bdfaac3bf4c, `.devcontainer/Dockerfile`,
  `.devcontainer/devcontainer.json`
- [C-npm] npm tarball `@anthropic-ai/claude-code@2.1.351` (`package.json`, `bin/claude.exe`)
- [C-acp] npm tarball `@agentclientprotocol/claude-agent-acp@0.118.1` (`package.json`, `dist/claude-cli.js`,
  `dist/permissions/modes.js`)
- [C-sdk] npm tarball `@anthropic-ai/claude-agent-sdk@0.3.347` (`package.json`)
- [npm-meta] `npm view` on 2026-12-16: dist-tags of `@anthropic-ai/claude-code`, `npm`; `dist.unpackedSize` of
  `@anthropic-ai/claude-code-linux-{x64,arm64}@2.1.351`, `@anthropic-ai/claude-agent-sdk-linux-{x64,arm64}@0.3.347`
- [skills] https://github.com/anthropics/skills @ c82f95bc9d46711013adb11f692bcd915f559ce0 (2026-12-04), `skills/{xlsx,pdf,docx,pptx}`

Debian, Node, Python, images
- [D-rel] https://www.debian.org/releases/
- [D-idx] https://deb.debian.org/debian/dists/{bookworm,bookworm-updates,trixie,trixie-updates}/Release and
  `main/binary-amd64/Packages.xz`; https://security.debian.org/debian-security/dists/{bookworm,trixie}-security/ (same files)
- [D-slim] https://github.com/debuerreotype/docker-debian-artifacts branch `dist-amd64` @ 865e49bb5782 (2026-11-23),
  `{bookworm,trixie}/slim/rootfs.manifest`
- [D-pep668] https://www.debian.org/releases/bookworm/amd64/release-notes/ch-information.en.html §5.2.2
- [N-sched] https://raw.githubusercontent.com/nodejs/Release/main/schedule.json
- [N-index] https://nodejs.org/dist/index.json
- [Hub] https://hub.docker.com/v2/repositories/library/{node,debian,golang}/tags/<tag>
- [PyPI] https://pypi.org/pypi/<name>/json for the packages listed in 5.3

Docker, tini, GitHub
- [K-run] https://github.com/docker/cli @ d5f951c1cc4a (2026-12-16), `docs/reference/commandline/container_run.md`
- [K-restart] https://github.com/docker/docs @ 02364292fe71 (2026-12-16),
  `content/manuals/engine/containers/start-containers-automatically.md`
- [K-compose] same docker/docs commit, `content/reference/compose-file/container-spec.md`; and
  https://github.com/compose-spec/compose-spec @ 2109aa20513b (2026-12-14), `05-services.md`
- [K-buildx] same docker/docs commit, `content/manuals/build/building/multi-platform.md`
- [K-ssh] same docker/docs commit, `content/manuals/engine/security/protect-access.md`
- [tini] https://github.com/krallin/tini/blob/master/README.md; [tini-rel] https://api.github.com/repos/krallin/tini/releases/latest
- [GH-reg] https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry
- [GH-vis] https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility
- [GH-act] https://api.github.com/repos/docker/{build-push-action,setup-buildx-action,setup-qemu-action,login-action,metadata-action}/releases/latest
