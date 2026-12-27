# Traffic · Docker Standalone

A global administrator can run one HTTP/HTTPS gateway per Linux Docker Standalone engine using the local Unix socket or a standard Portainer Agent. The Agent needs no extension. Use a trusted internal LAN and trusted stack authors. This release targets private LANs. Edge, Swarm, high availability, automatic certificate issuance and public ingress are outside its scope.

## Prepare the target

On a Debian 13 amd64 builder, install Go as specified by this repo, Docker, curl, tar, dpkg, coreutils, libjemalloc2, liblua5.4-0, libopentracing-c-wrapper0t64, libopentracing1, libpcre2-8-0 and libssl3t64. The script checks both downloaded archives against SHA-256 pins and copies the linked libraries from the builder. Use a trusted, patched builder and rebuild to update those libraries. Set `TRAFFIC_DOWNLOAD_DIR` to a directory containing `hap.deb` and `dpa.tgz` for offline builds.

```sh
deploy/standalone/traffic/build-images.sh
docker save orggem/traffic-helper:1 orggem/portainer-haproxy:3.4.9 orggem/portainer-dpa:3.4.9 -o gateway.tar
```

Run `docker load -i gateway.tar` on each target Docker engine. These are local build tags. Portainer never pulls the three defaults from a public registry. The helper is controlled by the server operator via `PORTAINER_TRAFFIC_HELPER_IMAGE`. Use an immutable digest for a registry override. The initial pilot uses Linux amd64. Image IDs are pinned after preflight.

For custom images, use registry references accessible to the target, preferably by digest. Use the same regular file at `/usr/sbin/haproxy` in both images, with `/usr/sbin/dataplaneapi` in the API image. Use UID 0 with all capabilities dropped and support the read-only root filesystem. Preflight runs an isolated pair, compares HAProxy binary hashes, validates a configuration and verifies a reload. The check expires after ten minutes or a Portainer server restart. Docker verifies the actual LAN binding on install. A successful preflight cannot reserve the host port.

## Route a Compose service

1. In **Traffic**, choose a Local or Agent environment. Enter an RFC 1918 address assigned to that host and an unused TCP port (default 8080). Run **Check compatibility**, review both image IDs and confirm **Install HAProxy**.
2. In **Stacks → Stack details → Traffic**, add a route. Select the service, container port, hostname and path prefix. Merge the generated ingress network and service alias into the existing Compose file, preserving existing networks. For Git stacks, use the repository's normal review and deployment process. Portainer leaves published ports unchanged. Remove any direct access that could bypass policy.
3. Redeploy and refresh. Check that every running replica has the alias. This pilot supports 1–16 replicas per service and 32 routes per gateway. The longest matching path segment prefix wins. Unmatched requests return 404.
4. Check **Review configuration** before applying. A saved draft belongs to the entire gateway. A rollback applies a previous snapshot as a new revision. Each revision records the user, time and configuration hash. Twenty applied revisions are retained.
5. Watch health independently of configuration state. HTTP health checks are optional. Session totals and HTTP 5xx counters come from the current HAProxy worker and can reset after reload. IP policies use the peer address observed by HAProxy. Verify source IP preservation on your own network before relying on them.

```sh
curl -H 'Host: demo.test' http://10.20.0.8:8080/
```

### Path prefix rules

Without a path prefix rule, the original path reaches the application. Once a rule selects by prefix, the gateway closes the other ways of spelling that path, for both Compose routes and HTTP proxy rules:

- `//`, `/./`, `/../` and percent-encoded letters are rewritten before matching. The application receives the rewritten path.
- A path containing an encoded slash (`%2F`), a backslash (also as `%5C`) or `;` returns 400 on that hostname. Some applications read these as separators. This also rejects legitimate uses of them in a path (not in a query string).
- A prefix with a source IP, method, header or rate-limit rule returns 404 for other letter cases, such as `/Admin` for `/admin`.

A gateway applied by an earlier build keeps its old configuration until the next apply, rollback or image change. It is **not protected before then**. To apply the current routes again, disable and re-enable any rule, then choose **Review configuration** and **Apply routes**.

## HTTPS and certificate rotation

