"use strict";

const $ = (selector) => document.querySelector(selector);
const format = new Intl.NumberFormat("en-CA");
let state;
let selected;
let evidence;
let statusTimer;

const sites = {
  en: "English",
  "en.m": "English, phone",
  fr: "French",
  "fr.m": "French, phone",
};
const steps = {
  accepted: "Saved",
  staging: "Copied in",
  validated: "Checked",
  publishing: "Swapping",
  published: "Live",
  acknowledged: "Done",
};
const reasons = {
  payload_and_identity_committed: "The file and its name were saved",
  build_from_authoritative_payload: "Copied in where nobody can see it yet",
  source_bytes_and_columns_verified: "Every line matches the file",
  publication_intent_committed: "Wrote down that it’s about to go live",
  complete_partition_recorded: "Everyone can see the whole hour",
  receipt_committed_payload_released: "Receipt written, spare copy thrown out",
};
const failures = {
  process_kill_after_admission: ["Killed just after saving the file"],
  process_kill_after_stage: ["Killed after copying it in"],
  process_kill_after_validation: ["Killed after checking it"],
  process_kill_before_publish: ["Killed just before going live"],
  process_kill_after_publish: ["Killed just after going live"],
  process_kill_after_ledger_publish: ["Killed before writing the receipt"],
  process_kill_after_ack: ["Killed right at the end"],
  before_publish: ["Connection cut before going live"],
  lost_publish_response: ["It worked, but the reply got lost"],
  truncated_insert: ["Connection cut halfway through copying"],
  atomic_equal_row_count_correction: [
    "One count fixed while people read",
    "Everyone saw a whole version",
  ],
  external_column_mutation_fails_closed: [
    "Someone else changed the database",
    "Noticed, and stopped",
  ],
  single_actual_publication_network_lost_publish_response: [
    "Lost reply: how many times did it go in?",
  ],
  single_actual_publication_after_publish: [
    "Killed after going live: how many times?",
  ],
  single_actual_publication_after_ledger_publish: [
    "Killed before the receipt: how many times?",
  ],
  single_actual_publication_after_ack: ["Killed at the end: how many times?"],
};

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
  $("#scope-label").textContent = `${state.partitions.length} hours`;
  const container = $("#partitions");
  container.replaceChildren();
  for (const partition of state.partitions) {
    const block = node("article", undefined, "partition");
    block.append(node("div", partition.interval_end_utc.slice(0, 10), "date"));
    block.append(
      node("div", `${partition.interval_end_utc.slice(11, 16)}`, "hour"),
    );
    block.append(node("span", `Version ${partition.revision}`, "badge"));
    const stats = node("div", undefined, "stats");
    stats.append(node("span", `${format.format(partition.stats.rows)} lines`));
    stats.append(
      node("span", `${format.format(BigInt(partition.stats.views))} views`),
    );
    const stripes = node("div", undefined, "stripes");
    const legend = node("div", undefined, "legend");
    for (const [project, count] of Object.entries(partition.stats.projects)) {
      const stripe = node("span");
      stripe.style.flex = String(count);
      stripe.title = `${project}: ${format.format(count)} lines`;
      stripes.append(stripe);
      legend.append(node("span", `${sites[project] || project}`));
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
  head.append(
    node("h2", delivery.key),
    node(
      "span",
      delivery.state === "acknowledged" ? "All done" : delivery.state,
      "badge",
    ),
  );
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
        steps[phase],
        events.some((event) => event.to === phase) ? "done" : "",
      ),
    );
  }
  const integrity = node("dl", undefined, "integrity");
  pair(
    integrity,
    "Fingerprint of the data",
    delivery.stats.raw_sha256 || "Not checked yet",
  );
  pair(integrity, "Fingerprint of the file", delivery.compressed_sha256);
  pair(
    integrity,
    "Size",
    `${format.format(delivery.stats.raw_bytes)} bytes, ${format.format(delivery.stats.rows)} lines`,
  );
  pair(integrity, "Version", delivery.revision);
  pair(integrity, "Tries", delivery.attempts);
  if (delivery.error) pair(integrity, "What went wrong", delivery.error);
  const rows = events.map((event) => [
    event.at_utc.slice(11, 23),
    steps[event.to] || event.to,
    reasons[event.reason] || event.reason.replaceAll("_", " "),
  ]);
  detail.append(
    head,
    timeline,
    integrity,
    table(["Time (UTC)", "Step", "What happened"], rows),
  );
  const actions = node("div", undefined, "detail-actions");
  if (delivery.receipt) {
    const download = node("button", "Save receipt");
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
    const retry = node("button", "Try again");
    retry.addEventListener("click", async () => {
      try {
        await api(`/api/retry/${encodeURIComponent(key)}`, {
          method: "POST",
          headers: { "X-Ledger-Token": state.token },
        });
        announce("Trying again");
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
    $("#connection").textContent = "Connected";
    renderPartitions();
    $("#batch-count").textContent = state.deliveries.length;
    const batches = $("#batches");
    batches.replaceChildren();
    for (const delivery of [...state.deliveries].reverse()) {
      const button = node("button", undefined, "batch");
      button.dataset.key = delivery.key;
      button.append(node("strong", delivery.key));
      const meta = node("div", undefined, "batch-meta");
      meta.append(
        node("span", steps[delivery.state] || delivery.state),
        node("span", `Version ${delivery.revision}`),
      );
      button.append(meta);
      button.addEventListener("click", () => showDelivery(delivery.key));
      batches.append(button);
    }
    if (state.deliveries.length)
      showDelivery(selected || state.deliveries.at(-1).key);
    $("#spool").textContent =
      `${state.usage.pending || "Nothing"} waiting to go in. ${state.usage.audit_entries} steps written down.`;
  } catch (error) {
    $("#connection").textContent = "Can’t reach the program";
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
    target.replaceChildren(node("h2", `${result.rows.length} hours found`));
    target.append(
      table(
        ["Hour ending (UTC)", "Views", "Version", "Came in as"],
        result.rows.map((row) => [
          row.interval_end,
          format.format(BigInt(row.views)),
          row.revision,
          row.delivery_id,
        ]),
      ),
    );
    target.append(node("p", `Took ${result.wall_ms.toFixed(1)} ms.`));
    $("#query-hex").textContent = `Page name as sent: ${hex}`;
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
        node("span", name === "pageviews" ? "Sorted" : "As it came"),
        track,
        node("b", format.format(values[index])),
      );
      bars.append(bar);
    }
    const timings = node("div", undefined, "bench-numbers");
    for (const measurement of Object.values(item.measurements))
      timings.append(
        node("div", `${measurement.median_wall_ms.toFixed(1)} ms`),
      );
    const details = node("details");
    details.append(node("summary", "How the database found it"));
    for (const [name, measurement] of Object.entries(item.measurements))
      details.append(
        node(
          "pre",
          `${name === "pageviews" ? "Sorted by page name" : "In the order it came"}\n${measurement.explain_indexes}`,
        ),
      );
    row.append(title, bars, timings, details);
    target.append(row);
  }
}

