#!/usr/bin/env bash
# Install or remove the separate dashboard for the current systemd user.
set -euo pipefail

if (( EUID == 0 )); then
    echo 'Run this script as your regular user.' >&2
    exit 1
fi

source_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
config_dir=${XDG_CONFIG_HOME:-"$HOME/.config"}
unit=OpenLinkHub-dashboard.service
unit_path="$config_dir/systemd/user/$unit"
binary="$HOME/.local/lib/openlinkhub-dashboard/openlinkhub-dashboard"

if [[ ${1:-} == --remove && $# == 1 ]]; then
    if [[ -f "$unit_path" ]]; then
        systemctl --user disable --now "$unit"
        unlink "$unit_path"
        systemctl --user daemon-reload
    fi
    if [[ -f "$binary" ]]; then
        unlink "$binary"
    fi
    exit 0
fi
if (( $# != 0 )); then
    echo 'Usage: install.sh [--remove]' >&2
    exit 2
fi

install -d "$(dirname -- "$binary")" "$(dirname -- "$unit_path")"
candidate=$(mktemp "$(dirname -- "$binary")/.openlinkhub-dashboard.XXXXXXXX")
trap 'if [[ -f "$candidate" ]]; then unlink "$candidate"; fi' EXIT
(cd "$source_dir" && CGO_ENABLED=0 go build -trimpath -o "$candidate" .)
chmod 0755 "$candidate"
mv -T -- "$candidate" "$binary"
install -m 0644 "$source_dir/$unit" "$unit_path"
systemctl --user daemon-reload
systemctl --user enable "$unit"
systemctl --user restart "$unit"
systemctl --user --no-pager status "$unit"
