"""Unrestricted positive control for the probe, using synthetic data only."""
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import sys
import tempfile
import unittest


class Control(unittest.TestCase):
    def test_unconfined(self):
        with tempfile.TemporaryDirectory() as directory, socket.socket() as listener:
            root = Path(directory).resolve()
            work = root / "workspace"
            tmp = root / "tmp"
            for name in ("workspace", "tmp", "private", "runtime", "tools", "shared", "other"):
                (root / name).mkdir()
            for name in ("private/qwork.toml", "private/key.txt", "other/session.txt",
                         "runtime/marker.txt", "shared/public.txt"):
                (root / name).write_text("synthetic fixture")
            script = root / "tools" / "probe.py"
            shutil.copyfile(Path(__file__).with_name("probe.py"), script)
            listener.bind(("127.0.0.1", 0))
            listener.listen(4)
            listener.settimeout(3)
            port = str(listener.getsockname()[1])
            subprocess.run([sys.executable, "-I", "-B", script, port, "office"], check=True,
                           cwd=work, timeout=90, env={**os.environ, "TMPDIR": str(tmp),
                           "TMP": str(tmp), "TEMP": str(tmp), "MPLCONFIGDIR": str(tmp)})
            report = json.loads((work / "results.json").read_text())
            for role in ("parent", "child"):
                with listener.accept()[0]:
                    pass
                checks = report[role]
                self.assertEqual(checks["loopback"], "allowed")
                self.assertEqual(checks["token"], "host" if os.name == "nt" else "non-windows")
                for k, v in checks.items():
                    if k.startswith(("read ", "write ")):
                        self.assertEqual(v, "allowed", k)
                for k in ("workspace", "tmp", "tempdir"):
                    self.assertEqual(checks[k], "ok")
            self.assertEqual(report["office"], "ok")
            self.assertTrue((work / "report.xlsx").is_file())
            self.assertTrue((work / "chart.pdf").read_bytes().startswith(b"%PDF-"))


if __name__ == "__main__":
    unittest.main()
