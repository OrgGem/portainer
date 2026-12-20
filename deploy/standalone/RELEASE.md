# Custom container releases

The server and Agent currently use Portainer CE 2.45.5. The custom image version comes from [VERSION](VERSION). A push to `codex/standalone-stack-controls` runs the [validation jobs](../../.github/workflows/container-release.yml). To test branch changes before a new release, [build the images from your checkout](README.md#build-và-chạy-bằng-docker-compose).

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
