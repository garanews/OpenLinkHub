"""Transaction checks used by the isolated deployment rehearsal."""
from pathlib import Path
import subprocess



SYSTEMCTL = "/usr/bin/systemctl"
PROPERTIES = (
    "ActiveState", "MainPID", "ControlPID", "Job", "ControlGroup", "Result",
    "ExecMainCode", "ExecMainStatus", "ExecStart", "WorkingDirectory", "DropInPaths", "InvocationID",
)
def run(argv, timeout=5, **kwargs):
    return subprocess.run(argv, capture_output=True, text=True, timeout=timeout, check=False, **kwargs)


def checked(argv, timeout=5):
    result = run(argv, timeout)
    if result.returncode:
        raise RuntimeError(f"{argv[0]} {result.returncode}: {result.stderr.strip()}")
    return result.stdout


class Unit:
    def __init__(self, name, user=False):
        self.name = name
        self.command = [SYSTEMCTL, "--no-ask-password"] + (["--user"] if user else [])

    def show(self):
        raw = checked([*self.command, "show", self.name, "--property=" + ",".join(PROPERTIES)])
        value = dict(line.split("=", 1) for line in raw.splitlines() if "=" in line)
        if any(key not in value for key in PROPERTIES):
            raise RuntimeError("Risposta systemd incompleta")
        return value

    def stop(self):
        return run([*self.command, "stop", self.name], 22)

    def start(self):
        checked([*self.command, "start", self.name], 35)


def quiescent(state, previous_group):
    if (state["ActiveState"] not in ("inactive", "failed") or
            state["MainPID"] != "0" or state["ControlPID"] != "0" or state["Job"]):
        return False
    for group in {previous_group, state["ControlGroup"]} - {""}:
        if not group.startswith("/") or ".." in Path(group).parts:
            raise RuntimeError("Cgroup systemd non valido")
        events = Path("/sys/fs/cgroup", group.lstrip("/"), "cgroup.events")
        try:
            if "populated 0" not in events.read_text().splitlines():
                return False
        except FileNotFoundError:
            continue
    return True


def stopped_cleanly(unit, record, crashing):
    before = unit.show()
    try:
        result = unit.stop()
        record("stop", exit=result.returncode, stderr=result.stderr.strip())
    except subprocess.TimeoutExpired:
        record("stop-timeout")
        raise RuntimeError("Timeout dello stop systemd")
    after = unit.show()
    record("stato-dopo-stop", **after)
    if crashing(before, after):
        raise RuntimeError("SIGSEGV del servizio uscente")
    if (result.returncode != 0 or not quiescent(after, before["ControlGroup"]) or
            after["ActiveState"] != "inactive" or after["Result"] != "success"):
        raise RuntimeError("Arresto del servizio uscente non pulito")
    return before["ControlGroup"]


def supervised_transfer(unit, record, crashing, verify_idle, apply, verify, recover):
    """Run the same transaction for production and the isolated systemd rehearsal."""
    try:
        old_group = stopped_cleanly(unit, record, crashing)
        verify_idle(old_group)
        apply()
        verify_idle(old_group)
        unit.start()
        record("avvio-candidato", **unit.show())
        verify()
    except (Exception, KeyboardInterrupt) as error:
        record("transizione-fallita", reason=str(error))
        try:
            recover()
        except (Exception, KeyboardInterrupt) as recovery_error:
            record("rollback-fallito", reason=str(recovery_error))
            raise RuntimeError(f"Passaggio fallito ({error}); recupero fallito ({recovery_error})") from recovery_error
        record("rollback-completato")
        raise RuntimeError(f"Passaggio interrotto, PPA ripristinato: {error}") from error
