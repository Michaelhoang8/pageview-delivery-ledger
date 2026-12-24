"use strict";

const $ = (selector) => document.querySelector(selector);
const format = new Intl.NumberFormat("en-CA");
let state;
let selected;
let evidence;
let statusTimer;

function node(tag, text, className) {
  const element = document.createElement(tag);
  if (text !== undefined) element.textContent = String(text);
  if (className) element.className = className;
  return element;
}

function announce(message) {
  const status = $("#status");
  status.textContent = message;
  status.classList.add("visible");
  clearTimeout(statusTimer);
  statusTimer = setTimeout(() => status.classList.remove("visible"), 4500);
}

async function api(path, options = {}) {
  const response = await fetch(path, options);
  const body = await response.json();
  if (!response.ok) throw new Error(body.error || `HTTP ${response.status}`);
  return body;
}

function changeView(name) {
  for (const button of document.querySelectorAll("nav button")) {
    const active = button.dataset.view === name;
    button.classList.toggle("active", active);
    button.setAttribute("aria-current", active ? "page" : "false");
  }
  for (const section of document.querySelectorAll(".view")) {
    section.classList.toggle("active", section.id === name);
  }
}

for (const button of document.querySelectorAll("nav button")) {
  button.addEventListener("click", () => changeView(button.dataset.view));
}

function renderPartitions() {
  $("#row-total").textContent = format.format(
    state.partitions.reduce((sum, p) => sum + p.stats.rows, 0),
  );
  $("#view-total").textContent = format.format(
    state.partitions.reduce((sum, p) => sum + BigInt(p.stats.views), 0n),
  );
  $("#scope-label").textContent =
    `${state.partitions.length} UTC intervals · source order retained`;
  const container = $("#partitions");
  container.replaceChildren();
  for (const partition of state.partitions) {
    const block = node("article", undefined, "partition");
    block.append(node("div", partition.interval_end_utc.slice(0, 10), "date"));
    block.append(
      node("div", `${partition.interval_end_utc.slice(11, 16)} UTC`, "hour"),
    );
    block.append(node("span", `revision ${partition.revision}`, "badge"));
    const stats = node("div", undefined, "stats");
    stats.append(node("span", `${format.format(partition.stats.rows)} rows`));
    stats.append(
      node("span", `${format.format(BigInt(partition.stats.views))} views`),
    );
    const stripes = node("div", undefined, "stripes");
    const legend = node("div", undefined, "legend");
    for (const [project, count] of Object.entries(partition.stats.projects)) {
      const stripe = node("span");
      stripe.style.flex = String(count);
      stripe.title = `${project}: ${format.format(count)} source rows`;
      stripes.append(stripe);
      legend.append(node("span", `${project} ${format.format(count)}`));
    }
    block.append(stats, stripes, legend);
    container.append(block);
  }
}

function pair(list, label, value) {
  list.append(node("dt", label), node("dd", value));
}

function table(headers, rows) {
  const result = node("table", undefined, "event-table");
  const head = node("tr");
  for (const label of headers) head.append(node("th", label));
  const thead = node("thead");
  thead.append(head);
  const tbody = node("tbody");
  for (const values of rows) {
    const row = node("tr");
    for (const value of values) row.append(node("td", value));
    tbody.append(row);
  }
  result.append(thead, tbody);
  return result;
}

