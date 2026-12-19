"use strict";

// One-time prices in XMR, by name length (pkg/xns.PriceForName).
function priceFor(name) {
  const n = name.length;
  if (n <= 3) return "10";
  if (n <= 5) return "1";
  if (n <= 8) return "0.1";
  return "0.02";
}

const NAME_RE = /^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$/;
const EXPLORERS = {
  mainnet: "https://xmrchain.net/tx/",
  stagenet: "https://stagenet.xmrchain.net/tx/",
};

const form = document.getElementById("search");
const input = document.getElementById("name");
const resultEl = document.getElementById("result");
const sourcesEl = document.getElementById("sources");
const hint = document.getElementById("hint");
const statusEl = document.getElementById("status");

let registry = null;
let byName = new Map();

function el(tag, attrs, ...children) {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (k === "class") node.className = v;
    else node.setAttribute(k, v);
  }
  for (const c of children) {
    if (c == null) continue;
    node.append(typeof c === "string" ? document.createTextNode(c) : c);
  }
  return node;
}

function row(label, ...value) {
  return el("div", { class: "row" }, el("dt", {}, label), el("dd", {}, ...value));
}

function copyButton(text) {
  const b = el("button", { type: "button", class: "copy" }, "Copy");
  b.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(text);
      b.textContent = "Copied";
      setTimeout(() => (b.textContent = "Copy"), 1500);
    } catch {
      b.textContent = "Copy failed";
    }
  });
  return b;
}

function shortKey(k) {
  return k.length > 20 ? k.slice(0, 10) + "…" + k.slice(-8) : k;
}

function ago(date) {
  const min = Math.round((Date.now() - date.getTime()) / 60000);
  if (min < 1) return "just now";
  if (min < 60) return min + " min ago";
  const h = Math.round(min / 60);
  if (h < 48) return h + " h ago";
  return Math.round(h / 24) + " days ago";
}

function renderOwned(n) {
  const status = n.finalized
    ? el("span", { class: "badge owned" }, "Owned forever")
    : el("span", { class: "badge pending" }, "Confirming");
  const onionURL = "http://" + n.onion_address + "/";
  const explorer = EXPLORERS[registry.network];
  const txs = (n.source_txids || []).map((id) =>
    explorer
      ? el("a", { href: explorer + id, rel: "noreferrer", class: "mono" }, shortKey(id))
      : el("span", { class: "mono" }, shortKey(id))
  );
  return el("div", { class: "card" },
    el("div", { class: "head" }, el("h2", {}, n.name + ".mns"), status),
    el("dl", {},
      row("Site", el("a", { href: onionURL, rel: "noreferrer", class: "mono break" }, n.onion_address),
        copyButton(n.onion_address)),
      row("Owner key", el("span", { class: "mono break" }, n.owner_key), copyButton(n.owner_key)),
      row("Claimed in", ...txs),
      row("Since block", String(n.first_claim_height)),
    ),
    n.finalized ? null : el("p", { class: "note" },
      "The claim has fewer than 10 Monero confirmations. Until then a chain reorganization could still change the owner."),
    el("p", { class: "note" }, "Open the site in Tor Browser: ",
      el("a", { href: onionURL, rel: "noreferrer" }, "open " + n.name + ".mns"),
      " · ",
      el("a", { href: "n/" + encodeURIComponent(n.name) + "/", class: "permalink" }, "permanent link")),
  );
}

function renderAvailable(name) {
  const cmd = "xns claim --" + registry.network + " --wallet-file WALLET --wallet-password PASS \\\n" +
    "  --name " + name + " --owner OWNER_KEY --node NODE_URL";
  return el("div", { class: "card" },
    el("div", { class: "head" }, el("h2", {}, name + ".mns"), el("span", { class: "badge free" }, "Available")),
    el("dl", {},
      row("Price", el("strong", {}, priceFor(name) + " XMR"), "\u00a0once, burned. No renewals."),
    ),
    el("p", { class: "note" },
      "Available as of the last rebuild; someone may have claimed it since. Claim it with the MNS command-line tool, using your Tor onion service key as the owner key so the name opens your site:"),
    el("pre", {}, cmd),
  );
}

function renderSources(name) {
  const peers = registry.peers || [];
  const items = [el("li", { class: "good" }, el("span", { class: "who mono" }, "This registry"), el("span", {}, "Source"))];
  let disagree = 0, agree = 0;
  for (const p of peers) {
    let verdict, cls;
    if (!p.ok) {
      verdict = "No answer: " + p.error;
      cls = "muted";
    } else if ((p.mismatches || []).includes(name)) {
      verdict = "Disagrees about this name";
      cls = "bad";
      disagree++;
    } else {
      verdict = "Agrees";
      cls = "good";
      agree++;
    }
    items.push(el("li", { class: cls }, el("span", { class: "who mono" }, p.indexer), el("span", {}, verdict)));
  }
  let summary;
  if (peers.length === 0) {
    summary = el("p", { class: "note" }, "No other indexer was compared, so this answer comes from one indexer only.");
  } else if (disagree > 0) {
    summary = el("p", { class: "warn" }, "Other indexers disagree. Check this name with an indexer you run before trusting it.");
  } else if (agree === 0) {
    summary = el("p", { class: "note" }, "No other indexer answered at the last rebuild, so this answer is unconfirmed.");
  } else {
    summary = el("p", { class: "note" }, agree + " other indexer" + (agree > 1 ? "s" : "") + " agreed at the last rebuild.");
  }
  sourcesEl.replaceChildren(el("h3", {}, "Indexers"), summary, el("ul", { class: "sources" }, ...items));
  sourcesEl.hidden = false;
}

function show(name) {
  resultEl.hidden = false;
  const n = byName.get(name);
  resultEl.replaceChildren(n ? renderOwned(n) : renderAvailable(name));
  renderSources(name);
}

function normalize(value) {
  return value.trim().toLowerCase().replace(/\.mns\.?$/, "");
}

function submit(name) {
  if (!NAME_RE.test(name)) {
    hint.classList.add("invalid");
    return;
  }
  hint.classList.remove("invalid");
  history.replaceState(null, "", "?name=" + encodeURIComponent(name));
  show(name);
}

form.addEventListener("submit", (ev) => {
  ev.preventDefault();
  const name = normalize(input.value);
  input.value = name;
  if (registry) submit(name);
});

async function load() {
  try {
    const resp = await fetch("registry.json", { cache: "no-cache" });
    if (!resp.ok) throw new Error("HTTP " + resp.status);
    registry = await resp.json();
  } catch (e) {
    resultEl.hidden = false;
    resultEl.replaceChildren(el("div", { class: "card error" }, el("p", {}, "Could not load the registry: " + e.message)));
    return;
  }
  byName = new Map(registry.names.map((n) => [n.name, n]));
  const built = new Date(registry.generated_at);
  statusEl.textContent = registry.names.length + " name" + (registry.names.length === 1 ? "" : "s") +
    " on " + registry.network + " · updated " + ago(built) + " at block " + registry.height;
  statusEl.title = built.toISOString();

  const initial = normalize(new URLSearchParams(location.search).get("name") || "");
  if (initial) {
    input.value = initial;
    submit(initial);
  }
}

load();
