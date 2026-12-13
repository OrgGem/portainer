"""Prepare a production PR locally. Portainer independently verifies the release."""
import argparse
from pathlib import Path

import yaml


def promote(staging, production):
    source = yaml.safe_load(staging.read_text())
    target = yaml.safe_load(production.read_text())
    ci = source["x-portainer-ci"]
    if not ci.get("signature") or ci.get("result") != "success":
        raise ValueError("Expected signed staging metadata")
    if set(source["services"]) != set(target["services"]):
        raise ValueError("Service sets differ")
    for name, service in target["services"].items():
        if "build" in service or "build" in source["services"][name]:
            raise ValueError("Use prebuilt images")
        service["image"] = source["services"][name]["image"]
    target["x-portainer-ci"] = ci
    production.write_text(yaml.safe_dump(target, sort_keys=False))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("staging", type=Path)
    parser.add_argument("production", type=Path)
    args = parser.parse_args()
    promote(args.staging, args.production)
