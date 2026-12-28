# Audit forwarding with Vector

Use **Administration → Logs → Audit settings → Vector** on the Portainer Server. Forwarding is off by default. Only a Portainer administrator can configure, test, pause or replay events. Every target needs an independent operator-provisioned mutual TLS profile. Enable a destination only after checking its sample output, trust boundary and remaining disk space.

## Isolate the receiver

Use one Vector process for the audit route. Portainer sends structured NDJSON directly to its HTTPS input. The receiver needs neither Docker access nor a mount of Portainer data. Keep its network private and use a separate credential authorized only for the destination. Set the receiver's memory, CPU, log and filesystem limits on the receiver host. The Compose example starts with 0.5 CPU and 256 MiB RAM. Verify these limits and the 300 MiB sink buffer against real workloads before increasing traffic.

| Mode | Example scope file | Requirements |
|---|---|---|
| Dedicated | `dedicated:0` | An isolated receiver. Only a global destination with environment ID 0 can include Authentication. Set a positive ID to restrict Activity to one environment. |
| Managed | `managed:3` | An isolated receiver for environment 3 and an existing, currently verified managed collector in that environment. |
| External | `external:3` | An isolated receiver for environment 3 and an existing, currently verified external registration in that environment. |

For Managed and External modes the Server checks the registration type, current acknowledged revision, freshness, host, container and pause state on connection renewal. It refreshes its TLS client at least every 30 seconds while sending. The existing collector continues to use its regular configuration validation, hot reload and revision confirmation. Provision a separate receiver alongside the collector. The Server does not rewrite its application graph, expose a port on it or recreate a container. A synced application collector by itself cannot receive audit events.

## Provision the receiver

1. Obtain a TLS certificate and key whose SAN matches the private receiver hostname. Mount them read-only as `/etc/audit/server.pem` and `/etc/audit/server.key`. Put the CA that signs Portainer's client certificate at `/etc/audit/clients.pem`. Use a dedicated client CA and authorize only the intended Server. Rotate certificates before expiration.
2. Copy one sink example outside the checkout. Replace the example endpoint or bucket, select the credentials and review the destination's retention. The receiver uses its trusted CA bundle for HTTPS sinks. Never disable TLS verification.
3. Mount a quota-limited private directory for `/var/lib/vector`. Include the sink buffer, metadata and extra allocation room in the quota. Verify free space on the filesystem. Configure a dedicated private Docker network the Server can reach. The Compose file does not publish a host port.
4. Validate and start the receiver using your own paths and network.

```sh
export AUDIT_NETWORK=portainer-private
export AUDIT_SINK_FILE=/srv/portainer-audit/sink.yaml
export AUDIT_TLS_DIR=/srv/portainer-audit/tls
export AUDIT_DATA_DIR=/srv/portainer-audit/buffer
docker compose config --quiet
docker compose run --rm --no-deps audit-vector validate /etc/receiver.yaml /etc/sink.yaml
docker compose up -d audit-vector
```

The Compose example uses the Vector 0.63.0 Alpine image pinned to the same digest as the application collector. Use a receiver hostname that matches the certificate. If the Server runs on another machine, provide a private route and restrict incoming traffic to that Server.

| File | Operator setup |
|---|---|
| `elasticsearch.yaml` | Use an HTTPS Elasticsearch 8 endpoint and a file `/etc/audit/elastic.json` containing a `key` field with the encoded API key. Grant only the necessary indexing privileges. Install [the v1 index template](elasticsearch-index.json) with `PUT /_index_template/portainer-audit-v1` before the first write, then configure ILM. Bulk indexing uses the original audit ID as document ID. |
| `loki.yaml` | Set the authenticated HTTPS gateway. Put its bearer token in the `token` field of `/etc/audit/loki.json`. Configure tenant limits and Loki retention. Labels use source, category and result. Replays can be rejected by the destination's age or out-of-order policy. |
| `s3.yaml` | Set the bucket and region. Provide workload identity credentials limited to the audit prefix. The receiver writes gzip JSONL partitioned by UTC hour. Configure S3 Lifecycle and any required archive protection separately. |

Keep secrets out of Compose, Git, application logs and the audit API. Secure key and API credential files with mode 0600 and restrict directory access. A change to the receiver's sink is an operator action. Pause forwarding, validate the new configuration, preserve the old buffer and verify delivery with a synthetic event before resuming.

## Provision the Portainer Server

Mount a read-only profile directory at `/run/secrets/portainer-audit-vector` or set `PORTAINER_AUDIT_VECTOR_PROFILES` to an absolute directory inside the Server container. Under this directory create a subdirectory named e.g. `prod-audit`, with the following regular files.

| File | Content |
|---|---|
| `url` | Exact URL, e.g. `https://audit-vector:8688/audit`. Only HTTPS and path `/audit` are allowed. |
| `scope` | Exact mode and environment ID, e.g. `dedicated:0`. |
| `ca.pem` | CA bundle for the receiver server certificate. |
| `client.pem` | Client certificate and intermediate chain. |
| `client.key` | Matching private key with mode 0600 or 0400. |

In **Audit settings → Vector**, add a destination with the exact URL, profile name and scope. Choose the Activity groups and decide whether to include Authentication. Keep **Hide origin IP addresses** on unless a destination is authorized to store those addresses. **Test connection** sends a synthetic `vector.test` event to that profile. Verify it at the final destination before enabling. Up to two destinations may be configured.

## Delivery, errors and replay

- A new destination starts at the latest persisted sequence. Pause by disabling the saved destination. Re-enable with the same profile, URL, scope and filters to resume the checkpoint. Changing scope, destination ID, origin policy or filters starts a new checkpoint. Use an explicit, reviewed replay for earlier data.
- Each receiver has one worker. It scans up to 100 rows, sends up to 256 KiB per request, and limits sustained traffic to 512 KiB/s. Sender failures do not hold a database transaction or block application management. Live retries back off with jitter and respect Retry-After. A persistent configuration error or HTTP 401/403 pauses the destination. Correct the issue and disable, save, then re-enable.
- **Accepted by Vector** means an HTTP 200 from the selected receiver. Confirm delivery at the final sink independently. Lost responses or a crash between acknowledgement and durable checkpoint can cause duplicates. Event IDs remain stable. Protect `logs/audit/vector-state.json` alongside the audit store.
- A 413 or 422 causes a smaller retry to isolate rejected records. The receiver status shows a gap and rejection count if a single row is rejected. Local retention and free-space protection continue during outages. Once records expire they cannot be replayed. A corrupt checkpoint pauses forwarding until the operator investigates and restores a consistent checkpoint or reinitializes that destination.
- Replay uses its own range and upper bound. Preview and confirm up to 31 days at a time. A job scans at most one million records and sends at most 50,000 matching events. It stops on an incomplete source, rejection, cancellation or restart. Review the job result and narrow the scope if needed. Replay never moves the live checkpoint.

## Isolated verification

Run from the repository root with the Vector 0.63.0 binary. The Go test uses a private TLS source and temporary file sink, and verifies that a client without a certificate is rejected. The Python test uses OpenSSL to create ephemeral certificates, real Vector sink components and loopback HTTP test doubles for the three destinations. It does not use production credentials.

```sh
export TEST_VECTOR_BINARY=/path/to/vector
go test -race ./api/audit -run TestAuditVector
python3 deploy/standalone/audit-vector/test_receivers.py
```
