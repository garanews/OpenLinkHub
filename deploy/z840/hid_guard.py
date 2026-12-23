"""Read-only checks for the Commander Duo and for the deployment rehearsal."""
from enum import Enum
import os
from pathlib import Path
import stat
import subprocess
import tempfile


class State(Enum):
    FREE = "libera"
    BUSY = "occupata"
    ERROR = "errore"


FUSER = "/usr/bin/fuser"
LOCK = Path("/run/lock/openlinkhub-z840.lock")


def identify(path):
    info = path.stat()
    if stat.S_ISCHR(info.st_mode):
        return "char", info.st_rdev
    return "file", info.st_dev, info.st_ino


def commander_duo():
    controllers = {}
    for entry in Path("/sys/class/hidraw").glob("hidraw*"):
        target = (entry / "device").resolve(strict=True)
        for parent in target.parents:
            vendor = parent / "idVendor"
            if not vendor.exists():
                continue
            if (vendor.read_text().strip() == "1b1c" and
                    (parent / "idProduct").read_text().strip() == "0c56"):
                node = Path("/dev") / entry.name
                identity = identify(node)
                major, minor = map(int, (entry / "dev").read_text().split(":"))
                if identity != ("char", os.makedev(major, minor)):
                    raise RuntimeError(f"Nodo HID diverso da sysfs: {node}")
                controllers.setdefault(parent, {})[node] = identity
            break
    if len(controllers) != 1 or len(nodes := next(iter(controllers.values()))) != 2:
        raise RuntimeError("Attesi due nodi HID di un solo Commander Duo")
    return nodes


def fuser_probe(nodes):
    try:
        if not nodes or any(identify(path) != identity for path, identity in nodes.items()):
            return State.ERROR, "identità prima del controllo"
        result = subprocess.run([FUSER, "-v", *map(str, nodes)], text=True,
                                capture_output=True, timeout=4, check=False,
                                env={**os.environ, "LC_ALL": "C"})
        detail = f"exit={result.returncode} stdout={result.stdout.strip()!r} stderr={result.stderr.strip()!r}"
        if any(identify(path) != identity for path, identity in nodes.items()):
            return State.ERROR, "identità cambiata durante fuser"
        if result.returncode == 0 and result.stdout.split() and all(
                pid.isdecimal() for pid in result.stdout.split()):
            return State.BUSY, detail
        if result.returncode == 1 and not (result.stdout.strip() or result.stderr.strip()):
            return State.FREE, detail
        return State.ERROR, detail
    except (OSError, subprocess.SubprocessError) as error:
        return State.ERROR, str(error)


def preflight_fuser():
    with tempfile.TemporaryDirectory(prefix="olh-fuser-") as work:
        path = Path(work) / "probe"
        path.touch()
        nodes = {path: identify(path)}
        for expected, hold in ((State.FREE, False), (State.BUSY, True)):
            if hold:
                with path.open():
                    state, detail = fuser_probe(nodes)
            else:
                state, detail = fuser_probe(nodes)
            if state is not expected:
                raise RuntimeError(f"Autoverifica fuser {expected.value}: {state.value} {detail}")
        path.unlink()
        state, detail = fuser_probe(nodes)
        if state is not State.ERROR:
            raise RuntimeError(f"Autoverifica fuser su risorsa mancante: {state.value} {detail}")


def proc_owners(nodes, user_only=False):
    """Independently match device numbers to open file descriptors."""
    if not nodes or any(identify(path) != identity for path, identity in nodes.items()):
        raise RuntimeError("Nodi cambiati prima della scansione /proc")
    identities = set(nodes.values())
    owners = set()
    for process in Path("/proc").iterdir():
        if not process.name.isdecimal():
            continue
        try:
            if user_only and process.stat().st_uid != os.getuid():
                continue
            for descriptor in (process / "fd").iterdir():
                try:
                    if identify(descriptor) in identities:
                        owners.add(int(process.name))
                except (FileNotFoundError, ProcessLookupError):
                    continue
        except (FileNotFoundError, ProcessLookupError):
            continue
        except PermissionError as error:
            # Kernel tasks may exist without accessible user-space descriptors.
            if not user_only:
                raise RuntimeError(f"Scansione /proc incompleta sul PID {process.name}") from error
    if any(identify(path) != identity for path, identity in nodes.items()):
        raise RuntimeError("Nodi cambiati durante la scansione /proc")
    return owners
