"""Independent rollback checks used by the isolated systemd rehearsal."""
import datetime
import json
from pathlib import Path
import subprocess
import sys
import time

from hid_guard import proc_owners


def restore(manager, unit, drop, evidence, locate_nodes, original, health, user_only=False):
    """Stop, verify no owner, restore the original unit, and verify recovery."""
    def record(event, **details):
        entry = json.dumps({"time": datetime.datetime.now().astimezone().isoformat(),
                            "event": event, **details})
        try:
            with (evidence / "rollback.jsonl").open("a") as out:
                print(entry, file=out)
        except OSError as error:
            print(f"Registro non scrivibile ({error}): {entry}", file=sys.stderr, flush=True)

    def call(*args, timeout=5, required=True):
        result = subprocess.run([*manager, *args], text=True, capture_output=True,
                                timeout=timeout, check=False)
        if required and result.returncode:
            raise RuntimeError(f"systemd {args}: {result.stderr.strip()}")
        return result

    def show(*properties):
        raw = call("show", unit, "--property=" + ",".join(properties)).stdout
        report = dict(line.split("=", 1) for line in raw.splitlines() if "=" in line)
        if any(name not in report for name in properties):
            raise RuntimeError("Risposta systemd incompleta durante il rollback")
        return report

    def idle(old_group):
        state = show("ActiveState", "Job", "MainPID", "ControlPID", "ControlGroup")
        if state["ActiveState"] not in ("inactive", "failed") or state["Job"]:
            raise RuntimeError(f"Unità o job ancora attivo: {state}")
        if (state["MainPID"], state["ControlPID"]) != ("0", "0"):
            raise RuntimeError(f"PID systemd ancora presente: {state}")
        for group in {old_group, state["ControlGroup"]} - {""}:
            if not group.startswith("/") or ".." in Path(group).parts:
                raise RuntimeError("Cgroup systemd non valido")
            events = Path("/sys/fs/cgroup", group.lstrip("/"), "cgroup.events")
            try:
                contents = events.read_text().splitlines()
            except FileNotFoundError:
                continue
            if "populated 0" not in contents:
                raise RuntimeError(f"Cgroup ancora popolato: {group}")
        nodes = locate_nodes()
        pids = proc_owners(nodes, user_only=user_only)
        record("proprietari-proc", nodes=list(map(str, nodes)), pids=sorted(pids))
        if pids:
            raise RuntimeError(f"Uno o più nodi sono ancora occupati: {sorted(pids)}")
        return nodes

    try:
        initial = show("ActiveState", "ControlGroup", "InvocationID", "MainPID")
        record("rollback-inizio", **initial)
        try:
            stopped = call("stop", unit, timeout=22, required=False)
            record("rollback-stop", exit=stopped.returncode, stderr=stopped.stderr.strip())
        except subprocess.TimeoutExpired:
            record("rollback-stop-timeout")
        # A non-zero exit or a systemctl client timeout is not proof of death.
        # Only the following independent checks permit an eventual restart.
        nodes = idle(initial["ControlGroup"])
        if drop.is_symlink():
            raise RuntimeError("Drop-in inatteso (symlink)")
        if drop.exists():
            archived = evidence / "candidate-drop-in.saved"
            try:
                with archived.open("xb") as out:
                    out.write(drop.read_bytes())
                drop.unlink()
            except OSError:
                # Retain the drop-in on its own filesystem if the evidence
                # directory cannot accept a copy during emergency recovery.
                fallback = drop.with_name(f"{drop.name}.{time.time_ns()}.disabled")
                drop.rename(fallback)
                record("drop-in-archiviato-in-place", path=str(fallback))
        call("daemon-reload", timeout=12)
        restored = show("ExecStart", "WorkingDirectory", "DropInPaths")
        original(restored)
        if idle(initial["ControlGroup"]) != nodes:
            raise RuntimeError("Nodi HID cambiati nel corso del rollback")
        call("start", unit, timeout=35)
        final = show("MainPID", "ActiveState", "ExecStart", "WorkingDirectory", "DropInPaths")
        original(final)
        if final["ActiveState"] != "active" or not final["MainPID"].isdecimal() or int(final["MainPID"]) == 0:
            raise RuntimeError(f"PPA non attivo dopo il rollback: {final}")
        health(int(final["MainPID"]), nodes)
        record("ppa-verificato", **final)
    except Exception as error:
        record("errore-rollback", reason=str(error))
        raise