1. Set `PORTAINER_TRAFFIC_CERT_DIR` to an absolute directory **on Portainer Server**. Mount it read-only for the server and restrict access to the server operator. Inside it create one directory per numeric environment ID, for example `/run/traffic-certs/7/`. Put each certificate chain and matching unencrypted private key in a single regular `.pem` file, mode 0600 or 0400, at most 128 KiB. Use a certificate with DNS subject alternative names. Limit access to the private Docker volumes and use a trusted Agent connection.
2. Set **HTTPS host port** when installing or replacing a stopped gateway. Zero disables the binding. The proxy uses internal port 8443 for TLS and 8080 for HTTP. Without a certificate there is no active HTTPS listener. To add a binding to an older HTTP-only gateway, use **Stop → Change images**, retain the existing images and HTTP binding, specify a distinct port and run preflight. This interrupts ingress. Disable TLS on all routes before removing or changing an in-use HTTPS port.
3. In the route editor choose **TLS certificate** and decide whether HTTP requests should redirect with status 308. All paths for a hostname must share the certificate and redirect choice. TLS requires SNI and TLS 1.2 or higher. A TLS request must use a matching SNI and Host. The UI flags expiry within 30 days. The operator remains responsible for certificate issuance, trust and renewal.
4. To renew, add a new bundle alongside the previous one. Select the new fingerprint for every affected route. Review, apply and check the certificate served by the listener. The server verifies hostname coverage and dates before staging a certificate. The files are copied via Docker into the private configuration volume under their chain digest. Only public metadata and references appear in the UI, DB and helper jobs. Keep previous valid bundles for rollback and repair. Staged files remain private until replacement or uninstall. Replacing a file in the server directory alone does not switch a live listener.

## Request policies, observability and Vector

- The optional header policy checks one literal value on `X-Environment`, `X-API-Version`, `X-Region` or `Content-Type`. Do not use secrets as header values. Header and IP rules require a trustworthy upstream. Portainer uses the direct peer IP. It does not infer the original client from forwarded headers.
- **Write JSON access logs** opts a route into stdout logging. Each backend record includes `client_ip`, `method`, `path` without query parameters, `status`, `bytes`, `duration_ms`, `target` (stack ID, creation time and service), and `backend`. Unmatched requests and frontend redirects are excluded. Paths and IPs can still contain personal information. Limit access and configure retention.
- Use **Configure Vector export** to open the proxy's log editor. For a Host or S3 archive select stdout, **HAProxy access**, then **Read recent logs** and review the output before enabling. Live search uses the environment's existing JSON pipeline. Docker log rotation is bounded independently of Vector. API and helper containers remain excluded. A gateway created before this feature needs **Stop → Repair** to update its logging label. After replacement or repair, bind exports to the new proxy ID and verify the old mapping is stopped. A gateway works without Vector.
- The standalone Dashboard shows an admin-only summary of active routes, degraded routes, active sessions and HTTP 5xx responses. It refreshes every 60 seconds while visible and reuses the gateway runtime sample. The Traffic editor defaults to a 30-second interval after completion. Runtime counters can reset after a reload. A drained backend with no healthy replicas does not count as a failed route while its share is zero.

## Stack review, Git deployments and canary traffic

A non-global administrator with the required stack edit and deploy permissions can submit a single new route for a service from that stack. Environment membership alone is insufficient. The stack endpoint checks private resource ownership or environment admin privileges, role policies and current membership. Each author can have one pending request per stack. The gateway holds up to 32 requests.

A global administrator uses **Traffic → Route requests → Review request**, checks the full generated configuration, then explicitly approves and applies or rejects. A request cannot replace existing routes. New paths on an existing hostname inherit its TLS settings. Review path precedence and access rules carefully. The server reconstructs the approved routes and checks the proposal author, stack lifetime, current deployed Git commit and base revision again. Reject a stale request and submit a new one. Existing Git deployment approvals remain independent. The gateway records the last 100 audit events and 20 applied revisions while installed. Server logs also record management request outcomes.

For canary releases, deploy both services through the stack's normal release flow. Give both services their own generated alias on the same ingress network. Select **Canary service** and set its container port and share. Start at zero, verify health, then review and apply the desired percentage. Selection is random per request. The split is statistical, with one shared per-IP rate table across the two backends. An unhealthy target can return 503, so check both backends before increasing traffic.

**Drain canary** sets the new-request share to 0%. **Drain primary** sets it to 100%. Both require review and apply. In-flight requests may finish on the old worker. **Maintenance** returns 503. A route rollback restores the previous policy and split against the currently deployed services. It never deploys application code. Revisions show Git commit references and provide links to stack deployments when available.

The admin API adds `GET /api/endpoints/{id}/traffic/summary`. Stack authors use `GET` and `POST /api/stacks/{id}/traffic-proposals` with `Service`, `Host`, `Path` and `Port`. For a proposal, pass `ProposalID` to preview and apply, or to the `reject` gateway action. Pass the preview's `Candidate.Deployments` to apply to check that the deployed commits still match.

