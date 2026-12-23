# OpenLinkHub interface for Linux
An open-source Linux interface for iCUE LINK hubs and other Corsair AIOs and hubs.
Manage RGB lighting, fan speeds, system metrics, as well as keyboards, mice, and headsets via a web dashboard.

![Build](https://github.com/jurkovic-nikola/OpenLinkHub/actions/workflows/go.yml/badge.svg)
[![](https://dcbadge.limes.pink/api/server/https://discord.gg/mPHcasZRPy?style=flat)](https://discord.gg/mPHcasZRPy)

**Available in other languages:** [Portuguese (Brazil)](README-pt_BR.md)

## Standalone hardware dashboard

This branch adds a read-only Linux hardware dashboard that runs alongside the
original [OpenLinkHub](https://github.com/jurkovic-nikola/OpenLinkHub) service.
It samples local Linux telemetry and reads fan RPM and active profile names
from the original service's devices endpoint. It never opens the Commander
Duo HID interfaces. Fan control and profile configuration stay with the
original OpenLinkHub service. The sidebar links to its dashboard, Commander
Duo, Profiles and Settings pages.

- Per-socket CPU temperature and utilization on multi-socket systems.
- Multi-GPU monitoring, including headless AMD Instinct GPUs.
- GPU edge, hotspot and memory temperatures, where exposed by the driver.
- GPU utilization, VRAM, board power, power cap and PCIe speed and width.
- NVMe and SATA storage temperatures, including HDDs with exposed sensors.
- System RAM usage and Linux page cache.
- Corsair Commander Duo fan RPM and active profiles via OpenLinkHub.
- A compact read-only interface with automatic updates, temperature colors
  and utilization bars. Sensors unavailable on the system show as N/D.

### Multi-hardware dashboard – HP Z840

![Live multi-hardware dashboard on the HP Z840](docs/images/z840-dashboard.png)

Reference hardware:

- HP Z840 Workstation with Ubuntu Linux
- 2 × Intel Xeon E5-2699A v4
- 2 × AMD Instinct MI50 32GB
- NVIDIA NVS 310
- 512 GB RAM
- Corsair Commander Duo

The screenshot shows telemetry from the reference workstation. PCI and storage
identifiers are hidden. The NVIDIA NVS 310 exposes temperature on that
system, with gaps in utilization, VRAM and power telemetry under Nouveau.

### Install the standalone dashboard

Use Linux with a systemd user session, Go 1.26 or later, and an existing
OpenLinkHub service. From this branch, run the installer as your regular user:

```bash
cd standalone-dashboard
./install.sh
```

Open [the standalone dashboard](http://127.0.0.1:27004/). By default it
listens on loopback and reads the OpenLinkHub service at
`http://127.0.0.1:27003`. The user unit can start at login. The installer
builds the dashboard locally and operates on its own user unit.

### Configure addresses

If OpenLinkHub is bound to another interface, or to make the dashboard
reachable on your LAN, copy the example and edit both addresses as needed:

```bash
config_dir="${XDG_CONFIG_HOME:-$HOME/.config}/openlinkhub-dashboard"
mkdir -p "$config_dir"
cp dashboard.env.example "$config_dir/dashboard.env"
```

- `LISTEN_ADDRESS` is the dashboard bind address. An example LAN setting is
  `0.0.0.0:27004`. The dashboard exposes read-only telemetry without
  authentication, so expose it only to the intended network.
- `PPA_URL` is the origin of the installed OpenLinkHub service, such as
  `http://openlinkhub-host:27003`. Use a hostname or address reachable both
  by the dashboard process and by your browser. The sidebar uses that same
  origin for the management links.

Then restart the dashboard user unit:

```bash
systemctl --user restart OpenLinkHub-dashboard.service
```

### Remove the standalone dashboard

```bash
cd standalone-dashboard
./install.sh --remove
```

This removes the dashboard unit and binary. The user address configuration
remains available for a future reinstall. The original OpenLinkHub installation
and its fan profiles remain in place.

### Credits and license

The standalone dashboard builds on OpenLinkHub by Nikola Jurković and
contributors. It reuses the project theme, icons and telemetry code under
the repository's [GNU GPL license](LICENSE). See the
[standalone notices](standalone-dashboard/NOTICE) for asset attribution.

## Original OpenLinkHub

The feature list and installation instructions below describe the original
OpenLinkHub application that manages devices and fan profiles.

## Features

- Web-based UI accessible at `http://localhost:27003`
- Control AIO coolers, fans, hubs, pumps, LCDs and RGB lighting
- Manage keyboards, mice and headsets
- Support for DDR4 and DDR5 memory
- Custom fan profiles, temperature sensors and RGB editor
- If you need system tray menu - https://github.com/jurkovic-nikola/openlinkhub-tray
- XENEON EDGE App - https://github.com/jurkovic-nikola/openlinkhub-xeneon
- [Supported device list](docs/supported-devices.md)
- [SCUF Controller Audio Config](docs/scuf-controller.md)
- [KDE System Monitor Sensor Face](https://github.com/jurkovic-nikola/openlinkhub-sensorfaces)
- [Memory DDR4 / DDR5](docs/memory-configuration.md)
- [Motherboard PWM](docs/motherboard-pwm.md)
- [OpenRGB Integration](openrgb/README.md)
- [XENEON EDGE KDE](docs/xeneon-edge-kde.md)
- [Battery Integration](docs/battery-uhid.md)
- [uhwmon Integration](docs/uhwmon.md)
![Web UI](https://github.com/jurkovic-nikola/OpenLinkHub/blob/main/static/img/ui.png?raw=true)

## Info
- This project was created out of necessity to control fans and pumps on workstations after switching everything to Linux.
- I take no responsibility for this code at all. Use this at your own risk.
- Most of the devices are actually tested on live hardware.
- Take care and have fun!
- This project is not an official Corsair product.
## Installation (recommended)
```bash
curl -fsSL https://raw.githubusercontent.com/jurkovic-nikola/OpenLinkHub/main/remote-install.sh | bash
```
This script will:
- Create a system group named openlinkhub
- Add your current user to openlinkhub 
- Install OpenLinkHub in your home directory. 
- Create a user systemd service 
- Copy 99-openlinkhub.rules to /etc/udev/rules.d/ 
- Start the service after installation. 
- You can use this script for installation or upgrade purposes.
- Before running this script, uninstall any previously installed versions of OpenLinkHub

## Installation (automatic)
1. Download either .deb or .rpm package from the latest Release, depending on your Linux distribution
2. Open a terminal
3. Navigate to the folder where the package is downloaded
```bash
# Debian-Based (deb)
$ sudo apt install ./OpenLinkHub_?.?.?_amd64.deb 

# RPM-based (rpm)
$ sudo dnf install ./OpenLinkHub-?.?.?-1.x86_64.rpm
```

## Installation (PPA)
```bash
$ sudo add-apt-repository ppa:jurkovic-nikola/openlinkhub
$ sudo apt update
$ sudo apt-get install openlinkhub
```

## Installation (Copr)
```bash
$ sudo dnf copr enable jurkovic-nikola/OpenLinkHub
$ sudo dnf install OpenLinkHub
```

## Installation (manual)
### 1. Requirements
- libudev-dev
- usbutils
- libpipewire-dev
- pkg-config
- go 1.26.0 - https://go.dev/dl/
```bash
# Required packages (deb)
$ sudo apt-get install libudev-dev
$ sudo apt-get install usbutils
$ sudo apt-get install libpipewire-0.3-dev
$ sudo apt-get install pkg-config

# Required packages (rpm)
$ sudo dnf install libudev-devel
$ sudo dnf install usbutils
$ sudo dnf install pipewire-devel
$ sudo dnf install pkg-config
```
Or use the provided devcontainer in VScode. This is useful for immutable distributions.
### 2. Build & install
```bash
$ git clone https://github.com/jurkovic-nikola/OpenLinkHub.git
$ cd OpenLinkHub/
$ CGO_CFLAGS_ALLOW='-fno-strict-overflow' go build .
$ chmod +x install.sh
$ sudo ./install.sh
```

### 3. Installation from compiled build
```bash
# Download latest build from https://github.com/jurkovic-nikola/OpenLinkHub/releases/latest
$ wget "https://github.com/jurkovic-nikola/OpenLinkHub/releases/latest/download/OpenLinkHub_$(curl -s https://api.github.com/repos/jurkovic-nikola/OpenLinkHub/releases/latest | jq -r '.tag_name')_amd64.tar.gz"
$ tar xf OpenLinkHub_?.?.?_amd64.tar.gz
$ cd /home/$USER/OpenLinkHub/
$ chmod +x install.sh
$ sudo ./install.sh
```
### 4. Immutable distributions (Bazzite OS, SteamOS, etc...)
```bash
# Do not install RPM or DEB packages on immutable distributions, they will not work.
# This same procedure may be followed to update an existing installation.
# Download the latest tar.gz from the Release page, or use the following command to download the latest release.
$ wget "https://github.com/jurkovic-nikola/OpenLinkHub/releases/latest/download/OpenLinkHub_$(curl -s https://api.github.com/repos/jurkovic-nikola/OpenLinkHub/releases/latest | jq -r '.tag_name')_amd64.tar.gz"

# Extract the package to your home directory
$ tar xf OpenLinkHub_?.?.?_amd64.tar.gz -C /home/$USER/

# Go to the extract folder
$ cd /home/$USER/OpenLinkHub

# Make install-user-space.sh executable
$ chmod +x install-user-space.sh

# Run install-user-space.sh. Enter your password for sudo when asked to copy 99-openlinkhub.rules file
$ ./install-user-space.sh

# Restart 
$ systemctl reboot

# Check if service is running
$ systemctl status --user OpenLinkHub.service
```

### 5. Usage (non-immutable distributions)
```bash
sudo systemctl start OpenLinkHub.service
xdg-open http://127.0.0.1:27003
```

### 6. Configuration
`/opt/OpenLinkHub/config.json`
```json
{
  "debug": false,
  "listenPort": 27003,
  "listenAddress": "127.0.0.1",
  "cpuSensorChip": "k10temp",
  "manual": false,
  "frontend": true,
  "metrics": true,
  "resumeDelay": 15000,
  "memory": false,
  "memorySmBus": "i2c-0",
  "memoryType": 4,
  "exclude": [],
  "decodeMemorySku": true,
  "memorySku": "",
  "logFile": "",
  "logLevel": "info",
  "enhancementKits": [],
  "temperatureOffset": 0,
  "amdGpuIndex": 0,
  "amdsmiPath": "",
  "cpuTempFile": "",
  "graphProfiles": false,
  "ramTempViaHwmon": false,
  "nvidiaGpuIndex": [0],
  "defaultNvidiaGPU": 0,
  "enableGamepad": true,
  "enableMotherboard": false,
  "motherboardBiosOnExit": false,
  "appMonitor": false,
  "enableBatteryIntegration": false,
  "enableHwmon": false
}
```
- listenPort: HTTP server port.
- listenAddress: Address for HTTP server to listen on.
- cpuSensorChip: CPU sensor chip for temperature. `k10temp` or `zenpower` for AMD and `coretemp` for Intel
- manual: set to true if you want to use your own UI for device control. Setting this to true will disable temperature monitoring and automatic device speed adjustments.
- frontend: set to false if you do not need the WebUI console, and you are making your own UI app.
- metrics: enable or disable Prometheus metrics
- resumeDelay: amount of time in milliseconds for the program to reinitialize all devices after sleep / resume
- memory: Enable overview / control over the memory
- memorySmBus: i2c smbus sensor id
- memoryType: 4 for DDR4, 5 for DDR5
- exclude: list of device IDs in uint16 format to exclude from program control
- decodeMemorySku: set to false to manually define `memorySku` value.
- memorySku: Memory part number, e.g. (CMT64GX5M2B5600Z40)
- You can find the memory part number by running the following command: `sudo dmidecode -t memory | grep 'Part Number'`
- logFile: custom location for logging. Default is empty.
  - Defining `-` for logFile will send all logs to standard console output.
  - If you change the location of logging, make sure the application username has permission to write to that folder.
- logLevel: log level to log in console or file.
- enhancementKits: DDR4/DDR5 Light Enhancement Kits addresses.
- If your kit is installed in the first and third slot, the value would be: `"enhancementKits": [80,82],`. This value is a byte value converted from hexadecimal output in `i2cdetect`
  - When kits are used, you need to set `decodeMemorySku` to `false` and define `memorySku`
- temperatureOffset: Temperature offset for AMD Threadripper CPUs
- amdGpuIndex: GPU device index. You can find your GPU index via `amd-smi static --asic --json`
- amdsmiPath: Manual path to amd-smi binary (not recommended). A better way is to define `amd-smi` path in `$PATH` variable if missing.
- cpuTempFile: custom hwmon temperature input file, e.g. tempX_input. Use in combination with `cpuSensorChip`.
- graphProfiles: Setting this value to `true` will enable graph-based temperature profiles on `/temperature` endpoint and enable temperature interpolation.
- ramTempViaHwmon: Switch to true if you want to monitor RAM temperature via the hwmon system. With this option, you don't have to unload modules to get the temperature. (Require 6.11+ kernel)
- nvidiaGpuIndex: NVIDIA multi-gpu setup.
- defaultNvidiaGPU: default index of NVIDIA GPU, default is 0.
  - If you use vfio-pci/pass-through, you have to set it to -1 to avoid conflicts with NVIDIA modules.
- enableGamepad: Enable or disable Virtual Gamepad used for SCUF controllers.
- enableMotherboard: Enable control of motherboard PWM headers.
- motherboardBiosOnExit: Switch PWM headers to BIOS mode when program exits.
- appMonitor: Enable or disable Application Integration.
- enableBatteryIntegration: Enable or disable battery monitor via uhid and UPower
- enableHwmon: Enable or disable `uhwmon` integration. 

### 7. Progressive Web App (PWA) UI
The web UI supports installation as a progressive web app (PWA). With a supported browser, this allows the UI to appear as a standalone application.
Chromium-based browsers support PWAs; Firefox currently does not.
GNOME 'Web,' also known as 'Epiphany', is a good option for PWAs on GNOME systems.

## Uninstall
```bash
# Stop service
sudo systemctl stop OpenLinkHub.service

# Remove application directory
sudo rm -rf /opt/OpenLinkHub/

# Remove systemd file (file location can be found by running sudo systemctl status OpenLinkHub.service)
sudo rm /etc/systemd/system/OpenLinkHub.service
# or
sudo rm /usr/lib/systemd/system/OpenLinkHub.service

# Reload systemd
sudo systemctl daemon-reload

# Remove udev rules
sudo rm -f /etc/udev/rules.d/99-openlinkhub.rules
sudo rm -f /etc/udev/rules.d/98-corsair-memory.rules

# Reload udev
sudo udevadm control --reload-rules
sudo udevadm trigger
```
## Running in Docker
As an alternative, OpenLinkHub can be run in Docker, using the Dockerfile in this repository to build it locally. A configuration file has to be mounted to /opt/OpenLinkHub/config.json
```bash
$ docker build . -t openlinkhub
$ # To build a specific version, you can use the GIT_TAG build argument
$ docker build --build-arg GIT_TAG=0.1.3-beta -t openlinkhub .

$ docker run --privileged openlinkhub

# For WebUI access, networking is required
$ docker run --network host --privileged openlinkhub
```

## LCD
- LCD images / animations are located in `/opt/OpenLinkHub/database/lcd/images/`
## Dashboard
- Device Dashboard is accessible by browser via the link `http://127.0.0.1:27003/`
- Device Dashboard allows you to control your devices.
## RGB
- RGB configuration is located at `database/rgb/your-device-serial.json` file
- RGB can be configured via the RGB Editor in the Dashboard
## API
- OpenLinkHub ships with a built-in HTTP server for device overview and control.
- Documentation is available at [API Page](api/README.md)