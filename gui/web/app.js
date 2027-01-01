"use strict";
// The window of the Windows app. The Go side offers one function,
// _call(id, method, args), and answers with _done(id, ok, value).

// ---- backend ----
const pending = new Map();
let nextId = 1;
function rpc(method, ...args) {
  return new Promise((ok, no) => {
    pending.set(nextId, { ok, no });
    window._call(nextId++, method, JSON.stringify(args));
  });
}
window._done = (id, good, value) => {
  const p = pending.get(id);
  pending.delete(id);
  if (p) good ? p.ok(value) : p.no(value);
};
window._changed = () => {
  clearTimeout(window._changed.timer);
  window._changed.timer = setTimeout(reload, 60);
};

// ---- language ----
let lang = "en";
const _ = (s, ...v) => {
  let t = (lang === "fa" && FA[s]) || s;
  for (const x of v) t = t.replace("{}", () => x);
  return t;
};
const num = (v) => lang === "fa" ? String(v).replace(/[0-9]/g, (d) => "۰۱۲۳۴۵۶۷۸۹"[d]).replace(".", "٫") : String(v);
// Keeps addresses and names readable inside right-to-left text.
const iso = (s) => s ? `\u2068\u200e${s}\u2069` : "";
function size(n) {
  const units = ["B", "KB", "MB", "GB"];
  let i = 0;
  while (n >= 1024 && i < 3) { n /= 1024; i++; }
  return `${num(i === 0 || n >= 100 ? n.toFixed(0) : n.toFixed(1))} ${_(units[i])}`;
}
function setLanguage(pref) {
  let want = pref;
  if (want !== "en" && want !== "fa") {
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    want = navigator.language.startsWith("fa") || zone === "Asia/Tehran" ? "fa" : "en";
  }
  lang = want;
  document.documentElement.lang = lang;
  document.documentElement.dir = lang === "fa" ? "rtl" : "ltr";
}

const ERRORS = {
  auth_failed: "The username or password was not accepted.",
  no_profile: "Choose a config first.",
  busy: "This config is in use. Disconnect first.",
  proxy_port: "Another program uses this proxy port. Choose a different one.",
  dns_port: "Another program uses the internal DNS port.",
  denied: "You are not allowed to control the VPN.",
  download: "The list could not be downloaded. Check your connection.",
  openvpn: "The connection to the server failed.",
  network: "The network could not be set up.",
  config: "This config file is not valid.",
  hotspot: "The hotspot did not start.",
  apps: "The app rules could not be applied.",
  v2ray: "The connection to the server failed.",
  is_subscription: "This is the address of a subscription. Add it as a subscription.",
  is_server: "This is the link of a single server. Add it as a single server.",
  bad_link: "This link cannot be used.",
  bad_subscription: "This address does not lead to a list of servers.",
};
const DETAIL = new Set(["openvpn", "network", "config", "hotspot", "denied", "apps", "v2ray", "bad_link", "bad_subscription", "download"]);
const STEPS = {
  RESOLVE: "Finding the server", WAIT: "Waiting for the server", AUTH: "Signing in", TCP_CONNECT: "Reaching the server",
  GET_CONFIG: "Getting settings", ASSIGN_IP: "Getting an address", ADD_ROUTES: "Setting up routes", RECONNECTING: "Trying again",
};
function explain(code, detail) {
  if (!ERRORS[code]) return detail || _("Unknown error");
  return _(ERRORS[code]) + (detail && DETAIL.has(code) ? "\n" + iso(detail) : "");
}

