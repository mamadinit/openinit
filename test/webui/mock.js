// A pretend service: enough behaviour to click through the whole window.
(() => {
  const q = new URLSearchParams(location.search);
  const db = {
    state: { status: q.get("state") || "connected", profile_id: "1", profile_name: "Frankfurt", server: "198.51.100.1", ip: "10.8.0.2", rx: 48e6, tx: 6e6, error_code: "", error: "", last_problem: "", other_vpn: "", step: "WAIT", auth: null, hotspot: q.get("page") === "hotspot", mode: "tunnel" },
    settings: { mode: q.get("mode") || "tunnel", kill_switch: true, iran_direct: true, split: "all", exclude_apps: ["C:\\Program Files\\Telegram Desktop\\Telegram.exe"], include_apps: [], direct_domains: ["example.org"], vpn_domains: [], vpn_dns: [], direct_dns: [], proxy_host: q.get("host") || "127.0.0.1", proxy_port: 1080, auto_connect: false, last_profile: "1", hotspot: { ssid: "openinit", password: "correct-horse", band: "2.4", via_vpn: true } },
    profiles: [{ id: "1", kind: "openvpn", name: "Frankfurt", server: "vpn.example.com", need_auth: true, username: "alice", has_password: true }, { id: "2", kind: "openvpn", name: "Helsinki", server: "fi.example.com" },
      { id: "3", kind: "subscription", name: "My servers", server: "panel.example.com", online: true, updated: Date.now() / 1000 - 300, selected: "", usage: true, used: 32e9, total: 100e9, expires: Date.now() / 1000 + 20 * 86400,
        servers: ["Germany 1", "Germany 2 🇩🇪", "Finland", "Netherlands CDN", "Turkey", "France", "Sweden", "Austria", "سرور ایران", "USA"].map((name, i) => ({ name, type: i % 3 ? "Vless" : "Trojan", delay: 0 })) },
      { id: "4", kind: "server", name: "Backup", server: "203.0.113.9", selected: "", servers: [{ name: "Backup", type: "Vless", delay: 0 }] }],
    local: { lang: q.get("lang") || "en", version: "1.4.0" },
  };
  if (db.state.status === "auth") db.state.auth = { type: "Auth", username: "", challenge: "", echo: false, failed: true };
  if (db.state.status === "none") { db.state.status = "disconnected"; db.profiles = []; }
  const fail = (code, msg) => { throw { code, msg }; };
  const later = (ms, f) => setTimeout(() => { f(); window._changed(); }, ms);
  const merge = (a, b) => { for (const k in b) b[k] && typeof b[k] === "object" && !Array.isArray(b[k]) ? merge(a[k], b[k]) : (a[k] = b[k]); };
  const api = {
    getLocal: () => db.local, setLocal: (k, v) => { db.local[k] = v; }, ready() {}, setSystemProxy: () => true,
    setTray() {}, attention() {}, exit() { document.title = "exited"; }, openPage(n) { document.title = n; },
    GetState() { db.state.proxy_lan = db.settings.proxy_host === "0.0.0.0" && db.settings.mode !== "tunnel" ? ["192.168.1.5"] : []; if (db.state.status === "connected") { db.state.rx += 2e5 + Math.random() * 9e5; db.state.tx += 3e4 + Math.random() * 1e5; } return db.state; },
    GetSettings: () => db.settings, ListProfiles: () => db.profiles, GetLogs: () => ["connecting to Frankfurt", "connected, address 10.8.0.2"],
    UpdateSettings(p) { const v = JSON.parse(p); if (v.hotspot && v.hotspot.password && v.hotspot.password.length < 8) fail("invalid", "short"); merge(db.settings, v); db.state.mode = db.settings.mode; },
    EditList(l, op, v) {
      if (op === "set") {
        const all = v.split(/[\n,]+/).map((x) => x.trim()).filter(Boolean), bad = all.filter((x) => x.includes("*"));
        if (bad.length) fail("bad_list", "not valid: " + bad.join(", "));
        db.settings[l] = [...new Set(all)];
        return;
      }
      if (!/[.\\]/.test(v)) fail("invalid", "bad name"); db.settings[l] = op === "add" ? [...db.settings[l], v] : db.settings[l].filter((x) => x !== v); },
    Connect(id) { db.state.status = "connecting"; db.state.error_code = ""; db.state.profile_id = id; db.settings.last_profile = id;
      const p = db.profiles.find((x) => x.id === id), v2 = p.kind !== "openvpn"; db.state.ip = v2 ? "" : "10.8.0.2"; db.state.server = v2 ? p.selected || p.servers[0].name : "198.51.100.1"; later(1200, () => { db.state.status = "connected"; }); },
    Disconnect() { db.state.status = "disconnected"; db.state.auth = null; }, SubmitAuth() { db.state.auth = null; api.Connect("1"); },
    RenameProfile(id, n) { db.profiles.find((p) => p.id === id).name = n; }, SetCredentials() {}, DeleteProfile(id) { db.profiles = db.profiles.filter((p) => p.id !== id); },
    runningApps: () => [{ name: "Google Chrome", path: "C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe" }, { name: "Steam", path: "C:\\Program Files (x86)\\Steam\\steam.exe" }],
    ResolveApp: (p) => p, pickProgram: () => "C:\\Games\\game.exe", UpdateLists: () => 1754,
    pickConfigs() { const p = { id: String(Date.now()), kind: "openvpn", name: "Paris", server: "fr.example.com" }; db.profiles.push(p); return [{ profile: p, warnings: [], added: 1 }]; },
    AddServers(t, n) {
      if (/^https?:/.test(t)) fail("is_subscription", "");
      const l = t.split(/\s+/).filter((x) => x.includes("://"));
      if (!l.length) fail("bad_link", "no server in this text");
      const out = l.map((x, i) => ({ id: "s" + Date.now() + i, kind: "server", name: (l.length === 1 && n) || decodeURIComponent(x.split("#")[1] || "Server"), server: "203.0.113.9", selected: "", servers: [{ name: "x", type: "Vless", delay: 0 }] }));
      db.profiles.push(...out);
      return out;
    },
    SaveProxyServer(id, n, json) {
      const m = JSON.parse(json);
      if (/\s/.test(m.server)) fail("bad_proxy", "the address of the server is not valid");
      const old = db.profiles.find((p) => p.id === id), has = !!m.password || !!(old && old.has_password);
      delete m.password;
      const p = Object.assign(old || { id: "m" + Date.now(), kind: "server", selected: "" }, { name: n || m.server, server: m.server, has_password: has, manual: m, servers: [{ name: n, type: m.type === "http" ? "Http" : "Socks5", delay: 0 }] });
      if (!old) db.profiles.push(p);
      return p;
    },
    AddSubscription(t, n) {
      if (!/^https?:/.test(t)) fail(t.includes("://") ? "is_server" : "bad_link", "");
      const p = { id: "u" + Date.now(), kind: "subscription", name: n || "New list", server: new URL(t).hostname, online: true, selected: "", servers: [{ name: "A", type: "Vless", delay: 0 }] };
      db.profiles.push(p);
      return p;
    },
    UpdateSubscription: (id) => db.profiles.find((p) => p.id === id),
    SelectServer(id, name) { const p = db.profiles.find((x) => x.id === id); p.selected = name; if (db.state.profile_id === id) db.state.server = name || p.servers[0].name; },
    TestServers(id) { const p = db.profiles.find((x) => x.id === id); p.servers.forEach((s, i) => { s.delay = i % 4 === 3 ? -1 : 90 + ((i * 137) % 600); }); return p.servers; },
    importText: (n) => [{ error: `${n}: no remote server` }],
    StartHotspot() { db.state.hotspot = true; }, StopHotspot() { db.state.hotspot = false; },
    HotspotClients: () => [{ name: "", ip: "192.168.137.24", mac: "02:00:5e:10:00:01" }],
    qr: () => "data:image/svg+xml," + encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 8 8"><path d="M0 0h3v3H0zM5 0h3v3H5zM0 5h3v3H0zM4 4h1v1H4zM6 5h1v2H6z"/></svg>'),
    startService() { fail("denied", "pretend"); },
  };
  window._call = (id, method, args) => setTimeout(() => {
    try {
      if (!api[method]) fail("internal", "no such method: " + method);
      const v = api[method](...JSON.parse(args));
      window._done(id, true, v === undefined ? null : JSON.parse(JSON.stringify(v)));
      if (!/^(Get|List|get|Hotspot|qr|ready|running)/.test(method)) window._changed();
    } catch (e) { window._done(id, false, e.code ? e : { code: "internal", msg: String(e) }); }
  }, 30);
  if (q.get("page")) addEventListener("load", () => setTimeout(() => document.querySelectorAll("nav button")[["home", "routing", "hotspot", "settings"].indexOf(q.get("page"))].click(), 400));
})();