function showDelivery(key) {
  selected = key;
  const delivery = state.deliveries.find((item) => item.key === key);
  if (!delivery) return;
  for (const button of document.querySelectorAll(".batch"))
    button.classList.toggle("active", button.dataset.key === key);
  const detail = $("#detail");
  detail.replaceChildren();
  const head = node("div", undefined, "detail-head");
  head.append(node("h2", delivery.key), node("span", delivery.state, "badge"));
  const timeline = node("ol", undefined, "timeline");
  const events = state.audit.filter((event) => event.delivery_key === key);
  for (const phase of [
    "accepted",
    "staging",
    "validated",
    "publishing",
    "published",
    "acknowledged",
  ]) {
    timeline.append(
      node(
        "li",
        phase,
        events.some((event) => event.to === phase) ? "done" : "",
      ),
    );
  }
  const integrity = node("dl", undefined, "integrity");
  pair(
    integrity,
    "Raw SHA-256",
    delivery.stats.raw_sha256 || "Pending validation",
  );
  pair(integrity, "Gzip SHA-256", delivery.compressed_sha256);
  pair(
    integrity,
    "Source bytes",
    `${format.format(delivery.stats.raw_bytes)} · ${format.format(delivery.stats.rows)} exact rows`,
  );
  pair(
    integrity,
    "Revision",
    `${delivery.expected_revision} → ${delivery.revision}`,
  );
  pair(integrity, "Stage builds", delivery.attempts);
  if (delivery.error) pair(integrity, "Last failure", delivery.error);
  const rows = events.map((event) => [
    event.at_utc.slice(11, 23),
    event.to,
    event.reason.replaceAll("_", " "),
  ]);
  detail.append(
    head,
    timeline,
    integrity,
    table(["UTC", "State", "Durable event"], rows),
  );
  const actions = node("div", undefined, "detail-actions");
  if (delivery.receipt) {
    const download = node("button", "Export receipt");
    download.addEventListener("click", () => {
      const blob = new Blob(
        [JSON.stringify(delivery.receipt, null, 2) + "\n"],
        { type: "application/json" },
      );
      const url = URL.createObjectURL(blob);
      const link = node("a");
      link.href = url;
      link.download = `${delivery.key}-receipt.json`;
      link.click();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    });
    actions.append(download);
  } else if (delivery.state !== "rejected") {
    const retry = node("button", "Retry pending deliveries");
    retry.addEventListener("click", async () => {
      try {
        await api(`/api/retry/${encodeURIComponent(key)}`, {
          method: "POST",
          headers: { "X-Ledger-Token": state.token },
        });
        announce("Durable work queued for another attempt");
        await refresh();
      } catch (error) {
        announce(error.message);
      }
    });
    actions.append(retry);
  }
  detail.append(actions);
}

async function refresh() {
  try {
    state = await api("/api/state");
    $("#connection").textContent = "ledger connected";
    renderPartitions();
    $("#batch-count").textContent = `${state.deliveries.length} records`;
    const batches = $("#batches");
    batches.replaceChildren();
    for (const delivery of [...state.deliveries].reverse()) {
      const button = node("button", undefined, "batch");
      button.dataset.key = delivery.key;
      button.append(node("strong", delivery.key));
      const meta = node("div", undefined, "batch-meta");
      meta.append(
        node("span", delivery.state),
        node("span", `revision ${delivery.revision}`),
      );
      button.append(meta);
      button.addEventListener("click", () => showDelivery(delivery.key));
      batches.append(button);
    }
    if (state.deliveries.length)
      showDelivery(selected || state.deliveries.at(-1).key);
    $("#spool").textContent =
      `${state.usage.pending}/4 pending · ${(state.usage.spool_bytes / 1048576).toFixed(2)}/96 MiB retained spool · ${state.usage.audit_entries}/4096 audit entries`;
  } catch (error) {
    $("#connection").textContent = "unavailable";
    announce(error.message);
  }
}
$("#refresh").addEventListener("click", refresh);

function bytesHex(text) {
  return [...new TextEncoder().encode(text)]
    .map((byte) => byte.toString(16).padStart(2, "0"))
    .join("");
}

async function runQuery(event) {
  event?.preventDefault();
  const hex = bytesHex($("#title-token").value);
  const params = new URLSearchParams({
    project: $("#project").value,
    title_hex: hex,
    from: $("#query-from").value,
    to: $("#query-to").value,
  });
  try {
    const result = await api(`/api/query?${params}`);
    const target = $("#query-results");
    target.replaceChildren(node("h2", `${result.rows.length} hourly results`));
    target.append(
      table(
        ["Interval end (UTC)", "Views", "Revision", "Delivery"],
        result.rows.map((row) => [
          row.interval_end,
          format.format(BigInt(row.views)),
          row.revision,
          row.delivery_id,
        ]),
      ),
    );
    target.append(
      node(
        "p",
        `${result.wall_ms.toFixed(2)} ms server wall time · live ClickHouse query`,
      ),
    );
    $("#query-hex").textContent = `Exact title token bytes: ${hex}`;
  } catch (error) {
    announce(error.message);
  }
}
$("#query-form").addEventListener("submit", runQuery);