// ---- DOM helpers ----
const $ = (s) => document.querySelector(s);
function h(tag, attrs, ...kids) {
  const [name, ...cls] = tag.split(".");
  const e = document.createElement(name || "div");
  if (cls.length) e.className = cls.join(" ");
  for (const [k, v] of Object.entries(attrs || {})) {
    if (k.startsWith("on")) e.addEventListener(k.slice(2), v);
    else if (k in e && k !== "list") e[k] = v;
    else if (v !== false && v != null) e.setAttribute(k, v === true ? "" : v);
  }
  e.append(...kids.flat(Infinity).filter((x) => x !== null && x !== undefined && x !== false));
  return e;
}
function icon(name, cls = "") {
  const s = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  s.setAttribute("class", "i " + cls);
  s.setAttribute("aria-hidden", "true");
  const u = document.createElementNS("http://www.w3.org/2000/svg", "use");
  u.setAttribute("href", "#i-" + name);
  s.append(u);
  return s;
}
const iconButton = (name, label, onclick) => h("button.icon", { title: label, "aria-label": label, type: "button", onclick }, icon(name));
const text = (title, sub) => h("div.t", {}, title, sub ? h("small", {}, sub) : null);
const card = (...rows) => h("div.card", {}, rows);
function group(title, desc, body, suffix) {
  return h("section", {}, title || desc ? h("header", {}, h("div", {}, title ? h("h2", {}, title) : null, desc ? h("div.dim", {}, desc) : null), suffix) : null, body);
}
function toggle(title, sub, checked, onchange, disabled = false) {
  return h("label.row", {}, text(title, sub), h("input.switch", { type: "checkbox", role: "switch", checked, disabled, onchange: (e) => onchange(e.target.checked, e.target) }));
}
function choice(title, sub, options, value, onchange) {
  return h("label.row", {}, text(title, sub), h("select", { onchange: (e) => onchange(e.target.value) },
    options.map(([v, t]) => h("option", { value: v, selected: v === value }, t))));
}
// An input that saves on Enter or when it loses the focus.
function entry(title, value, save, attrs = {}) {
  let last = value;
  const commit = (e) => { if (e.target.value !== last) { last = e.target.value; save(e.target.value, e.target); } };
  return h("label.row", {}, h("span.t", {}, title), h("input.field.ltr", {
    type: "text", value, spellcheck: false, onblur: commit, onkeydown: (e) => { if (e.key === "Enter") e.target.blur(); }, ...attrs,
  }));
}
const empty = (t) => h("div.row.dim", {}, t);

let toastTimer;
function toast(t) {
  const e = $("#toast");
  e.textContent = t;
  e.classList.add("show");
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => e.classList.remove("show"), 3500);
}
function copy(value, message) {
  const t = h("textarea", { value, style: "position:fixed;opacity:0" });
  document.body.append(t);
  t.select();
  document.execCommand("copy");
  t.remove();
  toast(message);
}

// Opens a dialog; resolves with the pressed button's value, "" when dismissed.
function dialog(title, body, buttons, { wide = false, onopen } = {}) {
  const d = $("#dialog");
  if (d.open) d.close("");
  return new Promise((resolve) => {
    const form = h("form", { method: "dialog" }, h("h2", {}, title), body,
      h("div.actions", {}, buttons.map(([value, label, cls]) => h("button.btn" + (cls ? "." + cls : ""), { value, type: value === "" ? "button" : "submit", onclick: value === "" ? () => d.close("") : () => {} }, label))));
    d.className = wide ? "wide" : "";
    d.replaceChildren(form);
    d.returnValue = "";
    d.onclose = () => resolve(d.returnValue);
    d.showModal();
    if (onopen) onopen(d);
  });
}
const showError = (e) => dialog(_("That did not work"), h("p", {}, explain(e.code, e.msg)), [["", _("OK"), "main"]]);

// ---- state ----
let state = null, settings = null, profiles = [], local = {}, page = "home", known = false;
let lastTraffic = null, down = Array(60).fill(0), up = Array(60).fill(0);
let hotspotPending = null, clients = [], qr = { key: "", src: "" }, authOpen = false;
const active = (s) => ["connecting", "auth", "connected", "reconnecting", "blocked"].includes(s);

async function reload() {
  try {
    [state, settings, profiles] = await Promise.all([rpc("GetState"), rpc("GetSettings"), rpc("ListProfiles")]);
    known = true;
    if (state.hotspot) await loadHotspot();
  } catch (e) {
    state = null;
    if (e.code !== "not_running") showError(e);
  }
  render();
  if (refreshServers && state) refreshServers();
  askLogin();
}
async function loadHotspot() {
  const { ssid, password } = settings.hotspot;
  if (qr.key !== ssid + "\n" + password) qr = { key: ssid + "\n" + password, src: await rpc("qr", ssid, password).catch(() => "") };
  clients = await rpc("HotspotClients").catch(() => []);
}
async function call(method, ...args) {
  try {
    return await rpc(method, ...args);
  } catch (e) {
    showError(e);
    reload();
    return undefined;
  }
}
const patch = (v) => call("UpdateSettings", JSON.stringify(v));

// ---- pages ----
const PAGES = [["home", "Home"], ["routing", "Routing"], ["hotspot", "Hotspot"], ["settings", "Settings"]];

