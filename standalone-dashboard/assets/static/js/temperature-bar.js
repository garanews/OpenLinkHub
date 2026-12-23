"use strict";

const hardware = document.getElementById("hardware-telemetry");
const system = document.getElementById("system-telemetry");
const graphics = document.getElementById("gpu-telemetry");
const storage = document.getElementById("storage-telemetry");
const cooling = document.getElementById("cooling-telemetry");
const hardwareUpdated = document.getElementById("hardware-updated");
const coolingStatus = document.getElementById("cooling-status");
const controllerLink = document.getElementById("ppa-commander-duo");
const ppaDashboard = controllerLink?.href;
const celsius = hardware?.dataset.celsius !== "false";
const decimal = new Intl.NumberFormat("it-IT", { minimumFractionDigits: 1, maximumFractionDigits: 1 });
const integer = new Intl.NumberFormat("it-IT", { maximumFractionDigits: 0 });
const clock = new Intl.DateTimeFormat("it-IT", { timeStyle: "medium" });
const unavailable = "N/D";

function element(tag, classes, text) {
    const node = document.createElement(tag);
    node.className = classes;
    if (text != null) node.textContent = text;
    return node;
}

function thermalClass(value) {
    if (!Number.isFinite(value)) return "thermal-missing";
    if (value >= 75) return "thermal-hot";
    if (value >= 55) return "thermal-warm";
    if (value < 30) return "thermal-cool";
    return "thermal-normal";
}

function temperature(value) {
    if (!Number.isFinite(value)) return unavailable;
    return celsius ? `${decimal.format(value)} °C` : `${decimal.format(value * 9 / 5 + 32)} °F`;
}

function unit(value, suffix) {
    return Number.isFinite(value) ? `${integer.format(value)} ${suffix}` : unavailable;
}

function gib(bytes) {
    return Number.isFinite(bytes) ? `${decimal.format(bytes / 2 ** 30)} GiB` : unavailable;
}

function ratio(used, total) {
    return Number.isFinite(used) && Number.isFinite(total) && total > 0 ? 100 * used / total : null;
}

function card(title, meta, ...content) {
    const panel = element("article", "card system-card telemetry-card");
    const header = element("div", "card-header");
    header.append(element("span", "telemetry-card-title", title), element("span", "telemetry-card-meta", meta));
    const body = element("div", "card-body");
    body.append(...content);
    panel.append(header, body);
    return panel;
}

function valueBlock(value, caption, classes) {
    const block = element("div", "telemetry-primary");
    block.append(element("div", classes, value), element("div", "telemetry-caption", caption));
    return block;
}

function hero(value, caption, tone, side) {
    const node = element("div", "telemetry-hero");
    node.append(valueBlock(value, caption, `telemetry-value ${tone}`));
    if (side) node.append(side);
    return node;
}

function sensorReadings(entries) {
    const readings = element("div", "telemetry-secondary");
    for (const [label, value] of entries) {
        const node = valueBlock(temperature(value), label, `telemetry-secondary-value ${thermalClass(value)}`);
        node.classList.add("telemetry-secondary-item");
        readings.append(node);
    }
    return readings;
}

function detailStrip(entries) {
    const details = element("div", "telemetry-details");
    for (const [label, value] of entries) {
        const detail = element("span", "telemetry-detail");
        detail.append(element("span", "telemetry-detail-label", label),
            element("span", "telemetry-detail-value", value));
        details.append(detail);
    }
    return details;
}

function usageMeter(label, value, display, name) {
    const row = element("div", "telemetry-usage-row");
    const legend = element("div", "telemetry-usage-label");
    legend.append(element("span", "", label), element("span", "telemetry-usage-value", display));
    row.append(legend);
    if (Number.isFinite(value) && value >= 0) {
        const progress = element("progress", "telemetry-meter");
        progress.max = 100;
        progress.value = Math.min(value, 100);
        progress.setAttribute("aria-label", `${name} · ${label}`);
        row.append(progress);
    } else {
        const missing = element("span", "telemetry-meter");
        missing.setAttribute("aria-hidden", "true");
        row.append(missing);
    }
    return row;
}

function usageGroup(...meters) {
    const group = element("div", "telemetry-usage");
    group.append(...meters);
    return group;
}

function cpuCard(cpu) {
    const name = `CPU ${cpu.packageId}`;
    const model = cpu.model?.replace("Intel(R) Xeon(R) CPU ", "Intel Xeon ") || name;
    return card(model, `Socket ${cpu.packageId}`,
        hero(temperature(cpu.packageCelsius), "Package", thermalClass(cpu.packageCelsius),
            sensorReadings([["Core più caldo", cpu.maxCoreCelsius]])),
        usageGroup(usageMeter("Utilizzo CPU", cpu.loadPercent, unit(cpu.loadPercent, "%"), name)));
}