function renderFailures(report) {
  $("#check-count").textContent = `${report.passed} checks passed`;
  const target = $("#failure-list");
  for (const check of report.checks) {
    const row = node("div", undefined, "failure-row");
    const detail =
      check.successful_replace_queries !== undefined
        ? "Went in once, by the database’s own log"
        : check.receipt
          ? `All ${format.format(check.receipt.rows)} lines there`
          : failures[check.case]?.[1] || check.error || "Matched exactly";
    row.append(
      node("span", "✓", "check-dot"),
      node(
        "strong",
        failures[check.case]?.[0] || check.case.replaceAll("_", " "),
      ),
      node("small", detail),
    );
    target.append(row);
  }
  const correction = report.checks.find(
    (check) => check.case === "atomic_equal_row_count_correction",
  );
  const proof = $("#reader-proof");
  proof.append(node("h2", "Reading while it changes"));
  proof.append(
    node(
      "p",
      `One count was corrected while the hour was read ${correction.samples.length} times. Each bar is one read: pale got the old version, pink got the new one.`,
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
    node("p", "Nobody saw an empty hour, or half of each.", "note"),
  );
}

$("#delivery-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const file = $("#batch-file").files[0];
  if (!file || file.size > 24 * 1048576) {
    announce("Choose a .gz file up to 24 MB");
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
      `${result.replayed ? "Already had it" : "Saved"}: ${result.delivery.key}. You can close this page.`;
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
        "No timings saved yet. Run scripts/reconcile.py to make some.",
        "empty",
      ),
    );
  }
  if (evidence) renderBenchmarks(evidence);
  try {
    renderFailures(await api("/api/evidence/failure-qualification.json"));
  } catch {
    $("#failure-list").append(
      node(
        "p",
        "No failure runs saved yet. Run scripts/qualify.py to make some.",
        "empty",
      ),
    );
  }
}
boot();