function render() {
  const main = $("#page");
  $("#nav").hidden = !state;
  if (!state) {
    main.replaceChildren(h("div.missing", {}, h("h2", {}, _("The openinit service is not running")),
      h("p.dim", {}, _("Start it and this window continues by itself.")),
      h("button.btn.main", { onclick: () => call("startService") }, _("Start the service"))));
    return;
  }
  $("#nav").replaceChildren(...PAGES.map(([id, title]) => h("button", {
    role: "tab", "aria-selected": String(id === page), onclick: () => { page = id; render(); $("#page").scrollTop = 0; },
  }, icon(id), _(title))));
  // Do not pull an input away from someone who is typing.
  const f = document.activeElement;
  if (f && main.contains(f) && f.matches("input:not([type=checkbox])") && main.dataset.page === page) return;
  const keep = main.dataset.page === page ? main.scrollTop : 0;
  const focus = f && main.contains(f) ? [...main.querySelectorAll("button,input,select")].indexOf(f) : -1;
  main.dataset.page = page;
  main.replaceChildren(h("div.wrap", {}, { home, routing, hotspot, settings: settingsPage }[page]()));
  main.scrollTop = keep;
  if (focus >= 0) main.querySelectorAll("button,input,select")[focus]?.focus({ preventScroll: true });
  if (page === "home") drawTraffic();
}

function home() {
  const s = state.status, proxy = settings.mode === "proxy";
  let [title, detail, look, action] = {
    connected: [_("Connected"), "", "on", _("Disconnect")],
    connecting: [_("Connecting…"), _(STEPS[state.step] || ""), "busy", _("Cancel")],
    auth: [_("Waiting for your login"), _("Enter your username and password"), "busy", _("Cancel")],
    reconnecting: [_("Reconnecting…"), _("VPN traffic is paused until the connection is back"), "busy", _("Disconnect")],
    disconnecting: [_("Disconnecting…"), "", "busy", _("Please wait")],
    blocked: [_("The VPN stopped"), _("Traffic stays blocked so that nothing leaks. Press the button to open the internet again."), "blocked", _("Open the internet")],
  }[s] || [_("Disconnected"), profiles.length ? _("Press the button to connect") : _("Add a config to begin"), "off", _("Connect")];
  if (s === "disconnected" && state.error_code) [title, detail] = [_("Could not connect"), explain(state.error_code, state.error)];
  if (s === "connected") {
    detail = _("Server {}", iso(state.server)) + (state.ip ? `  •  ${_("Address {}", iso(state.ip))}` : "");
    if (state.other_vpn) detail += "\n" + _("Another VPN ({}) is active too. “Direct” traffic goes through it.", iso(state.other_vpn));
  }
  const problem = s === "connecting" || s === "reconnecting" ? state.last_problem : "";
  const wanted = active(s) ? state.profile_id : settings.last_profile;
  const chosen = profiles.find((p) => p.id === wanted) || profiles[0];

  const on = ["connected", "reconnecting", "blocked"].includes(s), listed = settings.split === "listed" && !proxy;
  const foreign = !on ? ["off", _("Direct")] : listed ? ["vpn", _("Selected only")] : proxy ? ["vpn", _("Proxy")] : ["vpn", "VPN"];
  const iran = !on ? ["off", _("Direct")] : settings.iran_direct || listed ? ["direct", _("Direct")] : ["vpn", "VPN"];
  const lane = (name, [cls, value]) => h("div.lane." + cls, {}, h("span", {}, name), icon(cls === "vpn" ? "shield" : "line", "flip"), h("b", {}, value));

  const ring = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  ring.setAttribute("class", "ring");
  ring.setAttribute("viewBox", "0 0 170 170");
  ring.innerHTML = '<circle class="base" cx="85" cy="85" r="81"/><circle class="mark" cx="85" cy="85" r="81"/>';
  return [
    h("div.hero", {},
      h("button.power." + look, { title: action, "aria-label": action, onclick: () => press(chosen) }, ring, h("span", {}, icon("power"))),
      h("h1", {}, title), h("p.dim", {}, detail), problem ? h("p.warn", {}, iso(problem)) : null),
    s === "connected" || s === "reconnecting" ? h("div.card.traffic", { id: "traffic" }) : null,
    group("", "", card(
      profiles.length
        ? h("div.row", {}, h("label.t", { htmlFor: "config" }, _("Config")), h("select", { id: "config", onchange: (e) => active(s) && s !== "blocked" ? call("Connect", e.target.value) : patch({ last_profile: e.target.value }) },
          profiles.map((p) => h("option", { value: p.id, selected: p === chosen }, p.name))), iconButton("plus", _("Add a config"), addAny))
        : h("button.row", { onclick: addAny }, icon("plus"), text(_("Add a config"))),
      chosen && chosen.kind === "subscription" ? h("button.row", { onclick: () => showServers(chosen.id) },
        text(_("Server"), iso(chosen.selected) || _("The fastest, chosen automatically")), icon("next", "flip")) : null,
      h("div.row", {}, text(_("Mode"), proxy ? _("Only programs that are set to use the proxy") : _("All traffic of this computer")),
        h("div.seg", { role: "group" }, [["tunnel", _("Tunnel")], ["proxy", _("Proxy")]].map(([v, t]) =>
          h("button", { "aria-pressed": String(settings.mode === v), onclick: () => patch({ mode: v }) }, t)))),
      proxy ? h("div.row", {}, text(_("Proxy address"), iso(`127.0.0.1:${settings.proxy_port}`) + " — SOCKS5, HTTP"),
        iconButton("copy", _("Copy the address"), () => copy(`127.0.0.1:${settings.proxy_port}`, _("Address copied")))) : null,
      proxy ? toggle(_("System proxy"), _("Browsers and most programs use this proxy automatically"), !!local.system_proxy, async (v) => {
        if (await call("setSystemProxy", v) !== undefined) local.system_proxy = v;
      }) : null)),
    group(_("Where traffic goes"), "", h("div", {}, lane(_("Foreign sites and apps"), foreign), lane(_("Iranian sites"), iran))),
  ];
}
function press(profile) {
  if (state.status === "disconnecting") return;
  if (active(state.status)) call("Disconnect");
  else if (!profile) addAny();
  else call("Connect", profile.id);
}
async function pickConfigs() {
  imported(await call("pickConfigs"));
}
function imported(results) {
  for (const r of results || []) {
    if (r.error) { showError({ code: "config", msg: r.error }); continue; }
    if (state && state.status === "disconnected") patch({ last_profile: r.profile.id });
    toast(r.warnings.length ? _("Unsafe options in the file were ignored") : r.added > 1 ? _("{} servers added", num(r.added)) : _("“{}” added", r.profile.name));
  }
}