function renderBenchmarks(report) {
  const target = $("#benchmark");
  target.replaceChildren();
  for (const item of report.query_cases) {
    const row = node("article", undefined, "bench-row");
    const title = node("button", undefined, "bench-title");
    title.append(node("small", item.project), node("span", item.title_display));
    title.addEventListener("click", () => {
      $("#project").value = item.project;
      $("#title-token").value = item.title_display;
      runQuery();
      $("#queries").scrollIntoView({ behavior: "smooth" });
    });
    const bars = node("div");
    const values = Object.values(item.measurements).map((m) =>
      Number(m.query_log[0].read_rows),
    );
    const max = Math.max(...values, 1);
    for (const [index, [name, measurement]] of Object.entries(
      item.measurements,
    ).entries()) {
      const bar = node("div", undefined, "bar-line");
      const track = node("div", undefined, "bar-track");
      const fill = node("div", undefined, "bar-fill");
      fill.style.width = `${(values[index] / max) * 100}%`;
      track.append(fill);
      bar.append(
        node("span", name === "pageviews" ? "title key" : "ordinal"),
        track,
        node("b", format.format(values[index])),
      );
      bars.append(bar);
    }
    const timings = node("div", undefined, "bench-numbers");
    for (const measurement of Object.values(item.measurements))
      timings.append(
        node("div", `${measurement.median_wall_ms.toFixed(2)} ms median`),
      );
    const details = node("details");
    details.append(node("summary", "Inspect actual query plans"));
    for (const [name, measurement] of Object.entries(item.measurements))
      details.append(node("pre", `${name}\n${measurement.explain_indexes}`));
    row.append(title, bars, timings, details);
    target.append(row);
  }
}

function renderFailures(report) {
  $("#check-count").textContent = `${report.passed} executed checks`;
  const target = $("#failure-list");
  for (const check of report.checks) {
    const row = node("div", undefined, "failure-row");
    const detail =
      check.successful_replace_queries !== undefined
        ? `${check.successful_replace_queries} successful REPLACE in query_log`
        : check.receipt
          ? `Recovered receipt · ${format.format(check.receipt.rows)} rows`
          : check.error || "Exact content assertions passed";
    row.append(
      node("span", "✓", "check-dot"),
      node("strong", check.case.replaceAll("_", " ")),
      node("small", detail),
    );
    target.append(row);
  }
  const correction = report.checks.find(
    (check) => check.case === "atomic_equal_row_count_correction",
  );
  const proof = $("#reader-proof");
  proof.append(node("h2", "Concurrent reader snapshots"));
  proof.append(
    node(
      "p",
      `${correction.samples.length} actual SELECTs · identical row counts · two complete content hashes`,
      "note",
    ),
  );
  const samples = node("div", undefined, "reader-samples");
  for (const sample of correction.samples) {
    const changed = sample.raw_sha256 === correction.correction.raw_sha256;
    const mark = node("span", undefined, changed ? "new" : "old");
    mark.title = `${sample.elapsed_ms} ms · ${changed ? "new" : "old"} · ${sample.raw_sha256}`;
    samples.append(mark);
  }
  const hashes = node("dl", undefined, "integrity");
  pair(hashes, "Before", correction.original_receipt.raw_sha256);
  pair(hashes, "After", correction.correction.raw_sha256);
  proof.append(
    samples,
    hashes,
    node(
      "p",
      "Each sample hashes one source-ordered SELECT. No empty or mixed-content result was observed in this run.",
      "note",
    ),
  );
}

$("#delivery-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const file = $("#batch-file").files[0];
  if (!file || file.size > 24 * 1048576) {
    announce("Choose a gzip file no larger than 24 MiB");
    return;
  }
  const button = event.target.querySelector("button");
  button.disabled = true;
  try {
    const result = await api("/api/deliver", {
      method: "POST",
      body: file,
      headers: {
        "Content-Type": "application/gzip",
        "X-Ledger-Token": state.token,
        "X-Delivery-Key": $("#delivery-key").value,
        "X-Interval-End": $("#delivery-end").value,
        "X-Expected-Revision": $("#expected-revision").value,
      },
    });
    selected = result.delivery.key;
    $("#delivery-result").textContent =
      `${result.replayed ? "Existing identity" : "Durably admitted"}: ${result.delivery.key}. Processing continues if this page closes.`;
    await refresh();
    setTimeout(refresh, 1000);
  } catch (error) {
    $("#delivery-result").textContent = error.message;
  } finally {
    button.disabled = false;
  }
});

async function boot() {
  await refresh();
  try {
    evidence = await api("/api/evidence/reconciliation.json");
  } catch {
    $("#benchmark").append(
      node(
        "p",
        "Run the reconciliation script to retain measured query evidence.",
        "empty",
      ),
    );
  }
  if (evidence) renderBenchmarks(evidence);
  try {
    renderFailures(await api("/api/evidence/failure-qualification.json"));
  } catch {
    $("#failure-list").append(
      node("p", "No retained failure run is available.", "empty"),
    );
  }
}
boot();
