"""Check the immutable Vector pins used by Portainer, the worker, CI and UI."""
from pathlib import Path
import re

root = Path(__file__).resolve().parents[3]
api = root / "api/http/handler/stacks"
pins = (api / "log_collector.go").read_text()
versions = (api / "log_image.go").read_text()
worker = (root / "deploy/standalone/logstore/run.sh").read_text()
release = (root / ".github/workflows/container-release.yml").read_text()
panel = (root / "app/react/portainer/log-mappings/CollectorPanel.tsx").read_text()

for symbol, variable, action in (
    ("collectorImage", "image", "upgrade"),
    ("previousImage", "previous", "downgrade"),
):
    pin = re.search(rf'{symbol}\s*=\s*"(timberio/vector@sha256:[0-9a-f]{{64}})"', pins)
    version = re.search(rf'{symbol}:\s*return "([0-9.]+)"', versions)
    assert pin and version, symbol
    line = f"{variable}={pin[1]}"
    assert line in worker.splitlines(), f"worker {symbol}"
    if action == "upgrade":
        assert line in (v.strip() for v in release.splitlines()), "CI image"
    assert f"{action}: '{action.capitalize()} to {version[1]}'" in panel, action
    reverse = "downgrade" if action == "upgrade" else "upgrade"
    assert f"data.ImageVersion === '{version[1]}') available.push('{reverse}')" in panel
    print(action, version[1], pin[1])