// ---- V2Ray servers ----
async function addAny() {
  const go = (f) => () => { $("#dialog").close(""); setTimeout(f); };
  const row = (i, title, sub, f) => h("button.row", { type: "button", onclick: go(f) }, icon(i), text(title, sub), icon("next", "flip"));
  await dialog(_("Add a config"), card(
    row("list", _("Subscription"), _("The address of a list of V2Ray servers"), () => addLinks(true)),
    row("link", _("Single server"), _("One or more links, such as vless:// or vmess://"), () => addLinks(false)),
    row("file", _("File"), _("An .ovpn file, a Clash file or a file with links"), pickConfigs)), [["", _("Cancel")]]);
}
// Stays open until it worked, so that nothing has to be typed twice.
async function addLinks(subscription) {
  const input = subscription ? h("input.field.ltr", { type: "text", placeholder: "https://", spellcheck: false, autocomplete: "off" })
    : h("textarea.field.ltr", { rows: 5, placeholder: "vless://…", spellcheck: false });
  const name = h("input.field", { type: "text", dir: "auto", maxLength: 60 });
  const problem = h("p.warn", { role: "alert" });
  const title = subscription ? _("Add a subscription") : _("Add a single server");
  await dialog(title, h("div", { style: "display:grid;gap:12px" },
    h("label", {}, subscription ? _("Subscription address") : _("Server links, one per line"), input),
    h("label", {}, _("Name (optional)"), name), problem), [["", _("Cancel")], ["add", _("Add"), "main"]], { onopen: (d) => {
    input.focus();
    d.querySelector("form").addEventListener("submit", async (e) => {
      e.preventDefault();
      const button = d.querySelector(".btn.main");
      if (!input.value.trim() || button.disabled) return;
      button.disabled = true;
      button.textContent = subscription ? _("Downloading…") : _("Checking…");
      problem.textContent = "";
      try {
        const r = await rpc(subscription ? "AddSubscription" : "AddServers", input.value.trim(), name.value.trim());
        const l = subscription ? [r] : r;
        if (state && state.status === "disconnected") patch({ last_profile: l[0].id });
        if (d.contains(button)) d.close("");
        toast(l.length > 1 ? _("{} servers added", num(l.length)) : _("“{}” added", l[0].name));
      } catch (x) {
        problem.textContent = explain(x.code, x.msg);
        button.disabled = false;
        button.textContent = _("Add");
      }
    });
  } });
}
function describe(p) {
  const s = p.servers || [];
  if (p.kind === "server") return [s[0] && s[0].type, iso(p.server), s[0] && delay(s[0])].filter(Boolean).join("  •  ");
  if (p.kind !== "subscription") return iso(p.server);
  const l = [_("{} servers", num(s.length))];
  if (p.total) l.push(_("{} of {} used", size(p.used || 0), size(p.total)));
  if (p.expires) {
    const days = Math.ceil((p.expires - Date.now() / 1000) / 86400);
    l.push(days > 0 ? _("{} days left", num(days)) : _("expired"));
  }
  return l.join("  •  ");
}
const delay = (s) => s.delay > 0 ? _("{} ms", num(s.delay)) : s.delay < 0 ? _("no answer") : "";
// Answering servers first, the fastest on top; the order of the list otherwise.
const ranked = (l) => l.map((s, i) => [s.delay > 0 ? s.delay : s.delay < 0 ? 2e6 : 1e6, i, s]).sort((a, b) => a[0] - b[0] || a[1] - b[1]).map((x) => x[2]);
let refreshServers = null;
async function showServers(id) {
  const list = h("div.list", {}), info = h("div.dim", {});
  const search = h("input.field", { type: "search", placeholder: _("Search"), "aria-label": _("Search"), oninput: () => fill(), onkeydown: (e) => { if (e.key === "Enter") e.preventDefault(); } });
  const busy = async (e, label, f) => {
    const b = e.target, old = b.textContent;
    b.disabled = true;
    b.textContent = label;
    await f();
    b.disabled = false;
    b.textContent = old;
  };
  const fill = () => {
    const p = profiles.find((x) => x.id === id);
    if (!p) return $("#dialog").close("");
    const now = state && state.status === "connected" && state.profile_id === id ? state.server : "";
    const q = search.value.toLowerCase(), all = p.servers || [];
    const pick = (name) => call("SelectServer", id, name).then(reload);
    const row = (name, title, sub, s) => h("button.row", { type: "button", "aria-pressed": String(p.selected === name), onclick: () => pick(name) },
      h("span.radio", {}), text(title, sub), s ? h("span.delay" + (s.delay > 0 ? s.delay < 400 ? ".good" : "" : ".dim"), {}, delay(s)) : null);
    search.hidden = all.length < 9;
    info.textContent = describe(p);
    const top = list.scrollTop;
    list.replaceChildren(row("", _("The fastest"), !p.selected && now ? _("Now: {}", iso(now)) : _("Chosen automatically"), null),
      ...ranked(all.filter((s) => s.name.toLowerCase().includes(q))).map((s) => row(s.name, iso(s.name), s.type, s)));
    list.scrollTop = top;
  };
  const p = profiles.find((x) => x.id === id);
  refreshServers = fill;
  fill();
  const actions = h("div.tools", {},
    h("button.btn", { type: "button", onclick: (e) => busy(e, _("Testing…"), async () => { await call("TestServers", id); await reload(); }) }, _("Test the speed")),
    p.online ? h("button.btn", { type: "button", onclick: (e) => busy(e, _("Downloading…"), () => updateList(id)) }, _("Update the list")) : null);
  await dialog(p.name, h("div", { style: "display:grid;gap:10px" }, info, actions, search, list), [["", _("Close"), "main"]]);
  refreshServers = null;
}
async function updateList(id) {
  const p = await call("UpdateSubscription", id);
  if (p) toast(_("List updated, {} servers", num(p.servers.length)));
  await reload();
}
async function testServer(p, button) {
  button.disabled = true;
  const l = await call("TestServers", p.id);
  button.disabled = false;
  if (l) toast(l[0] && l[0].delay > 0 ? _("{} answers in {} ms", p.name, num(l[0].delay)) : _("{} does not answer", p.name));
}
window._imported = imported;

