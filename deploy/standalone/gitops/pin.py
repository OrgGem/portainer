"""Update a simple, machine-managed staging Compose file after a successful build."""
import base64
import os
import re
from pathlib import Path

import yaml


def sign(document, workflow, signing_key):
    """Sign only the one image built by this workflow, never unrelated services."""
    from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

    ci = document["x-portainer-ci"]
    if set(document["services"]) != {"app"} or not workflow.startswith(ci["repository"] + "/"):
        raise ValueError("Expected the application workflow and one app service")
    workflow = workflow.split("/", 2)[2]
    if not re.fullmatch(r"\.github/workflows/[a-zA-Z0-9_.-]+\.ya?ml@refs/heads/[A-Za-z0-9_./-]{1,180}", workflow):
        raise ValueError("Expected a workflow on a branch")
    lines = ["portainer-ci-v1", ci["repository"], workflow, ci["commit"], ci["run"],
             "success", "app=" + document["services"]["app"]["image"]]
    key = Ed25519PrivateKey.from_private_bytes(base64.b64decode(signing_key.strip(), validate=True))
    signature = key.sign(("\n".join(lines) + "\n").encode("ascii"))
    ci.update(workflow=workflow, result="success", signature=base64.b64encode(signature).decode("ascii"))


def pin(compose, image, digest, repository, commit, run, workflow="", signing_key=""):
    if digest and not re.fullmatch(r"sha256:[0-9a-f]{64}", digest):
        raise ValueError("Expected a SHA-256 registry digest")
    name, separator, tag = image.partition(":")
    if name != "ghcr.io/" + repository.lower():
        raise ValueError("Unexpected registry or repository")
    if separator and not re.fullmatch(r"[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}", tag):
        raise ValueError("Invalid image tag")
    if not re.fullmatch("[0-9a-f]{40}", commit) or not re.fullmatch("[1-9][0-9]{0,18}", run):
        raise ValueError("Invalid revision or build number")
    document = yaml.safe_load(compose.read_text())
    service = document["services"]["app"]
    if "build" in service:
        raise ValueError("Staging must use prebuilt images")
    service["image"] = f"{image}@{digest}" if digest else image
    document["x-portainer-ci"] = {"repository": repository, "commit": commit, "run": run}
    if signing_key:
        sign(document, workflow, signing_key)
    compose.write_text(yaml.safe_dump(document, sort_keys=False))


if __name__ == "__main__":
    pin(Path(__file__).with_name("compose.yaml"), os.environ["IMAGE"],
        os.environ.get("DIGEST", ""), os.environ["GITHUB_REPOSITORY"],
        os.environ["GITHUB_SHA"], os.environ["GITHUB_RUN_ID"],
        os.environ.get("GITHUB_WORKFLOW_REF", ""), os.environ.get("CI_SIGNING_KEY", ""))
