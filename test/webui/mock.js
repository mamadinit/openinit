// A pretend service: enough behaviour to click through the whole window.
(() => {
  const q = new URLSearchParams(location.search);
  const db = {
    state: { status: q.get("state") || "connected", profile_id: "1", profile_name: "Frankfurt", server: "198.51.100.1", ip: "10.8.0.2", rx: 48e6, tx: 6e6, error_code: "", error: "", last_problem: "", other_vpn: "", step: "WAIT", auth: null, hotspot: q.get("page") === "hotspot", mode: "tunnel" },
    settings: { mode: q.get("mode") || "tunnel", kill_switch: true, iran_direct: true, split: "all", exclude_apps: ["C:\\Program Files\\Telegram Desktop\\Telegram.exe"], include_apps: [], direct_domains: ["example.org"], vpn_domains: [], vpn_dns: [], direct_dns: [], proxy_port: 1080, auto_connect: false, last_profile: "1", hotspot: { ssid: "openinit", password: "correct-horse", band: "2.4", via_vpn: true } },
    profiles: [{ id: "1", name: "Frankfurt", server: "vpn.example.com", need_auth: true, username: "alice", has_password: true }, { id: "2", name: "Helsinki", server: "fi.example.com" }],
    local: { lang: q.get("lang") || "en", version: "1.1.0" },
  };
  if (db.state.status === "auth") db.state.auth = { type: "Auth", username: "", challenge: "", echo: false, failed: true };
  if (db.state.status === "none") { db.state.status = "disconnected"; db.profiles = []; }
  const fail = (code, msg) => { throw { code, msg }; };
  const later = (ms, f) => setTimeout(() => { f(); window._changed(); }, ms);
  const merge = (a, b) => { for (const k in b) b[k] && typeof b[k] === "object" && !Array.isArray(b[k]) ? merge(a[k], b[k]) : (a[k] = b[k]); };
  const api = {
    getLocal: () => db.local, setLocal: (k, v) => { db.local[k] = v; }, ready() {}, setSystemProxy: () => true,
    GetState() { if (db.state.status === "connected") { db.state.rx += 2e5 + Math.random() * 9e5; db.state.tx += 3e4 + Math.random() * 1e5; } return db.state; },
    GetSettings: () => db.settings, ListProfiles: () => db.profiles, GetLogs: () => ["connecting to Frankfurt", "connected, address 10.8.0.2"],
    UpdateSettings(p) { const v = JSON.parse(p); if (v.hotspot && v.hotspot.password && v.hotspot.password.length < 8) fail("invalid", "short"); merge(db.settings, v); db.state.mode = db.settings.mode; },
    EditList(l, op, v) { if (!/[.\\]/.test(v)) fail("invalid", "bad name"); db.settings[l] = op === "add" ? [...db.settings[l], v] : db.settings[l].filter((x) => x !== v); },
    Connect(id) { db.state.status = "connecting"; db.state.error_code = ""; db.state.profile_id = id; later(1200, () => { db.state.status = "connected"; }); },
    Disconnect() { db.state.status = "disconnected"; db.state.auth = null; }, SubmitAuth() { db.state.auth = null; api.Connect("1"); },
    RenameProfile(id, n) { db.profiles.find((p) => p.id === id).name = n; }, SetCredentials() {}, DeleteProfile(id) { db.profiles = db.profiles.filter((p) => p.id !== id); },
    runningApps: () => [{ name: "Google Chrome", path: "C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe" }, { name: "Steam", path: "C:\\Program Files (x86)\\Steam\\steam.exe" }],
    ResolveApp: (p) => p, pickProgram: () => "C:\\Games\\game.exe", UpdateLists: () => 1754,
    pickConfigs() { const p = { id: String(Date.now()), name: "Paris", server: "fr.example.com" }; db.profiles.push(p); return [{ profile: p, warnings: [] }]; },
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