function trafficSample(s) {
  if (s.status !== "connected" && s.status !== "reconnecting") {
    lastTraffic = null;
    down.fill(0); up.fill(0);
    return;
  }
  const now = performance.now() / 1000;
  if (lastTraffic && now - lastTraffic.t < 0.9) return;
  if (lastTraffic) {
    const dt = now - lastTraffic.t;
    down = [...down.slice(1), Math.max(0, s.rx - lastTraffic.rx) / dt];
    up = [...up.slice(1), Math.max(0, s.tx - lastTraffic.tx) / dt];
  }
  lastTraffic = { t: now, rx: s.rx, tx: s.tx };
}
function drawTraffic() {
  const box = $("#traffic");
  if (!box || !lastTraffic) return;
  const top = Math.max(...down, ...up, 16 * 1024);
  const pts = (l) => l.map((v, i) => `${(i * 300) / 59},${52 - (v / top) * 48}`).join(" ");
  const cell = (name, rate, total) => h("div", {}, `${name} `, h("b", {}, size(rate)), _("/s"), h("small", { style: "display:block" }, _("{} in total", size(total))));
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 300 54");
  svg.setAttribute("preserveAspectRatio", "none");
  svg.setAttribute("aria-hidden", "true");
  svg.innerHTML = `<polygon class="down" stroke="none" points="0,54 ${pts(down)} 300,54"/><polyline class="down" style="fill:none" points="${pts(down)}"/><polyline class="up" points="${pts(up)}"/>`;
  box.replaceChildren(h("div.nums", {}, cell(_("Down"), down[59], lastTraffic.rx), cell(_("Up"), up[59], lastTraffic.tx)), svg);
}

