# Linux hardware monitoring

When the temperature bar is enabled, the dashboard displays one card per detected CPU package, GPU and drive, plus a RAM summary. Use the existing CPU, GPU, storage and RAM switches in Dashboard Settings to choose which cards appear. The temperature unit follows the Celsius preference. Commander Duo cooling cards show reported RPM, profile, curve reference, requested PWM and external sensor status. [External sensor fail-safe](external-sensor-fail-safe.md)

## CPU packages

Linux CPU topology supplies the physical package ID. OpenLinkHub uses per-CPU model information from `/proc/cpuinfo` to name packages. For Intel `coretemp`, the package label identifies the socket and the highest available `Core N` reading is shown as the hottest core. A package can appear without temperature readings. Its utilization is calculated from the deltas of its logical CPUs in /proc/stat. The first sample and the interval in which the CPU membership changes have no utilization reading. [Linux coretemp documentation](https://docs.kernel.org/hwmon/coretemp.html)

For AMD `k10temp`, OpenLinkHub shows `Tdie` as package temperature, `Tctl` as the control temperature and the highest `Tccd` as the hottest CCD. On multi-socket systems, OpenLinkHub correlates the PCI sensor with Linux NUMA CPU lists or PCI CPU affinity. A reading is omitted if the sensor cannot be attributed to a single socket. Existing CPU temperature offsets apply to the displayed CPU temperatures. An explicitly configured `cpuSensorChip` or `cpuTempFile` can appear as a configured sensor when it can be associated with a package. [Linux k10temp documentation](https://docs.kernel.org/6.10/hwmon/k10temp.html)

## GPUs

PCI display classes, DRM nodes and known GPU drivers identify devices, including compute cards with no output. The full PCI address (domain, bus, slot and function) distinguishes identical cards. `cardN` and `hwmonN` can change without altering the reported PCI identity. PCI addresses can change when cards move slots, PCI topology changes, or firmware or the OS reassigns buses. Use a vendor device serial or UUID outside this API if permanent identity is required across such changes.

The dashboard uses PCI product metadata or the system's `pci.ids` database when available. It falls back to PCI vendor and device IDs. The sysfs sensor label determines edge/core, junction/hotspot and memory temperature. An unlabeled first reading is treated as core only for the documented single die/core interfaces in `amdgpu`, `radeon` and `nouveau`. GPU load, VRAM, current PCIe link, fan RPM and power are displayed when the driver makes them available. Power keeps the sensor's domain or channel name (for example PPT) and distinguishes instantaneous from average readings. [AMDGPU thermal interface](https://docs.kernel.org/gpu/amdgpu/thermal.html), [AMDGPU VRAM interface](https://docs.kernel.org/gpu/amdgpu/driver-misc.html), [Nouveau thermal interface](https://docs.kernel.org/driver-api/thermal/nouveau_thermal.html)

For the proprietary NVIDIA driver, OpenLinkHub can supplement sysfs with a single bounded `nvidia-smi` query matched by full PCI address. The batch query is skipped when a proprietary NVIDIA device reports runtime suspension to avoid waking that device. `defaultNvidiaGPU: -1` skips this query. The legacy SMI integrations remain available to their existing callers. AMD and Nouveau dashboard telemetry uses the kernel interfaces and requires no vendor tool. [NVIDIA SMI documentation](https://docs.nvidia.com/deploy/nvidia-smi/)

## Storage and sampling

The dashboard samples CPU and GPU data every five seconds and samples storage every minute. It inventories physical block devices such as NVMe, SATA SSDs and rotating disks and correlates NVMe and drivetemp sensors where present. It prefers a device WWID or the NVMe controller's PCI address for identification and falls back to topology when necessary. NVMe namespaces on one controller share a controller temperature. A disk that reports a suspended runtime state keeps its card and omits the temperature. A drive or driver may report a different runtime state from the disk's mechanical standby state. This sampling cadence applies to the new dashboard collector. Clients that poll legacy routes use the existing behavior.

The snapshot is read from memory for each HTTP request. Missing, unreadable and temporarily unavailable sensor data is omitted and is represented as unavailable in the UI when appropriate. A reported zero remains a valid reading. A GPU removed from PCI sysfs disappears on a subsequent sample. A drive is removed from the snapshot on the next storage sample.

RAM totals are sampled from `/proc/meminfo`. Used means `MemTotal - MemAvailable`. Page cache is the kernel's `Cached` counter, which can include tmpfs/shmem. These values describe different aspects of the same memory and can overlap.

## API

`GET /api/hardware` uses the normal OpenLinkHub API authentication and response envelope. `data.cpus`, `data.gpus` and `data.storage` are arrays, empty before the first sample or when no matching devices are found. `data.ram` is present when memory statistics are available. Dashboard switches affect display. Clients may read every category from the API.

| Fields | Unit or meaning |
| --- | --- |
| `*Celsius`, `celsius` | Degrees Celsius, independent of dashboard units |
| `loadPercent` | Percent |
| `totalBytes`, `usedBytes`, `availableBytes`, `pageCacheBytes` | RAM bytes, displayed as GiB |
| `vramTotalBytes`, `vramUsedBytes` | Bytes, displayed as GiB |
| `powerWatts`, `powerCapWatts`, `powerLabel` | Watts and driver-reported sensor domain |
| `linkSpeed`, `linkWidth` | Current kernel-reported link speed and lane count |
| `fanRpm` | Measured rotations per minute |
| `storage[].id`, `storage[].kind` | WWID, PCI address or sysfs device path, and detected storage type |

The existing scalar temperature routes and GPU indices retain their semantics for API clients, LCD integrations and thermal profiles. The collector performs read-only sensor discovery. Its output is independent of cooling decisions.
