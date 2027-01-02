<p align="center">
  <img title="portainer" src='https://github.com/portainer/portainer/blob/HEAD/app/assets/images/portainer-github-banner.png?raw=true' />
</p>

# OrgGem Portainer for Docker Standalone

This fork builds on Portainer CE 2.45.6. The `codex/standalone-stack-controls` branch adds tools for running Compose stacks on a local Docker socket and on hosts connected through Portainer Agent. See the [standalone deployment guide in Vietnamese](deploy/standalone/README.md) for permissions, Docker Desktop and upgrades.

| Where to start | What you can do |
| --- | --- |
| [App Delivery → Git Credentials](deploy/standalone/gitops/GIT-CREDENTIALS.md) | Reuse a Git account across sources, limit it to a server and repository paths, grant access to users or teams, and rotate a token after checking every linked repository. |
| [Stacks → Deployments](deploy/standalone/gitops/README.md) | Choose Manual, Automatic or Require approval per Git stack. Run automatic deployments with a scoped user on Docker Local and Agent, including under RBAC Enforced. |
| [Network map](deploy/standalone/NETWORK-MAP.md) | Explore services, containers, networks and volumes across environments. Share infrastructure diagrams and compare configured routes with traffic observed by [HAProxy](deploy/standalone/traffic/README.md). |
| [Global Monitoring](deploy/standalone/METRICS.md) | Check host health and rank services by resource usage. Automatic refresh waits at least 30 seconds after the previous request finishes. |
| [Settings → Resource Policies](deploy/standalone/RESOURCE-POLICIES.md) | Compare global and host limits for Compose builds, deployments and running containers. Preview tighter limits in Observe Only. |
| [Monitoring → Resource management → Memory protection](deploy/standalone/MEMORY-PROTECTION.md) | Rank workloads to keep running when host memory is low. Preview the stop order in Observe Only and set a minimum number of healthy replicas per service. |
| [Advanced Audit Logs](deploy/standalone/ADVANCED-AUDIT.md) | Review administrative actions in Logs, configure local retention and forward selected events over mTLS to a trusted Vector receiver. |
| [Log mappings](deploy/standalone/LOG-MAPPINGS.md) | Search collected Host logs by time and container, preview raw or structured logs, and export with [managed](deploy/standalone/LOG-AGENT.md) or [external Vector](deploy/standalone/LOG-EXTERNAL-VECTOR.md). See [daily files](deploy/standalone/LOG-DAILY.md), [S3](deploy/standalone/LOG-S3.md), [Loki](deploy/standalone/observability/README.md) and [Elasticsearch](deploy/standalone/LOG-ELASTICSEARCH.md). |
| [Stacks and volumes](deploy/standalone/VOLUME-TEXT-EDITOR.md) | Find volumes by stack or container. In the volume browser, edit text, create nested directories and upload multiple files. |
| [Containers → Browser](deploy/standalone/REMOTE-BROWSER.md) | Administrators can open a container's loopback web app in a temporary `jlesage/firefox-esr` container on Docker Local or an Agent host. |

## Test this branch on a Linux Docker host

Use a test host with Docker Engine, BuildKit and Compose v2. The server controls the Docker socket and mounts the host root read-only for metrics. The default Compose project is `portainer-custom`. If that project already exists, back up its data and stack configuration directory before upgrading.

```sh
git clone --branch codex/standalone-stack-controls --single-branch https://github.com/OrgGem/portainer.git
cd portainer
sudo install -d -m 0700 /var/lib/portainer-stack-configs
docker compose -f deploy/standalone/compose.yaml up -d --build
docker compose -f deploy/standalone/compose.yaml logs portainer
```

