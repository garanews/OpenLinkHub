# Deployment and rollback rehearsal

The experimental branch contains an isolated systemd rehearsal for validating
the stop and rollback checks. Run it as a regular Linux user with an active
systemd user manager:

```bash
PYTHONDONTWRITEBYTECODE=1 python3 deploy/z840/test_presidio.py
```

The tests use disposable user units and regular files in place of HID devices.
They cover successful and failed stops, timeouts, an unexpected signal,
resource ownership conflicts, candidate startup failure, and rollback outcomes.
The independent rollback code verifies the tracked process and resource
ownership through procfs instead of relying on the candidate probe.

The rehearsal does not access the real controller or start or stop the
installed OpenLinkHub service. These tests do not qualify hardware cooling.
Site-specific privileged installation scripts, evidence and configuration are
kept outside this public branch.
