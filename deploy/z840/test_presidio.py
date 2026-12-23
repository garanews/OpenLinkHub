#!/usr/bin/python3
"""Exercise the transaction against disposable units in the user systemd manager."""
import contextlib
import json
import os
from pathlib import Path
import tempfile
import unittest
import uuid

from hid_guard import State, fuser_probe, identify
from presidio import Unit, checked, quiescent, run, supervised_transfer, SYSTEMCTL
from recupera_ppa import restore


FAKE = """import ctypes
import os
from pathlib import Path
import resource
import signal
import subprocess
import sys
import time

root, label = Path(sys.argv[1]), sys.argv[2]
resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
def stop(_signal, _frame):
    if (root / "segfault").exists():
        (root / "segfault").unlink()
        # Suppress the host core collector only for the crash. The ordinary
        # process must remain visible to the unprivileged procfs rehearsal.
        if ctypes.CDLL(None).prctl(4, 0, 0, 0, 0) != 0:
            sys.exit(43)
        signal.signal(signal.SIGSEGV, signal.SIG_DFL)
        os.kill(os.getpid(), signal.SIGSEGV)
    if not (root / "stuck").exists():
        sys.exit(0)

signal.signal(signal.SIGTERM, stop)
if (root / ("fail-" + label)).exists():
    sys.exit(42)
with (root / "fd1").open(), (root / "fd2").open():
    subprocess.run(["/usr/bin/systemd-notify", "--ready"], check=True)
    time.sleep(120)
"""


