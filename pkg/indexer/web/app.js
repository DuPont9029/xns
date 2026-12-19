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
  const b = el("button", { type: "button", class: "copy", "aria-label": "Copy" }, "Copy");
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

function showError(message) {
  sourcesEl.hidden = true;
  resultEl.hidden = false;
  resultEl.replaceChildren(el("div", { class: "card error" }, el("p", {}, message)));
}

function renderOwned(name, self, network) {
  const status = self.finalized
    ? el("span", { class: "badge owned" }, "Owned forever")
    : el("span", { class: "badge pending" }, "Confirming");
  const onionURL = "http://" + self.onion_address + "/";
  const explorer = EXPLORERS[network];
  const txs = (self.source_txids || []).map((id) =>
    explorer
      ? el("a", { href: explorer + id, rel: "noreferrer", class: "mono" }, shortKey(id))
      : el("span", { class: "mono" }, shortKey(id))
  );
  return el("div", { class: "card" },
    el("div", { class: "head" }, el("h2", {}, name + ".mns"), status),
    el("dl", {},
      row("Site", el("a", { href: onionURL, rel: "noreferrer", class: "mono break" }, self.onion_address),
        copyButton(self.onion_address)),
      row("Owner key", el("span", { class: "mono break" }, self.owner_key), copyButton(self.owner_key)),
      row("Claimed in", ...txs),
    ),
    self.finalized ? null : el("p", { class: "note" },
      "The claim has fewer than 10 Monero confirmations. Until then a chain reorganization could still change the owner."),
    el("p", { class: "note" }, "Open the site in Tor Browser: ",
      el("a", { href: onionURL, rel: "noreferrer" }, "open " + name + ".mns")),
  );
}

function renderAvailable(name, network) {
  const cmd = "xns claim --" + network + " --wallet-file WALLET --wallet-password PASS \\\n" +
    "  --name " + name + " --owner OWNER_KEY --node NODE_URL";
  return el("div", { class: "card" },
    el("div", { class: "head" }, el("h2", {}, name + ".mns"), el("span", { class: "badge free" }, "Available")),
    el("dl", {},
      row("Price", el("strong", {}, priceFor(name) + " XMR"), "\u00a0once, burned. No renewals."),
    ),
    el("p", { class: "note" }, "Claim it with the MNS command-line tool. Use your Tor onion service key as the owner key, so the name opens your site:"),
    el("pre", {}, cmd),
  );
}

function renderSources(data) {
  const self = data.sources[0];
  const items = data.sources.map((s) => {
    let verdict, cls;
    if (!s.ok) {
      verdict = "No answer: " + s.error;
      cls = "muted";
    } else if (s.found !== self.found || s.owner_key !== self.owner_key) {
      verdict = s.found ? "Different owner: " + shortKey(s.owner_key) : "Says the name is available";
      cls = "bad";
    } else {
      verdict = s.found ? "Same owner" : "Agrees it is available";
      cls = "good";
    }
    const label = s.indexer === "self" ? "This indexer" : s.indexer;
    return el("li", { class: cls }, el("span", { class: "who mono" }, label), el("span", {}, verdict));
  });

  let summary;
  if (data.sources.length === 1) {
    summary = el("p", { class: "note" },
      "Only this indexer was asked. Its operator can add other indexers to compare with (--peer).");
  } else if (!data.agree) {
    summary = el("p", { class: "warn" },
      "The indexers disagree. Do not trust this answer until you check it with an indexer you run.");
  } else if (data.answered < 2) {
    summary = el("p", { class: "note" }, "No other indexer answered, so this answer is unconfirmed.");
  } else {
    summary = el("p", { class: "note" }, data.answered + " indexers give the same answer.");
  }
  sourcesEl.replaceChildren(el("h3", {}, "Indexers"), summary, el("ul", { class: "sources" }, ...items));
  sourcesEl.hidden = false;
}

async function lookup(name) {
  resultEl.hidden = false;
  sourcesEl.hidden = true;
  resultEl.replaceChildren(el("div", { class: "card" }, el("p", { class: "muted" }, "Looking up " + name + ".mns…")));
  let data;
  try {
    const resp = await fetch("/compare?name=" + encodeURIComponent(name), { headers: { Accept: "application/json" } });
    data = await resp.json();
    if (!resp.ok) throw new Error(data.error || "HTTP " + resp.status);
  } catch (e) {
    showError("The indexer could not answer: " + e.message);
    return;
  }
  document.getElementById("network").textContent = "Network: " + data.network + ".";
  resultEl.replaceChildren(data.self.found ? renderOwned(name, data.self, data.network) : renderAvailable(name, data.network));
  renderSources(data);
}

function normalize(value) {
  return value.trim().toLowerCase().replace(/\.mns\.?$/, "");
}

form.addEventListener("submit", (ev) => {
  ev.preventDefault();
  const name = normalize(input.value);
  input.value = name;
  if (!NAME_RE.test(name)) {
    hint.classList.add("invalid");
    return;
  }
  hint.classList.remove("invalid");
  history.replaceState(null, "", "?name=" + encodeURIComponent(name));
  lookup(name);
});

const initial = normalize(new URLSearchParams(location.search).get("name") || "");
if (initial && NAME_RE.test(initial)) {
  input.value = initial;
  lookup(initial);
}