function routing() {
  const listed = settings.split === "listed", key = listed ? "include_apps" : "exclude_apps";
  const remove = (list, v) => iconButton("trash", _("Remove"), () => call("EditList", list, "remove", v));
  const domains = (list, title, desc) => group(title, desc, card(
    h("form.row", { onsubmit: async (e) => {
      e.preventDefault();
      const input = e.target.elements[0], v = input.value.trim();
      if (!v) return;
      try { await rpc("EditList", list, "add", v); input.value = ""; input.blur(); reload(); } catch { toast(_("This is not a valid site name")); }
    } }, h("input.field.ltr", { type: "text", placeholder: "example.com", "aria-label": title, spellcheck: false }), h("button.btn", {}, _("Add"))),
    settings[list].map((d) => h("div.row", {}, h("div.t", {}, iso(d)), remove(list, d)))));
  return [
    group(_("Iranian sites"), "", card(
      toggle(_("Open without the VPN"), _(".ir domains and every address inside Iran"), settings.iran_direct, (v) => patch({ iran_direct: v })),
      h("div.row", {}, text(_("Iran address list"), _("Refresh it if a site is recognised wrongly")), h("button.btn", { onclick: async (e) => {
        e.target.disabled = true;
        const n = await call("UpdateLists");
        if (n !== undefined) toast(_("{} address ranges received", num(n)));
        e.target.disabled = false;
      } }, _("Update"))))),
    group(_("Apps"), settings.mode === "proxy" ? _("App rules have no effect in proxy mode. Set the proxy in each program instead.") : "", card(
      choice(_("What uses the VPN"), "", [["all", _("Everything except selected apps")], ["listed", _("Only selected apps and sites")]], settings.split, (v) => patch({ split: v })))),
    group(listed ? _("Only these apps use the VPN") : _("These apps bypass the VPN"), "", card(
      settings[key].length ? settings[key].map((m) => h("div.row", {}, icon("app"), text(iso(m.split(/[\\/:]/).pop().replace(/\.exe$/i, "")), iso(m)), remove(key, m))) : empty(_("No apps selected yet"))),
      iconButton("plus", _("Add an app"), () => chooseApp(key))),
    domains("direct_domains", _("Sites that bypass the VPN"), _("Subdomains are included")),
    domains("vpn_domains", _("Sites that always use the VPN"), _("Even if they are Iranian")),
  ];
}
async function chooseApp(key) {
  const apps = await call("runningApps");
  if (!apps) return;
  const list = h("div.list", {});
  const add = async (path) => {
    $("#dialog").close("");
    const m = await call("ResolveApp", path);
    if (m) call("EditList", key, "add", m);
  };
  const fill = (q) => {
    const rows = apps.filter((a) => (a.name + a.path).toLowerCase().includes(q.toLowerCase()))
      .map((a) => h("button.row", { type: "button", onclick: () => add(a.path) }, icon("app"), text(a.name, iso(a.path))));
    list.replaceChildren(...(rows.length ? rows : [empty(_("No app found"))]));
  };
  fill("");
  const r = await dialog(_("Choose an app"), h("div", { style: "display:grid;gap:10px" },
    h("div.dim", {}, _("These programs are running now. Start a program to see it here, or browse for its .exe file.")),
    h("input.field", { type: "search", placeholder: _("Search"), oninput: (e) => fill(e.target.value), onkeydown: (e) => { if (e.key === "Enter") e.preventDefault(); } }), list),
    [["", _("Cancel")], ["browse", _("Browse…")]]);
  if (r === "browse") {
    const path = await call("pickProgram");
    if (path) add(path);
  }
}