function gpuCard(gpu) {
    const link = [gpu.linkSpeed?.replace(" PCIe", ""), gpu.linkWidth == null ? null : `×${gpu.linkWidth}`]
        .filter(Boolean).join(" ");
    const vram = gpu.vramUsedBytes == null && gpu.vramTotalBytes == null
        ? unavailable : `${gib(gpu.vramUsedBytes)} / ${gib(gpu.vramTotalBytes)}`;
    const power = Number.isFinite(gpu.powerCapWatts)
        ? `${unit(gpu.powerWatts, "W")} / ${unit(gpu.powerCapWatts, "W")}`
        : unit(gpu.powerWatts, "W");
    return card(gpu.model, gpu.pciAddress,
        hero(temperature(gpu.coreCelsius), "Edge / Core", thermalClass(gpu.coreCelsius),
            sensorReadings([["Junction", gpu.hotspotCelsius], ["Memoria", gpu.memoryCelsius]])),
        usageGroup(
            usageMeter("Utilizzo GPU", gpu.loadPercent, unit(gpu.loadPercent, "%"), gpu.model),
            usageMeter("VRAM", ratio(gpu.vramUsedBytes, gpu.vramTotalBytes), vram, gpu.model)),
        detailStrip([
            [Number.isFinite(gpu.powerCapWatts) ? "Consumo / cap" : "Consumo", power],
            ["PCIe", link || unavailable],
            ["Driver", gpu.driver || unavailable],
            ...(Number.isFinite(gpu.fanRpm) ? [["Ventola GPU", unit(gpu.fanRpm, "RPM")]] : [])
        ]));
}

function ramCard(ram) {
    const used = ratio(ram?.usedBytes, ram?.totalBytes);
    return card("RAM", `${gib(ram?.totalBytes)} totali`,
        hero(gib(ram?.usedBytes), "In uso", "telemetry-neutral"),
        usageGroup(usageMeter("Utilizzo RAM", used, unit(used, "%"), "RAM")),
        detailStrip([["Disponibile", gib(ram?.availableBytes)], ["Page cache", gib(ram?.pageCacheBytes)]]));
}

function storageCard(disk) {
    const kinds = { nvme: "NVMe", "sata-ssd": "SSD SATA", hdd: "HDD" };
    const id = element("div", "telemetry-caption text-break", disk.id || unavailable);
    return card(disk.model || disk.driver || "Disco", kinds[disk.kind] || "Disco",
        hero(temperature(disk.celsius), "Temperatura", thermalClass(disk.celsius), id));
}

function coolingCard(channel) {
    const profile = valueBlock(channel.profile || unavailable, "Profilo attivo", "telemetry-secondary-value");
    return card(channel.name, "",
        hero(unit(channel.rpm, "RPM"), "Velocità misurata",
            Number.isFinite(channel.rpm) ? "telemetry-rpm" : "thermal-missing", profile));
}

function showCards(container, cards, missing) {
    if (!container) return;
    container.replaceChildren(...(cards.length ? cards : [element("p", "telemetry-empty", missing)]));
}

async function refresh(url, render, onError) {
    try {
        const response = await fetch(url, { cache: "no-store", signal: AbortSignal.timeout(3500) });
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        const { data } = await response.json();
        render(data);
    } catch {
        onError();
    } finally {
        setTimeout(() => refresh(url, render, onError), 5000);
    }
}

if (hardware) refresh("/api/hardware", data => {
    const cards = [];
    if (system?.hasAttribute("data-cpu")) cards.push(...data.cpus.map(cpuCard));
    if (system?.hasAttribute("data-ram") && data.ram) cards.push(ramCard(data.ram));
    showCards(system, cards, "Dati CPU e memoria non disponibili.");
    showCards(graphics, data.gpus.map(gpuCard), "Dati GPU non disponibili.");
    showCards(storage, data.storage.map(storageCard), "Dati dei dischi non disponibili.");
    hardwareUpdated.textContent = `Aggiornata alle ${clock.format(new Date())}`;
}, () => {
    hardwareUpdated.textContent = "Aggiornamento non disponibile";
});

if (cooling) refresh("/api/cooling", data => {
    const cards = data.flatMap(controller => controller.channels.map(coolingCard));
    const serial = data.find(controller => controller.serial)?.serial;
    if (controllerLink) {
        controllerLink.href = serial ? new URL(`device/${encodeURIComponent(serial)}`, ppaDashboard).href : ppaDashboard;
    }
    showCards(cooling, cards, "Tachimetri non disponibili.");
    coolingStatus.textContent = cards.length ? "Telemetria del PPA" : "Telemetria non disponibile";
}, () => {
    coolingStatus.textContent = "Aggiornamento non disponibile";
});
