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
        cls.xfer = load("xfer-server.original.py")
        cls.xrdp = load("xrdp-front.original.py")
        try:
            cls.owner = load("ws-home-owner.original.py")
        except ModuleNotFoundError:
            # The original helper imports the POSIX-only pwd module. Its
            # source is still archived and the portable tests cover its pure
            # boundaries on Linux.
            cls.owner = None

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

    def test_xfer_and_xrdp_input_boundaries(self):
        self.assertTrue(self.xfer.valid_name("报告.txt"))
        for name in (".hidden", "bad/name", " trailing", "bad.", ""):
            self.assertFalse(self.xfer.valid_name(name), name)
        self.assertEqual(self.xfer.decode_name("%E6%8A%A5%E5%91%8A.txt"), "报告.txt")
        with self.assertRaises(self.xfer.XferError) as failure:
            self.xfer.parse_request("put only-two", self.xfer.Limits)
        self.assertEqual(failure.exception.code, "bad-request")
        self.assertEqual(self.xfer.parse_request("ls in", self.xfer.Limits), ("ls", ["in"]))
        self.assertTrue(self.xrdp._valid_ip("10.200.7.2"))
        self.assertFalse(self.xrdp._valid_ip("10.200.8.2"))
        self.assertTrue(self.xrdp._valid_config("/run/credentials/ws03-xrdp.service/xrdp.ini"))
        self.assertFalse(self.xrdp._valid_config("/tmp/xrdp.ini"))

    @unittest.skipUnless(__import__("os").name == "posix", "ws-home-owner is POSIX-only")
    def test_home_owner_stats_are_deterministic(self):
        stats = self.owner.Stats()
        stats.fixed = 2
        stats.skipped_links = 1
        stats.errors = 3
        self.assertEqual(stats.as_dict(), {"fixed": 2, "skippedHardlinks": 1, "errors": 3})


if __name__ == "__main__":
    unittest.main()
