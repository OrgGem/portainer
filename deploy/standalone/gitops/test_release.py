import base64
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
        pin(self.stage, *self.args, "Example/app/" + workflow, base64.b64encode(secret))
        promote(self.stage, self.prod)
        doc = yaml.safe_load(self.prod.read_text())
        image = self.args[0] + "@" + self.args[1]
        self.assertEqual(doc["services"]["app"], {"image": image, "ports": ["9001:80"]})
        expected = "\n".join(["portainer-ci-v1", "Example/app", workflow, "1"*40,
                              "42", "success", "app=" + image, ""])
        proof = base64.b64decode(doc["x-portainer-ci"]["signature"])
        key.public_key().verify(proof, expected.encode("ascii"))

    def test_unsigned_release_is_not_promoted(self):
        pin(self.stage, *self.args)
        original = self.prod.read_bytes()
        with self.assertRaises(ValueError):
            promote(self.stage, self.prod)
        self.assertEqual(self.prod.read_bytes(), original)

    def test_unpinned_build_is_not_written(self):
        original = self.stage.read_bytes()
        with self.assertRaises(ValueError):
            pin(self.stage, self.args[0], "latest", *self.args[2:])
        self.assertEqual(self.stage.read_bytes(), original)
