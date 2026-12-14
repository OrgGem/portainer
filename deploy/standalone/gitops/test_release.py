import base64
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

import yaml
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

from pin import pin
from promote import promote


class ReleaseTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.stage = Path(folder.name, "staging.yaml")
        self.prod = Path(folder.name, "production.yaml")
        self.stage.write_text("services:\n  app:\n    image: sample:dev\n")
        self.prod.write_text("services:\n  app:\n    image: sample:stable\n    ports: ['9001:80']\n")
        self.args = ("ghcr.io/example/app", "sha256:" + "a"*64, "Example/app", "1"*40, "42")

    def test_signed_promotion(self):
        key = Ed25519PrivateKey.generate()
        secret = key.private_bytes(serialization.Encoding.Raw, serialization.PrivateFormat.Raw,
                                   serialization.NoEncryption())
        workflow = ".github/workflows/staging.yml@refs/heads/main"
        name, digest = self.args[:2]
        for image, pin_digest, expected in [(name, digest, f"{name}@{digest}"),
                                             (name + ":ci-42-1", "", name + ":ci-42-1")]:
            with self.subTest(image=image):
                pin(self.stage, image, pin_digest, *self.args[2:], "Example/app/" + workflow,
                    base64.b64encode(secret))
                promote(self.stage, self.prod)
                doc = yaml.safe_load(self.prod.read_text())
                self.assertEqual(doc["services"]["app"], {"image": expected, "ports": ["9001:80"]})
                payload = "\n".join(["portainer-ci-v1", "Example/app", workflow, "1"*40,
                                     "42", "success", "app=" + expected, ""])
                proof = base64.b64decode(doc["x-portainer-ci"]["signature"])
                key.public_key().verify(proof, payload.encode("ascii"))

    def test_unsigned_release_is_not_promoted(self):
        pin(self.stage, *self.args)
        original = self.prod.read_bytes()
        with self.assertRaises(ValueError):
            promote(self.stage, self.prod)
        self.assertEqual(self.prod.read_bytes(), original)

    def test_implicit_latest(self):
        pin(self.stage, self.args[0], "", *self.args[2:])
        self.assertEqual(yaml.safe_load(self.stage.read_text())["services"]["app"]["image"], self.args[0])

    def test_staging_script_without_digest_env(self):
        script = self.stage.with_name("pin.py")
        shutil.copyfile(Path(__file__).with_name("pin.py"), script)
        compose = script.with_name("compose.yaml")
        shutil.copyfile(self.stage, compose)
        image = self.args[0] + ":ci-42-1"
        subprocess.run([sys.executable, str(script)], check=True, env={
            "IMAGE": image, "GITHUB_REPOSITORY": self.args[2],
            "GITHUB_SHA": self.args[3], "GITHUB_RUN_ID": self.args[4],
        })
        self.assertEqual(yaml.safe_load(compose.read_text())["services"]["app"]["image"], image)

    def test_invalid_reference_is_not_written(self):
        original = self.stage.read_bytes()
        for image, digest in [(self.args[0], "sha256:bad"), (self.args[0] + ":", ""),
                              (self.args[0] + ":bad tag", ""), ("ghcr.io/other/app:v1", "")]:
            with self.subTest(image=image, digest=digest), self.assertRaises(ValueError):
                pin(self.stage, image, digest, *self.args[2:])
            self.assertEqual(self.stage.read_bytes(), original)
