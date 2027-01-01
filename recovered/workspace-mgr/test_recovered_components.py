import importlib.util
import pathlib
import tempfile
import unittest


ROOT = pathlib.Path(__file__).parent


def load(name):
    path = ROOT / name
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class RecoveredWorkspaceMgrTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.proxy = load("workspace-proxy.original.py")
        cls.egress = load("workspace-egress.original.py")

    def test_proxy_argument_boundaries(self):
        self.assertEqual(self.proxy.parse_listen("127.0.0.2:6771"), ("127.0.0.2", 6771))
        self.assertEqual(self.proxy.parse_target("10.200.1.2:6771"), ("10.200.1.2", 6771))
        for text in ("0.0.0.0:6771", "127.0.0.1:06771", "127.0.0.1:0"):
            with self.assertRaises(ValueError):
                self.proxy.parse_listen(text)
        with self.assertRaises(ValueError):
            self.proxy.parse_target("010.200.1.2:6771")

    def test_egress_config_and_health_boundaries(self):
        cfg = self.egress.Config("socks5", "198.51.100.10", 1080, "u", "p")
        self.assertEqual((cfg.kind, cfg.host, cfg.port, cfg.user, cfg.password),
                         ("socks5", "198.51.100.10", 1080, "u", "p"))
        with tempfile.NamedTemporaryFile("w", encoding="utf-8") as handle:
            handle.write("type=bad\nhost=198.51.100.10\nport=1080\n")
            handle.flush()
            with self.assertRaises(self.egress.ConfigError):
                self.egress.load_config(handle.name)
        health = self.egress.Health(clock=lambda: 100.0, wall=lambda: 200.0)
        health.probe_ok(12)
        self.assertTrue(health.ok)
        self.assertIn("egress ok=1 ms=12 at=200", health.status_text())
        self.assertTrue(health.allow())

    def test_egress_public_target_policy(self):
        self.assertTrue(self.egress.is_public_ipv4("1.1.1.1"))
        for ip in ("127.0.0.1", "10.0.0.1", "169.254.1.1", "192.168.1.1", "224.0.0.1"):
            self.assertFalse(self.egress.is_public_ipv4(ip), ip)


if __name__ == "__main__":
    unittest.main()