class PresidioTests(unittest.TestCase):
    def setUp(self):
        if os.getuid() == 0:
            self.skipTest("Il test deve usare il systemd utente senza privilegi")
        self.name = f"openlinkhub-hid-rehearsal-{uuid.uuid4().hex}.service"
        self.root = Path(tempfile.mkdtemp(prefix="openlinkhub-rehearsal-"))
        self.unit = Unit(self.name, user=True)
        self.manager = [SYSTEMCTL, "--user", "--no-ask-password"]
        runtime = Path(os.environ["XDG_RUNTIME_DIR"]) / "systemd/user"
        runtime.mkdir(parents=True, exist_ok=True)
        self.unitfile = runtime / self.name
        self.drop = runtime / (self.name + ".d") / "90-candidate.conf"
        self.nodes = {}
        for file in ("fd1", "fd2"):
            node = self.root / file
            node.touch()
            self.nodes[node] = identify(node)
        self.fake = self.root / "fake.py"
        self.fake.write_text(FAKE)
        self.events = []
        self.failure_probe = False
        self.addCleanup(self.cleanup_unit)
        self.addCleanup(lambda: print(
            f"  unità {self.name} evidenza {self.root} transizioni={[k for k, _ in self.events]}",
            flush=True))

    def cleanup_unit(self):
        for flag in ("stuck", "segfault"):
            (self.root / flag).unlink(missing_ok=True)
        run([*self.manager, "stop", self.name], timeout=6)
        journal = run(["/usr/bin/journalctl", "--user", "-u", self.name, "--no-pager", "-o", "short-iso"])
        (self.root / "systemd.log").write_text(journal.stdout)
        run([*self.manager, "reset-failed", self.name])
        self.drop.unlink(missing_ok=True)
        with contextlib.suppress(FileNotFoundError):
            self.drop.parent.rmdir()
        self.unitfile.unlink(missing_ok=True)
        checked([*self.manager, "daemon-reload"])

    def start_fixture(self, stop_failure=False):
        stop = "ExecStop=/usr/bin/false\n" if stop_failure else ""
        self.unitfile.write_text(
            f"[Service]\nType=notify\nNotifyAccess=all\nRestart=no\n"
            f"TimeoutStartSec=3s\nTimeoutStopSec=450ms\nLimitCORE=0\n"
            f"ExecStart=/usr/bin/python3 {self.fake} {self.root} ppa\n{stop}"
        )
        checked([*self.manager, "daemon-reload"])
        self.unit.start()
        self.assertEqual(self.unit.show()["ActiveState"], "active")

    def record(self, event, **values):
        self.events.append((event, values))
        with (self.root / "transition.jsonl").open("a") as out:
            print(json.dumps({"event": event, **values}), file=out)

    def crashes(self, _before, after):
        return after["ExecMainCode"] in ("2", "3") and after["ExecMainStatus"] == "11"

    def idle(self, group):
        self.assertTrue(quiescent(self.unit.show(), group))
        nodes = {self.root / "missing": ("file", 0, 0)} if self.failure_probe else self.nodes
        state, detail = fuser_probe(nodes)
        self.record("probe", state=state.value, detail=detail)
        if state is not State.FREE:
            raise RuntimeError(f"probe {state.value}")

    def apply(self):
        self.drop.parent.mkdir()
        self.drop.write_text(f"[Service]\nExecStart=\nExecStart=/usr/bin/python3 {self.fake} {self.root} candidate\n")
        checked([*self.manager, "daemon-reload"])

    def verify(self):
        state = self.unit.show()
        self.assertEqual(state["ActiveState"], "active")
        self.assertIn(" candidate ", state["ExecStart"])

    def recover(self):
        def original(state):
            self.assertIn(" ppa ", state["ExecStart"])
            self.assertFalse(state["DropInPaths"])

        def healthy(pid, nodes):
            from hid_guard import proc_owners
            self.assertEqual(proc_owners(nodes, user_only=True), {pid})
        restore(self.manager, self.name, self.drop, self.root,
                lambda: self.nodes, original, healthy, user_only=True)

    def transfer(self):
        supervised_transfer(self.unit, self.record, self.crashes, self.idle,
                            self.apply, self.verify, self.recover)

    def test_clean_stop_and_candidate_start(self):
        self.start_fixture()
        self.transfer()
        self.verify()
        self.assertTrue(self.drop.is_file())

    def test_stop_failure_and_independent_recovery(self):
        self.start_fixture(stop_failure=True)
        with self.assertRaisesRegex(RuntimeError, r"ripristinato.*non pulito"):
            self.transfer()
        self.assertEqual(self.unit.show()["ActiveState"], "active")

    def test_stop_timeout(self):
        self.start_fixture()
        (self.root / "stuck").touch()
        with self.assertRaisesRegex(RuntimeError, r"ripristinato.*non pulito"):
            self.transfer()
        self.assertTrue(any(event == "stato-dopo-stop" and values["Result"] == "timeout"
                            for event, values in self.events))

    def test_systemctl_client_timeout(self):
        self.start_fixture()
        self.unit.stop = lambda: run([*self.manager, "stop", self.name], timeout=0.0001)
        with self.assertRaisesRegex(RuntimeError, r"ripristinato.*Timeout"):
            self.transfer()
        self.assertIn("stop-timeout", [event for event, _ in self.events])

    def test_sigsegv_and_recovery(self):
        self.start_fixture()
        (self.root / "segfault").touch()
        with self.assertRaisesRegex(RuntimeError, r"ripristinato.*SIGSEGV"):
            self.transfer()
        self.assertEqual(self.unit.show()["ActiveState"], "active")
        self.assertTrue(any(values.get("ExecMainStatus") == "11" for _, values in self.events))

    def test_busy_resource_blocks_both_starts(self):
        self.start_fixture()
        with (self.root / "fd1").open():
            with self.assertRaisesRegex(RuntimeError, r"occupata.*recupero fallito"):
                self.transfer()
            self.assertNotEqual(self.unit.show()["ActiveState"], "active")
        self.recover()
        self.assertEqual(self.unit.show()["ActiveState"], "active")

    def test_probe_error_does_not_prevent_recovery(self):
        self.start_fixture()
        self.failure_probe = True
        with self.assertRaisesRegex(RuntimeError, r"ripristinato.*probe errore"):
            self.transfer()
        self.assertEqual(self.unit.show()["ActiveState"], "active")

    def test_candidate_start_failure_and_automatic_rollback(self):
        self.start_fixture()
        (self.root / "fail-candidate").touch()
        with self.assertRaisesRegex(RuntimeError, "PPA ripristinato"):
            self.transfer()
        self.assertFalse(self.drop.exists())
        self.assertTrue((self.root / "candidate-drop-in.saved").is_file())
        self.assertEqual(self.unit.show()["ActiveState"], "active")

    def test_rollback_error_does_not_report_success(self):
        self.start_fixture()
        (self.root / "fail-candidate").touch()
        (self.root / "fail-ppa").touch()
        with self.assertRaisesRegex(RuntimeError, "recupero fallito"):
            self.transfer()
        self.assertFalse(self.drop.exists())
        self.assertNotEqual(self.unit.show()["ActiveState"], "active")


if __name__ == "__main__":
    unittest.main(verbosity=2)