function hotspot() {
  const hs = settings.hotspot, on = hotspotPending ?? state.hotspot;
  const save = async (v) => {
    try {
      await rpc("UpdateSettings", JSON.stringify({ hotspot: v }));
      if (state.hotspot) toast(_("Turn the hotspot off and on to apply this"));
    } catch {
      toast(_("The name needs 1–32 characters, the password 8–63 Latin letters, digits or symbols"));
      reload();
    }
  };
  return [
    group("", "", card(
      toggle(_("Hotspot"), _("Share this computer's internet over Wi-Fi"), on, async (v) => {
        hotspotPending = v;
        render();
        await call(v ? "StartHotspot" : "StopHotspot");
        hotspotPending = null;
        reload();
      }, hotspotPending !== null),
      toggle(_("Connected devices use the VPN"), _("While this is on, Iranian sites use the VPN as well"), hs.via_vpn, (v) => patch({ hotspot: { via_vpn: v } })))),
    state.hotspot && qr.src ? group(_("Scan to connect"), _("Point your phone's camera at the code"), h("div.qr", {}, h("img", { src: qr.src, alt: _("Wi-Fi QR code") }))) : null,
    state.hotspot ? group(_("Connected devices"), "", card(clients.length
      ? clients.map((c) => h("div.row", {}, text(c.name || _("Unnamed device"), iso(`${c.ip}  ${c.mac}`)))) : empty(_("No device connected yet")))) : null,
    group(_("Network"), "", card(
      entry(_("Network name"), hs.ssid, (v) => save({ ssid: v }), { maxLength: 32, dir: "auto" }),
      entry(_("Password"), hs.password, (v) => save({ password: v }), { type: "password", maxLength: 63, onfocus: (e) => { e.target.type = "text"; }, }),
      choice(_("Band"), "", [["2.4", `${num("2.4")} ${_("GHz (longer range)")}`], ["5", `${num("5")} ${_("GHz (faster)")}`]], hs.band, (v) => save({ band: v })))),
  ];
}

function settingsPage() {
  const current = active(state.status) ? state.profile_id : "";
  const dns = (key, title) => entry(title, settings[key].join(" "), (v) => patch({ [key]: v.replaceAll(",", " ").split(/\s+/).filter(Boolean) }), { placeholder: _("Automatic") });
  const list = (kind, title, desc, none, label, add) => {
    const l = profiles.filter((p) => p.kind === kind);
    return group(title, desc, card(l.length ? l.map((p) => h("div.row", {},
      icon(p.id === current ? "check" : "shield"),
      kind === "subscription" ? h("button.t.open", { title: _("Show the servers"), onclick: () => showServers(p.id) }, p.name, h("small", {}, describe(p))) : text(p.name, describe(p)),
      p.online ? iconButton("refresh", _("Update the list"), async (e) => { const b = e.currentTarget; b.disabled = true; await updateList(p.id); b.disabled = false; }) : null,
      kind === "server" ? iconButton("speed", _("Test the speed"), (e) => testServer(p, e.currentTarget)) : null,
      iconButton("edit", _("Edit"), () => editProfile(p)), iconButton("trash", _("Delete"), () => deleteProfile(p)))) : empty(none)),
      iconButton("plus", label, add));
  };
  return [
    list("subscription", _("Subscriptions"), _("Lists of V2Ray servers that stay up to date"), _("No subscriptions yet"), _("Add a subscription"), () => addLinks(true)),
    list("server", _("Single servers"), _("V2Ray links: vless, vmess, trojan, ss, hysteria2, tuic"), _("No single servers yet"), _("Add a single server"), () => addLinks(false)),
    list("openvpn", "OpenVPN", _("Drop an .ovpn file here or add one"), _("No configs yet"), _("Add a file"), pickConfigs),
    group(_("Connection"), "", card(
      toggle(_("Connect automatically"), _("Use the last config when the computer starts"), settings.auto_connect, (v) => patch({ auto_connect: v })),
      toggle(_("Kill switch"), _("If the VPN stops unexpectedly, keep foreign traffic blocked so your real address does not leak"), settings.kill_switch, (v) => patch({ kill_switch: v })),
      entry(_("Proxy port"), String(settings.proxy_port), (v) => patch({ proxy_port: Number(v) }), { type: "number", min: 1024, max: 65535, style: "flex:0 0 110px" }))),
    group("DNS", _("Leave empty for automatic. Separate several addresses with spaces."), card(
      dns("vpn_dns", _("For foreign sites")), dns("direct_dns", _("For Iranian sites")))),
    group("", "", card(
      choice(_("Language"), "", [["auto", _("Automatic")], ["en", "English"], ["fa", "فارسی"]], local.lang || "auto", (v) => {
        local.lang = v;
        call("setLocal", "lang", v);
        setLanguage(v);
        render();
      }),
      h("button.row", { onclick: showLog }, text(_("Connection log"), _("Helps to find out why a connection fails"))))),
    h("p.dim", { style: "text-align:center" }, iso(`openinit ${local.version || ""}`)),
  ];
}
async function editProfile(p) {
  const name = h("input.field", { type: "text", value: p.name, dir: "auto", required: true });
  const user = h("input.field.ltr", { type: "text", value: p.username || "", autocomplete: "off" });
  const pass = h("input.field.ltr", { type: "password", autocomplete: "off" });
  const r = await dialog(_("Edit config"), h("div", { style: "display:grid;gap:12px" }, h("label", {}, _("Name"), name),
    p.need_auth ? [h("label", {}, _("Username"), user), h("label", {}, p.has_password ? _("New password (empty keeps the old one)") : _("Password"), pass)] : null),
    [["", _("Cancel")], ["save", _("Save"), "main"]]);
  if (r !== "save") return;
  if (name.value.trim() !== p.name) await call("RenameProfile", p.id, name.value);
  if (p.need_auth && pass.value) await call("SetCredentials", p.id, user.value, pass.value);
}
async function deleteProfile(p) {
  const r = await dialog(_("Delete this config?"), h("p", {}, p.kind === "openvpn" ? _("“{}” and its keys are removed from openinit. Your original file stays.", p.name) : _("“{}” is removed from openinit.", p.name)),
    [["", _("Cancel")], ["delete", _("Delete"), "bad"]]);
  if (r === "delete") call("DeleteProfile", p.id);
}
async function showLog() {
  let lines = [];
  const pre = h("pre", { tabindex: "0" });
  const load = async () => {
    const l = await rpc("GetLogs").catch(() => lines);
    if (l.length === lines.length && l.at(-1) === lines.at(-1) && lines.length) return;
    const end = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 40;
    lines = l;
    pre.textContent = l.join("\n") || _("Nothing recorded yet");
    if (end) pre.scrollTop = pre.scrollHeight;
  };
  const timer = setInterval(load, 1000);
  const r = await dialog(_("Connection log"), pre, [["", _("Close")], ["copy", _("Copy all"), "main"]], { wide: true, onopen: load });
  clearInterval(timer);
  if (r === "copy") copy(lines.join("\r\n"), _("Log copied. Remove the server address before you share it."));
}

