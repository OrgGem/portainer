# Custom container releases

The server and Agent currently use Portainer CE 2.45.6. The custom image version comes from [VERSION](VERSION). A push to `codex/standalone-stack-controls` runs the [validation jobs](../../.github/workflows/container-release.yml). To test branch changes before a new release, [build the images from your checkout](README.md#build-và-chạy-bằng-docker-compose).

A tag such as `v2.45.5-custom.5` identifies one commit. Later branch commits are available in a published image only after a new release. The workflow checks that the tag equals `v` followed by the version in the tagged commit. It runs backend tests, frontend tests and TypeScript checks before publishing the following Linux amd64 images.

| Component | Image pattern |
| --- | --- |
| Portainer Server | `ghcr.io/orggem/portainer:<version>` |
| Companion Agent | `ghcr.io/orggem/portainer-agent:<version>` |
| Daily log worker | `ghcr.io/orggem/portainer-logsync:<version>` |

The Agent build also tests proxy upgrades and volume operations. Each image publishes independently. Check the status and immutable digest for every component you need in the Actions job summaries. The release workflow leaves host deployment and optional integration smoke tests to the operator.

The workflow uses the repository's `GITHUB_TOKEN` with `packages: write`. The repository or organization must allow Actions and package creation. Private GHCR packages require authentication to pull. Publishing preserves existing visibility settings.

## Create the next release

1. Choose an unused version with an increasing custom suffix. Update `deploy/standalone/VERSION` and the release notes.
2. Commit the release changes on `codex/standalone-stack-controls`. Keep all previously published tags immutable.
3. Create an annotated tag for the committed version and push both refs from the repository root.

   ```sh
   version="$(git show HEAD:deploy/standalone/VERSION)"
   git tag -a "v$version" -m "Portainer CE $version" &&
     git push --atomic origin codex/standalone-stack-controls "v$version"
   ```

4. Check the publish jobs in Actions. Retry transient failures on the same commit. Source changes require a new release tag.

For an existing Compose deployment, set `PORTAINER_IMAGE` to the published server image and run `docker compose -f deploy/standalone/compose.yaml pull` followed by `docker compose -f deploy/standalone/compose.yaml up -d --no-build`. Preserve the project name, data volume, settings, storage mounts and [Git credential encryption key](gitops/GIT-CREDENTIALS.md#sao-lưu-và-khôi-phục). Update the companion Agent on each remote host. The published server references the matching logsync image for [scheduled daily files](LOG-DAILY.md).

## 2.45.5-custom.9

- **Host resources.** Use [Resource Policies](RESOURCE-POLICIES.md) to coordinate CPU and memory budgets for Compose builds, deployments and running containers on the same Docker host. Upgrade the Server and Companion Agent together. Start with **Observe Only** and check [memory protection priorities](MEMORY-PROTECTION.md) before enabling automatic stops in Hybrid.
- **Access control.** Assign [custom roles](ROLE-MANAGEMENT.md) to teams per Docker host. Container log access can be granted independently of inspect access. Custom roles now respect the environment's Volume Browser setting.
- **Git deployments.** Choose Manual, Automatic or Require approval per stack and configure a [deployment identity](gitops/README.md) for automatic updates. Redeployments can remove files deleted in Git when comparison succeeds and the local copy is unchanged. Keep writable data in named volumes or host directories outside the checkout. A running container can lose writes when a redeployment replaces its mounted directory.
- **Audit and logs.** [Advanced Audit Logs](ADVANCED-AUDIT.md) now supports retention controls, storage limits, CSV export and optional Vector forwarding. Sign-in logs use a separate 64 MiB free-space threshold. Users without administrator privileges can run up to two container log searches at once.

## 2.45.5-custom.8

- **S3 backups.** Before saving a new destination or enabling a schedule, mount a passphrase file in the Portainer Server container and set `PORTAINER_BACKUP_PASSWORD_FILE` to its path. Keep a copy of the passphrase off the server for restores. Existing schedules continue to upload unencrypted archives until a passphrase is configured. After saving settings or running a backup with a passphrase, Portainer requires encryption even after restoring that backup. Settings now distinguishes blocked uploads from unencrypted uploads.
- **Git stacks.** API clients using inline authentication must supply the token again when changing repositories or disabling TLS verification. Equivalent URLs with a trailing slash or `.git` suffix keep the existing source.
- **Docker roles.** Portainer checks privileged mode for Docker exec and Compose `post_start` and `pre_stop` hooks. Docker route classification now uses path positions so resource names do not affect permission checks.
- **Release checks.** Pull requests targeting `codex/standalone-stack-controls` now run validation, including backup, stack validation and S3 settings form tests. Only release tags publish images.

## 2.45.5-custom.7

- **Compose build policy (available host RAM basis):** Added `MemoryBasis` (`"total"` 1–50% or `"available"` 1–90% of live host `MemAvailable`) across Settings API, OpenAPI/Swagger, generated TypeScript/Zod schemas, and `BuildPolicyPanel`; fail-closed host memory probing via short-lived unprivileged BuildKit probe container across local and Agent Docker hosts, stopping orphaned or over-budget idle builders while preserving build caches.
- **GitOps saved-credential URL consistency & automatic `.git` fallback:** Standardized saved-credential and Source test flows on canonical non-`.git` repository URLs (validating raw URLs before normalizing), aligned UI placeholders and docs, and added transparent automatic `.git` verification/fetch fallback in `api/git` for Git servers requiring `.git` while preserving TLS/SSRF/network error boundaries and strict canonical HTTPS redirect validation (`Path` + `EscapedPath`).
- **Direct Local Docker Volume Browser & Upload:** Enabled full Volume Browser (`ls`, `get`, `put`, `mkdir`, `rename`, `delete`) and Quick Edit Text (`text`) directly on local Linux Docker socket environments (`unix:///var/run/docker.sock`) using `openat2` (`RESOLVE_BENEATH | RESOLVE_NO_SYMLINKS | RESOLVE_NO_XDEV`) and `renameat2(RENAME_NOREPLACE)`, streaming downloads/uploads, `ReplaceExistingFile` for existing text filenames, RBAC/ACL/managed-volume and Portainer internal storage (including bind-backed parent device) protections, early rejection of Remote TCP Docker browse requests, UI enablement across Volumes/Stack/Settings views, and default Docker volumes mount in `deploy/standalone/compose.yaml`.

## 2.45.5-custom.6

- **Git credentials & GitOps reliability:** Pruned deleted user/team IDs on Git credential update/rotation and cascaded cleanup when users or teams are deleted; added optimistic concurrency (`409 Conflict`) handling with conflict recovery banners; rolled back `stackGitRedeploy` cleanly on failure or mid-apply credential rotation (`409 Conflict`); enforced non-admin shared-credential source wizard flow and preserved `"error"` status over `"expiring"`.
- **Collector, Agent & Volume Browser security:** Hardened Managed/External Vector collector WebSocket, proxy, and image/command checks plus Elasticsearch URL SSRF guards; hardened Companion Agent v1/v2 volume browser against path traversal and `makeDirectory` TOCTOU races; enforced 512 MiB streaming upload limit; gated `StackVolumes` Browse links by real `volumes.files` permission and guarded `CreateDirectory` against aborts/double-submits.
- **Network Map, Observed Traffic & Archive retention:** Detached Observed Traffic `singleflight` context from individual caller cancellations and tracked `Revision.ConfirmedAt`; enabled owner recovery/delete for orphaned Network Map diagrams with environment pruning, collaborator `403` draft preservation, undo coalescing, and clean single-row flex banner + `<network-map-view>` block hit-testing; filtered Local Host Archive files by hour/codec before `Lstat`/`open` and kept `ArchiveViewer` mounted across transient poll errors.
- **OpenAPI, SDK & CI coverage:** Added `.gitattributes` LF rules for VRL/shell/test fixtures, annotated `/gitops/credentials` routes and `int64` logexport timestamps in Swagger/OpenAPI, regenerated TypeScript SDK/Zod schemas with zero `tsc` errors, and expanded `container-release.yml` to run full Go/Vitest suites, Companion Agent overlay tests/builds, and `swagger-cli validate`.

## 2.45.3-custom.8

- Managed Vector Collector installation and image maintenance now support selecting any local Docker image containing `vector` on the target host or entering a custom image reference to pull and install, without hardcoded image name or SHA-256 allowlist checks.
- Added exact-host Portainer Registry credential matching for custom Vector image pulls (including private registries and AWS ECR IAM roles) without leaking DockerHub credentials to unrelated registries, plus an isolated `/bin/sh` + `vector --version` runtime pre-check before container creation or registration.
- Updated `CollectorPanel` UI, OpenAPI/Swagger specs, and generated Zod schemas (`AvailableImages`, `image` query parameter, `Change image` action on paused collectors, and accurate `Missing` reinstall / `Check migration` state handling).

## 2.45.3-custom.7

- GitOps deployment review, approval policies, Ed25519 signed CI verification, dual approval, and staging-to-production promotion for local Docker Compose stacks.
- Managed Vector log collectors across Local, Agent, and Edge hosts (Phases 11G–11K, 12): verified hot reload and rollback, Local-to-Vector handoff with Docker replay, Host storage worker (`logstore`) with per-destination queues, delivery monitoring and Host retention controls, S3 delivery controls, and Elasticsearch Bulk v8 indexing.
- Security and reliability fixes from code review: Docker proxy protection for `portainer-vector` containers and collector volumes, OpenAPI/Zod `int64` timestamp schemas for Local handoff, `Host` writer / `FilterEngine` / `Archive` lifecycle and concurrency hardening, GitOps `stack.env` diff / journal coalescing / migration guards, and Frontend UI state fixes.

## 2.45.3-custom.6

- Select **Use IAM role** when adding or editing a private AWS ECR registry to use
  temporary credentials from Portainer Server. Portainer obtains a new ECR
  token when needed and clears cached credentials when the authentication mode changes.

## 2.45.3-custom.4

- Enabled OAuth SSO "Hide internal authentication prompt" with automatic SSO redirect.
- Enabled "Certificate Authority file for Kubernetes Helm repositories" (`PUT /api/ssl` CA upload and Helm HTTPS transport integration).
- Removed the "Upgrade to Business Edition" sidebar banner.
- Additional standalone stack build policy, Vault mappings, and environment controls updates.

## 2.45.3-custom.3

- Container writable-layer and volume usage displays show bytes used.
- Daily and on-demand S3 configuration backups use IAM role credentials.
- Backups include referenced stack configuration revisions, with validation
  during backup and restore.

See [Backup and operations](README.md#backup-và-vận-hành) for configuration,
restore requirements and coverage.

## 2.45.3-custom.2

- Appearance settings for branding, colors, typography, layout and default theme.
- Authentication and user activity log views with filters and CSV export.
- Release validation for the appearance and log backend and frontend tests.

See [Appearance](../../docs/customization/appearance.md) and
[Authentication and activity logs](LOGS.md) for usage and limits.

## 2.45.3-custom.1

- Standalone user/team roles, per-role feature switches persisted in the DB,
  effective access viewer and stack operation policies.
- Application configuration upload/revisions, apply/rollback and recovery,
  including active-target cleanup when a Compose service is renamed or removed.
- Vault reference mapping and inventory filters without secret values.
- Container/environment CPU, memory and storage metrics; compact container
  storage text with ellipsis and full hover details.
- UTF-8 text editing in the volume browser with save conflict protection.
- Shared Compose build limits per Docker daemon (at most 50% CPU/RAM, one build
  by default), queue/cancellation protections and optional builder-only private
  cgroup configuration, disabled by default.
- Companion Agent patch for bidirectional Docker/BuildKit upgrade streams.

See the feature documents and [validation receipts](VALIDATION.md) for scope and
known limitations. This customization is not Portainer Business Edition.
