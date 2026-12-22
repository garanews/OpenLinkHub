"use strict";

$(document).ready(function () {
    const container = document.getElementById("hardware-telemetry");
    if (!container) return;

    const celsius = container.dataset.celsius === "true";
    const format = new Intl.NumberFormat(undefined, {maximumFractionDigits: 1, minimumFractionDigits: 1});
    const temperature = value => value == null ? null :
        `${format.format(celsius ? value : value * 9 / 5 + 32)} °${celsius ? "C" : "F"}`;
    const unit = (value, suffix) => value == null ? null : `${value} ${suffix}`;
    const gib = bytes => bytes == null ? null : `${format.format(bytes / 2 ** 30)} GiB`;

    function element(tag, classes, text) {
        const node = document.createElement(tag);
        node.className = classes;
        if (text != null) node.textContent = text;
        return node;
    }

    function card(title, model, metrics) {
        const column = element("div", "col-sm-6 col-xl-3");
        const panel = element("div", "card system-card");
        const body = element("div", "card-body");
        const list = element("div", "settings-list");
        for (const [label, value] of metrics) {
            if (value == null) continue;
            const row = element("div", "settings-row gap-2");
            row.append(element("span", "settings-label", label), element("span", "meta-value sentence-text text-end", value));
            list.append(row);
        }
        panel.append(element("div", "card-header", title));
        if (model) body.append(element("div", "fw-semibold sentence-text mb-2", model));
        body.append(list);
        panel.append(body);
        column.append(panel);
        return column;
    }

    function cpuCard(cpu) {
        const hasTemperature = [cpu.packageCelsius, cpu.maxCoreCelsius, cpu.tctlCelsius,
            cpu.maxCcdCelsius, cpu.configuredCelsius].some(value => value != null);
        return card(container.dataset.cpu || "CPU temperature", cpu.model, [
            ["Package ID", cpu.packageId],
            ["Package", temperature(cpu.packageCelsius)],
            ["Hottest core", temperature(cpu.maxCoreCelsius)],
            ["Tctl", temperature(cpu.tctlCelsius)],
            ["Hottest CCD", temperature(cpu.maxCcdCelsius)],
            ["Configured sensor", temperature(cpu.configuredCelsius)],
            ["Temperature", hasTemperature ? null : "N/A"]
        ]);
    }

    function gpuCard(gpu) {
        const hasTemperature = [gpu.coreCelsius, gpu.hotspotCelsius, gpu.memoryCelsius]
            .some(value => value != null);
        let vram = gib(gpu.vramUsedBytes ?? gpu.vramTotalBytes);
        let vramLabel = gpu.vramUsedBytes != null ? "VRAM used" : "VRAM total";
        if (gpu.vramUsedBytes != null && gpu.vramTotalBytes != null) {
            vram = `${gib(gpu.vramUsedBytes)} / ${gib(gpu.vramTotalBytes)}`;
            vramLabel = "VRAM used / total";
        }
        const link = [gpu.linkSpeed, gpu.linkWidth == null ? null : `×${gpu.linkWidth}`]
            .filter(Boolean).join(" ");
        return card(container.dataset.gpu || "GPU temperature", gpu.model, [
            ["PCI", gpu.pciAddress],
            ["Driver", gpu.driver],
            ["Edge / core", temperature(gpu.coreCelsius)],
            ["Junction / hotspot", temperature(gpu.hotspotCelsius)],
            ["Memory", temperature(gpu.memoryCelsius)],
            ["Temperature", hasTemperature ? null : "N/A"],
            ["GPU load", unit(gpu.loadPercent, "%")],
            [vramLabel, vram],
            [gpu.powerLabel || "Power sensor", unit(gpu.powerWatts, "W")],
            ["Power cap", unit(gpu.powerCapWatts, "W")],
            ["PCIe link", link || null],
            ["Measured fan speed", unit(gpu.fanRpm, "RPM")]
        ]);
    }

    function storageCard(disk) {
        return card(container.dataset.storage || "Storage temperature", disk.model || disk.driver, [
            ["Temperature", temperature(disk.celsius) ?? "N/A"]
        ]);
    }

    async function refresh() {
        try {
            const response = await fetch("/api/hardware", {cache: "no-store"});
            if (!response.ok) return;
            const {data} = await response.json();
            const cards = [];
            if (container.hasAttribute("data-cpu")) cards.push(...data.cpus.map(cpuCard));
            if (container.hasAttribute("data-gpu")) cards.push(...data.gpus.map(gpuCard));
            if (container.hasAttribute("data-storage")) cards.push(...data.storage.map(storageCard));
            container.replaceChildren(...cards);
        } catch {
            // The service may be restarting. Retry on the next refresh.
        } finally {
            setTimeout(refresh, 5000);
        }
    }

    refresh();
});
