# External executable sensor fail-safe

OpenLinkHub runs an external temperature executable when an automatic controller uses its profile. Existing profiles inherit a 2,000 ms timeout and 100% emergency PWM. In **Profiles**, set **Timeout (ms)** and **Emergency PWM (%)** on an External Executable profile and save. Valid settings are 100–10,000 ms and 20–100%. The profile's executable, fan curve and pump curve are preserved. In manual mode, the automatic sensor and curve do not control the channel.

The executable must exit successfully and write a single Celsius number above 0 and at most 150 to standard output. Output must fit within 256 bytes. Missing files, permission errors, failed starts, nonzero exits, timeouts, missing or malformed output, nonfinite numbers and out-of-range temperatures trigger the emergency state. The first reading is pending and uses the emergency setting until a valid reading arrives. An executable that reports its own fallback as an ordinary in-range temperature still follows the configured curve.

The controller requests emergency PWM directly. A valid sample restores a usable curve and the former Zero RPM preference. An invalid or empty curve keeps the channel in emergency mode. PWM pumps keep their device minimum. Cooling controllers with discrete pump modes use their performance mode when applicable. Motherboard headers controlled by BIOS remain under BIOS control.

An executable path has at most one asynchronous worker, shared across channels. Changing its timeout cannot overlap the old process. A stale cached sample is kept as history while an active channel waits for a new one. The speed loop can keep running while a process is outstanding. The executable runs without an implicit shell. On Linux, timeout cleanup kills its process group, and a bounded wait closes inherited output pipes. A task stuck in an uninterruptible kernel operation can take longer to reap, and a descendant that leaves the process group requires its own lifecycle management. The sampler does not start a second worker for the same key while the first is outstanding. [Go os/exec](https://pkg.go.dev/os/exec)

Controllers apply changes when their speed loop runs. The timeout bounds the external command, with the controller tick adding latency before the next PWM update. OpenLinkHub logs activation and recovery, retains the last valid value and timestamp, and reports the sensor state in Profiles. The Commander Duo dashboard shows the curve reference, measured RPM and the requested PWM. The controller's reply is separate from measurement of actual PWM or proof of continued airflow.

## Controller coverage

The shared sensor applies to Commander Duo, Commander Core, Commander Core XT, Commander Pro, iCUE LINK System Hub, supported motherboards, Elite, CONE, Hydro and Platinum. Each driver sends its own PWM or pump-mode command. The new cached per-channel cooling API supplies Commander Duo telemetry.

The software emergency path requires an active OpenLinkHub process and a reachable USB controller. A graceful Commander Duo stop requests the controller's hardware mode. An abrupt termination or USB unplug can prevent this handoff. Corsair documents Device Memory Mode cooling presets and alerts based on inputs attached to the controller. An actual crash or USB loss may behave differently depending on firmware, configuration, which link fails, and whether the controller still has power. The OpenLinkHub profile itself does not establish a firmware watchdog or a GPU-driven hardware curve. [Corsair Commander Duo guide](https://www.corsair.com/us/cf/explorer/diy-builder/accessories/corsair-commander-duo/)

## API

- `GET /api/temperatures/externalStatus/{profile}` returns the cached sensor status. Reading it never starts the executable.
- `PUT /api/temperatures/externalSettings` updates an existing External Executable profile. Send `profile`, `externalTimeoutMillis`, and `emergencyPwm`.
- `GET /api/cooling` returns the cached Commander Duo channels, including `rpm`, `profile`, `referenceCelsius`, `requestedPwm`, `commandAccepted` and `external` when available. `commandAccepted` describes the command reply. The dashboard fan labels use the existing device label editor.

The usual API authentication applies. With authentication disabled, writes and sensitive legacy GET routes such as backup are restricted to direct loopback administration. A configuration bound only to a LAN IP can serve telemetry and requires authentication to permit remote changes. Older profile files can omit the two fail-safe settings.