Open [https://localhost:9445](https://localhost:9445) on the Docker host. On a fresh instance, use the setup token from the server logs to create the administrator. For a remote test host, forward the loopback port with `ssh -L 9445:127.0.0.1:9445 user@host`.

Build the matching components from the same checkout when you need them.

```sh
# Companion Agent for remote host metrics, memory protection, volume writes and managed builds
docker build -t orggem/portainer-agent:local -f deploy/standalone/agent/Dockerfile .
# Worker for scheduled daily log files
docker build -t orggem/portainer-logsync:local -f deploy/standalone/logsync/Dockerfile .
```

Install the appropriate images on each target Docker host. Building an image on the server does not update running Agents. A [branch push](.github/workflows/container-release.yml) runs validation. [Publishing images to GHCR](deploy/standalone/RELEASE.md) requires a matching release tag.

### Try memory protection on Linux

1. Open **Monitoring → Resource management → Manage** as a global administrator. Save **Observe Only**, wait for a fresh reading and choose **Configure memory protection**. Local and Agent connections to the same Docker daemon share one policy.
2. Put remote access services in **Always keep**. The Server and Companion Agent images in this branch carry a protection label. A separate Vector container can have its own priority. Use **Pressure simulator** to check the order without changing Docker.
3. Automatic stops require both **Hybrid** and **Allow automatic stops in Hybrid**. Portainer checks available host memory and the selected container again before disabling automatic restart and sending a single `SIGTERM`. A quarantined workload stays stopped until an operator releases it and starts it manually.

Keep a memory reserve for the operating system and remote access. **Always keep** excludes a workload from Portainer's stop order. The Linux OOM killer can still terminate it. See [thresholds, Agent synchronization and recovery](deploy/standalone/MEMORY-PROTECTION.md).

### Reuse Git credentials

1. As a global administrator, open **App Delivery → Git Credentials → Add credential**. Use the HTTPS origin, a username and a read-only personal access token. Restrict the repository scope and select the users or teams allowed to reuse it.
2. In **Sources → Add new**, enter the repository URL and choose **Saved credential**. For an existing HTTPS source with a manual token, use **Settings → Save as credential**.
3. Open **Assign sources** to preview and apply a batch. **Usage** shows affected sources and workflows. A failed repository check leaves the previous bindings and token in place.

**Before moving data to another host**, back up the credential encryption key separately from the database. The default file is `/data/git-credentials.key`. If you configured `PORTAINER_GIT_CREDENTIAL_KEY_FILE`, preserve that exact key. Only Portainer Server needs it. See [backup and restore instructions](deploy/standalone/gitops/GIT-CREDENTIALS.md#sao-lưu-và-khôi-phục).

## Upstream Portainer

**Portainer Community Edition** is a free, lightweight container management UI for Docker, Swarm, Podman, Kubernetes, and ACI environments. It is provided as-is, at no cost, for the convenience of homelab operators, hobbyists, students, and anyone experimenting with containers on their own hardware.

**Portainer Business Edition** builds on the same open-source base and adds the features, hardening, and commercial support that production and enterprise environments require (RBAC, GitOps, edge management, audit, SSO, and more).

- [Find out more about Portainer Business Edition features](https://www.portainer.io/features)
- [Take3 – get 3 free nodes of Portainer Business for as long as you want them](https://www.portainer.io/take-3)
- [Get started with Portainer BE](https://www.portainer.io/get-started)

## Intended use

Portainer CE is designed for homelabs, learning environments, personal projects, and other non-production deployments. It is not intended for, or supported in, business, production, or any other environment where uptime, security posture, or data integrity matter.

It is provided without support, without warranty (express or implied), and without any commitment as to fitness for a particular purpose. There is no SLA, no guaranteed response to issues, and no roadmap commitment. If you run Portainer CE, you are choosing to self-support, and you should be comfortable reading source, filing your own issues, and troubleshooting on your own.

If you need Portainer in a production or business-critical context, or you want commercial support, use Portainer Business Edition.

## Latest upstream version

Portainer CE is updated periodically, with no guarantees on cadence, and is provided as-is and without support. Business Edition releases will be more frequent than Community Edition.

[![latest version](https://img.shields.io/github/v/release/portainer/portainer?color=%2344cc11&label=Latest%20release&style=for-the-badge)](https://github.com/portainer/portainer/releases/latest)

## Getting started with upstream Portainer

- [Deploy Portainer](https://docs.portainer.io/start/install-ce)
- [Documentation](https://docs.portainer.io)
- [Contribute to the project](CONTRIBUTING.md)

## Getting help

Portainer CE has no official support channel.

You may find help from other users via GitHub Issues and the community Slack, but any assistance you receive there is voluntary, best-effort, and provided by other community members rather than by Portainer. It is not a substitute for commercial support.

- Issues: https://github.com/portainer/portainer/issues
- Community: [https://www.portainer.io/join-our-community](https://www.portainer.io/join-our-community)

If you need commercial support, guaranteed response, or you are running Portainer in a production or business-critical context, buy a supported version at [portainer.io](https://www.portainer.io/).

## Reporting bugs and contributing

- Want to report a bug or request a feature? Open [an issue](https://github.com/portainer/portainer/issues/new/choose). Please note that filing an issue does not create any obligation on the project to respond, triage, or fix it.
- Want to help build **_Portainer_**? Follow our [contribution guidelines](CONTRIBUTING.md) to build it locally and open a pull request.

## Security

For information about reporting security vulnerabilities, please see our [Security Policy](SECURITY.md).

## Work for us

If you are a developer, and our code in this repo makes sense to you, we would love to hear from you. We are always on the hunt for good devs, either freelance or employed. Drop us a line at contribute@portainer.io with your details, or visit our [careers page](https://apply.workable.com/portainer/).

## Licensing

Portainer is licensed under the zlib license. See [LICENSE](./LICENSE) for reference.

Portainer also contains code from open source projects. See [ATTRIBUTIONS.md](./ATTRIBUTIONS.md) for a list.
