"""Fast evidence checks for the saved API inventory, with no private assets."""

import hashlib
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import panel_evidence as evidence
import panel_examples as panel


class PanelEvidenceTests(unittest.TestCase):
    def setUp(self):
        self.table = panel.TABLE.read_text(encoding="utf-8")
        self.keys = list(panel.requests(self.table))

    def test_methods_and_order(self):
        report = evidence.check_manifest(self.keys[::-1])
        self.assertFalse(report["saved_bundles_checked"])
        self.assertEqual((report["original"], report["get"], report["post"], report["extensions"]),
                         (40, 12, 28, 7))
        actual = [k for k in self.keys if k not in evidence.EXTRA]
        lines = [f'  app.{m.lower()}("{p}", async () => true);' for m, p in actual]
        # Test extraction on synthetic declarations only, never run a script.
        with patch.object(evidence, "API_LINES", ()), patch.object(evidence, "WEB_RANGES", ()):
            with patch.object(evidence, "saved_text", side_effect=["\n".join(lines), ""]):
                self.assertTrue(evidence.check_manifest(self.keys, Path("."))["saved_bundles_checked"])
            for bad in [lines[:-1], lines + lines[:1]]:
                with patch.object(evidence, "saved_text", side_effect=["\n".join(bad), ""]):
                    with self.assertRaises(ValueError):
                        evidence.check_manifest(self.keys, Path("."))

    def test_changed_method_or_path(self):
        for before, after in [
            (("GET", "/api/host"), ("POST", "/api/host")),
            (("GET", "/api/host"), ("GET", "/api/host/unknown")),
            (("POST", "/api/mihomo/add"), ("GET", "/api/mihomo/add")),
        ]:
            keys = self.keys.copy()
            keys[keys.index(before)] = after
            with self.subTest(after=after), self.assertRaises(ValueError):
                evidence.check_manifest(keys)

    def test_repeated_examples(self):
        with self.assertRaises(ValueError):
            panel.requests(self.table + "\n" + self.table)
        with self.assertRaises(ValueError):
            evidence.check_manifest(self.keys + self.keys[:1])

    def test_only_read_expected_bytes(self):
        data = b"fixture only"
        spec = ("stub.txt", len(data), hashlib.sha256(data).hexdigest())
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "stub.txt"
            with self.assertRaises(ValueError):
                evidence.saved_text(tmp, spec)
            path.write_bytes(data)
            self.assertEqual(evidence.saved_text(tmp, spec), data.decode())
            for bad in [data + b"!", data[:-1], data.upper()]:
                path.write_bytes(bad)
                with self.assertRaises(ValueError):
                    evidence.saved_text(tmp, spec)

    def test_field_positions(self):
        evidence.check_fields("state, failedStep", "state failedStep", 1)
        with self.assertRaises(ValueError):
            evidence.check_fields("state", "state failedStep", 1)


if __name__ == "__main__":
    unittest.main()