async function askLogin() {
  const a = state && state.auth;
  if (!a) {
    if (authOpen) $("#dialog").close("gone");
    return;
  }
  if (authOpen) return;
  authOpen = true;
  const user = h("input.field.ltr", { type: "text", value: a.username, autocomplete: "off" });
  const pass = h("input.field.ltr", { type: "password", autocomplete: "off" });
  const code = h("input.field.ltr", { type: a.echo ? "text" : "password", autocomplete: "off" });
  const keep = h("input.switch", { type: "checkbox" });
  const isAuth = a.type === "Auth";
  const r = await dialog(_("Sign in to the VPN"), h("div", { style: "display:grid;gap:12px" },
    a.failed ? h("p.warn", {}, _("The previous username or password was not accepted.")) : null,
    isAuth ? h("label", {}, _("Username"), user) : null,
    h("label", {}, isAuth ? _("Password") : _("Private key password"), pass),
    a.challenge ? h("label", {}, a.challenge, code) : h("label.inline", {}, _("Remember"), keep)),
    [["", _("Cancel")], ["ok", _("Sign in"), "main"]], { onopen: () => (isAuth && !a.username ? user : pass).focus() });
  authOpen = false;
  if (r === "ok") call("SubmitAuth", user.value, pass.value, code.value, keep.checked);
  else if (r === "" && state && state.auth) call("Disconnect");
}

// ---- start ----
document.addEventListener("dragover", (e) => { e.preventDefault(); document.body.classList.add("drop"); });
document.addEventListener("dragleave", (e) => { if (!e.relatedTarget) document.body.classList.remove("drop"); });
document.addEventListener("drop", async (e) => {
  e.preventDefault();
  document.body.classList.remove("drop");
  for (const f of e.dataTransfer.files) imported(await call("importText", f.name, await f.text()));
});
document.addEventListener("contextmenu", (e) => { if (!e.target.closest("input,pre")) e.preventDefault(); });

setInterval(async () => {
  if (document.hidden) return;
  if (!state) return void (known || !pending.size ? reload() : 0);
  if (state.status === "connected" || state.status === "reconnecting") {
    const s = await rpc("GetState").catch(() => null);
    if (!s) return void reload();
    trafficSample(s);
    if (page === "home") drawTraffic();
  } else trafficSample(state);
  if (state.hotspot && page === "hotspot" && hotspotPending === null) {
    const before = JSON.stringify(clients);
    clients = await rpc("HotspotClients").catch(() => clients);
    if (JSON.stringify(clients) !== before) render();
  }
}, 1000);

(async () => {
  local = await rpc("getLocal");
  setLanguage(local.lang);
  await reload();
  if (state) trafficSample(state);
  rpc("ready");
})();
