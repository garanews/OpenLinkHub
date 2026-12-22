"use strict";

$(document).ready(function () {
    const hardware = document.getElementById("hardware-telemetry");
    const cooling = document.getElementById("cooling-telemetry");
    if (!hardware && !cooling) return;

    const celsius = (hardware ?? cooling).dataset.celsius === "true";
    const compact = hardware?.dataset.compact === "true";
    const format = new Intl.NumberFormat(undefined, {maximumFractionDigits: 1, minimumFractionDigits: 1});
    const rounded = new Intl.NumberFormat(undefined, {maximumFractionDigits: 1});
    const unavailable = "N/D";
    const temperature = value => value == null ? unavailable :
        `${format.format(celsius ? value : value * 9 / 5 + 32)} °${celsius ? "C" : "F"}`;
    const unit = (value, suffix) => value == null ? unavailable : `${rounded.format(value)} ${suffix}`;
    const gib = bytes => bytes == null ? unavailable : `${format.format(bytes / 2 ** 30)} GiB`;

    function element(tag, classes, text) {
        const node = document.createElement(tag);
        node.className = classes;
        if (text != null) node.textContent = text;
        return node;
    }

    function card(title, model, metrics, link) {
        const column = element("div", "col-sm-6 col-xl-3");
        const panel = element("div", "card system-card");
        const body = element("div", "card-body");
        const list = element("div", "settings-list");
        for (const [label, value, detail] of metrics) {
            if (value == null) continue;
            const row = element("div", "settings-row gap-2");
            const metric = element("span", "meta-value sentence-text text-end text-break", value);
            if (detail) metric.title = detail;
            row.append(element("span", "settings-label", label), metric);
            list.append(row);
        }
        panel.append(element("div", "card-header", title));
        if (model) body.append(element("div", "fw-semibold sentence-text mb-2", model));
        body.append(list);
        if (link) body.append(link);
        panel.append(body);
        column.append(panel);
        return column;
    }

    function cpuCard(cpu) {
        const configured = cpu.configuredCelsius == null ? null : temperature(cpu.configuredCelsius);
        return card(hardware.dataset.cpu || "CPU temperature", cpu.model, [
            ["Package ID", cpu.packageId],
            ["Package", temperature(cpu.packageCelsius)],
            ["Hottest core", temperature(cpu.maxCoreCelsius)],
            ["CPU load", compact ? null : unit(cpu.loadPercent, "%")],
            ["Tctl", cpu.tctlCelsius == null ? null : temperature(cpu.tctlCelsius)],
            ["Hottest CCD", cpu.maxCcdCelsius == null ? null : temperature(cpu.maxCcdCelsius)],
            ["Configured sensor", configured]
        ]);
    }

    function gpuCard(gpu) {
        const title = hardware.dataset.gpu || "GPU temperature";
        if (compact) return card(title, gpu.model, [
            ["PCI", gpu.pciAddress],
            ["Edge / core", temperature(gpu.coreCelsius)],
            ["Junction / hotspot", gpu.hotspotCelsius == null ? null : temperature(gpu.hotspotCelsius)]
        ]);
        const vram = gpu.vramUsedBytes == null && gpu.vramTotalBytes == null ? unavailable :
            `${gib(gpu.vramUsedBytes)} / ${gib(gpu.vramTotalBytes)}`;
        const link = [gpu.linkSpeed, gpu.linkWidth == null ? null : `×${gpu.linkWidth}`]
            .filter(Boolean).join(" ");
        return card(title, gpu.model, [
            ["PCI", gpu.pciAddress],
            ["Driver", gpu.driver || unavailable],
            ["Edge / core", temperature(gpu.coreCelsius)],
            ["Junction / hotspot", temperature(gpu.hotspotCelsius)],
            ["Memory", temperature(gpu.memoryCelsius)],
            ["GPU load", unit(gpu.loadPercent, "%")],
            ["VRAM used / total", vram],
            [gpu.powerLabel || "Power sensor", unit(gpu.powerWatts, "W")],
            ["Power cap", unit(gpu.powerCapWatts, "W")],
            ["PCIe link", link || unavailable],
            ["Measured fan speed", unit(gpu.fanRpm, "RPM")]
        ]);
    }

    function storageCard(disk) {
        const kinds = {nvme: "NVMe", "sata-ssd": "SATA SSD", hdd: "HDD"};
        return card(hardware.dataset.storage || "Storage", disk.model || disk.driver, [
            ["ID", compact ? null : disk.id],
            ["Type", compact ? null : (kinds[disk.kind] ?? unavailable)],
            ["Temperature", temperature(disk.celsius)]
        ]);
    }

    function ramCard(ram) {
        return card(hardware.dataset.ram || "RAM", null, [
            ["Total", gib(ram?.totalBytes)],
            ["Used", gib(ram?.usedBytes)],
            ["Available", gib(ram?.availableBytes)],
            ["Page cache", gib(ram?.pageCacheBytes)]
        ]);
    }

    function coolingCard(controller, channel) {
        const states = {ok: "OK", pending: "Waiting for reading", error: "Error"};
        const reading = channel.external;
        const link = element("a", "system-button secondary d-inline-flex mt-3 text-decoration-none", "Edit fan labels");
        link.href = "/device/" + encodeURIComponent(controller.serial);
        const label = cooling.dataset.labels === "true" && channel.label !== "Set Label" ? channel.label : null;
        return card(channel.name, controller.product, [
            ["Label", label || null],
            ["Measured speed", unit(channel.rpm, "RPM")],
            ["Profile", channel.profile || unavailable],
            ["Reference", temperature(channel.referenceCelsius)],
            ["Requested PWM", unit(channel.requestedPwm, "%")],
            ["Controller response", channel.commandAccepted === false ? "Unconfirmed" : null],
            ["External sensor", reading ? (states[reading.state] ?? unavailable) : null, reading?.failure],
            ["Last valid reading", reading ? temperature(reading.lastValidCelsius) : null,
                reading?.lastValidAt ? new Date(reading.lastValidAt).toLocaleString() : null],
            ["Fail-safe", reading ? (reading.failSafe ? "Active" : "Inactive") : null]
        ], link);
    }

    async function refresh(section, url, render) {
        const before = document.activeElement;
        const link = before?.closest("a");
        const focusedLink = section.contains(link) ? link.href : null;
        try {
            const response = await fetch(url, {cache: "no-store"});
            if (!response.ok) return;
            const {data} = await response.json();
            section.replaceChildren(...render(data));
            if (focusedLink && document.activeElement === document.body) {
                [...section.querySelectorAll("a")].find(node => node.href === focusedLink)?.focus({preventScroll: true});
            }
        } catch {
            // Retry when the service is available.
        } finally {
            setTimeout(() => refresh(section, url, render), 5000);
        }
    }

    if (hardware) refresh(hardware, "/api/hardware", data => {
        const cards = [];
        if (hardware.hasAttribute("data-cpu")) cards.push(...data.cpus.map(cpuCard));
        if (hardware.hasAttribute("data-gpu")) cards.push(...data.gpus.map(gpuCard));
        if (hardware.hasAttribute("data-storage")) cards.push(...data.storage.map(storageCard));
        if (hardware.hasAttribute("data-ram")) cards.push(ramCard(data.ram));
        return cards;
    });
    if (cooling) refresh(cooling, "/api/cooling", data =>
        data.flatMap(controller => controller.channels.map(channel => coolingCard(controller, channel))));
});