## Lifecycle and verification

Only HAProxy HTTP and optional HTTPS listeners are published. DPA and short-lived helpers run with Docker networking disabled. The private control volume holds the DPA credential and Unix socket. The gateway containers never mount the Docker socket. Restrict Docker, Compose and volume access to trusted operators.

Open **Container settings** before installation or under **Change images or settings** on a stopped gateway. Choose one existing local bridge network on the target Docker host or keep the Docker default. HAProxy keeps its service ingress networks. Use **Add mount** to select an existing Docker volume or enter an existing absolute host path and an absolute container path. Additional mounts default to read-only. Keep managed paths such as `/bridge`, `/conf` and `/ctl` free. Uninstalling the gateway preserves user volumes, paths and networks.

Use **Add variable** or **Import .env** for literal `NAME=value` lines without shell expansion. The form accepts up to 16 mounts and 64 variables. The import limit is 32 KiB. Values are hidden when reloading the form but stored in Portainer and visible through Docker inspect. Avoid secrets. Leave saved entries unchanged to retain their values.

**Start** reuses the saved settings. After any edit, run **Check compatibility** again and confirm **Install HAProxy** or **Replace pair**. The compatibility check verifies images in isolation. Only the live proxy receives the selected network, mounts and variables. Docker checks host paths when creating the container.

Use **Stop** before **Change images or settings** or **Repair**. These operations interrupt service. A replacement stages fresh volumes and keeps the stopped original pair until verification and persistence succeed. If staging fails, check status and start the original pair after correcting the problem. To uninstall, disable or remove every route, apply and verify, then stop and uninstall. This removes managed volumes. The most recent uninstalled history is archived in the Portainer database. Remove a gateway before deleting its environment or changing the Docker connection.

If the registered Docker host is lost or was reinstalled, **Forget gateway record** removes Portainer's record so the environment can be changed or deleted. It is offered only while that host is unavailable and removes nothing from Docker, so a gateway still running there keeps serving traffic unmanaged.

For proxy rules sent through the API, an upstream target with `SSL` and no `Verify` now defaults to `required`. Set `"Verify": "none"` for a self-signed upstream. Saved revisions are unchanged. Numeric address forms such as `2852039166` are rejected. Hostnames are not resolved during validation, so this does not block a DNS name that points at a metadata address.

The API base is `/api/endpoints/{id}/traffic`. Read `GET gateway` for HostID and Generation. Each mutation requires those values. Use `POST gateway/actions` for preflight and installation, passing the returned Pair as Verified. Use `PUT routes` to save a draft, then `POST preview` and `POST apply` with Routes. Use `POST rollback` with Revision. The interactive UI waits for verification. For apply and rollback, `Prefer: respond-async` returns HTTP 202 after persistence of the pending snapshot. Read `GET operations/{operationID}` for a receipt without launching another helper.

Each write uses a single version-checked full configuration update through DPA v3 after validation. Portainer checks the reload result, file, version, revision socket and open frontend. If acknowledgement is lost, refresh the gateway to reconcile the running worker with the pending snapshot. Never resend an unconfirmed change automatically. An inaccessible Agent can leave traffic running. Use local Docker administration to stop the registered proxy in an emergency.

## Tests

```sh
go test ./api/traffic/... ./api/cmd/traffic-helper ./api/docker/images
TEST_TRAFFIC=1 go test -count=1 ./api/traffic -run TestImages
```

The second command needs the three images loaded into a disposable local Docker daemon. It exercises real DPA validation, reload, stale version rejection and restart without publishing a port.

Set `TEST_TRAFFIC_RELEASE=1` and run `go test -count=1 -run TestReleaseImages ./api/traffic` to test a disposable loopback pair on TCP 18087 and 18447 with two `python:3.13-alpine` services. This checks real TLS, redirects, header policy, a shared 429 limit, JSON records, service selection, certificate renewal, draining both ways and rollback. For the Agent path, also set `TEST_TRAFFIC_AGENT=1` with a fresh disposable localhost Agent listening on 19028. The test generates its own controller identity. Run Local and Agent checks sequentially. The Agent and backend test use the same physical host.

To include the full access log flow in either release test, set `TEST_VECTOR_BINARY` to a local Vector executable. It must have access to the same Docker daemon. The test subscribes only to the temporary HAProxy container through the generated Docker source, writes to a temporary archive and checks the projected JSONL record for HTTP 429. It does not reconfigure a registered collector.
