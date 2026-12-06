// Renders the README images from real upstream-trace output.
//
//   make build && node docs/images/make-images.mjs
//
// Needs Node 18+ and Google Chrome (headless, for HTML → PNG).
// Every number in the images comes from running bin/upstream-trace on
// examples/checkout-spans.ndjson, so the images stay true to the tool.
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync, existsSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const repo = resolve(here, "../..");
const bin = join(repo, "bin/upstream-trace");
const example = join(repo, "examples/checkout-spans.ndjson");
const build = join(here, ".build");
mkdirSync(build, { recursive: true });

const chrome = process.env.CHROME || [
  "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  "/usr/bin/google-chrome", "/usr/bin/chromium",
].find(existsSync);
if (!chrome) throw new Error("Chrome not found; set CHROME=/path/to/chrome");

const run = (...a) => execFileSync(bin, [...a, example], { encoding: "utf8" });
const json = (...a) => JSON.parse(run(...a, "--json"));
const esc = (s) => String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");

// 2019 Facebook-internal-tool palette: blue chrome, grey canvas, white cards.
const C = {
  blue: "#1877F2", blueDark: "#166FE5", navy: "#4267B2", canvas: "#F0F2F5",
  card: "#FFFFFF", border: "#DADDE1", text: "#1C1E21", sub: "#606770", faint: "#BEC3C9",
  red: "#FA383E", redBg: "#FFEBEE", green: "#42B72A", amber: "#F7B928", teal: "#2ABBA7",
};
const FONT = `-apple-system, BlinkMacSystemFont, 'Segoe UI', Helvetica, Arial, sans-serif`;
const MONO = `'SF Mono', Menlo, Monaco, Consolas, monospace`;

const page = (body, w) => `<!doctype html><html><head><meta charset="utf-8"><style>
*{box-sizing:border-box;margin:0;padding:0}
html,body{width:${w}px;background:${C.canvas};font-family:${FONT};color:${C.text};-webkit-font-smoothing:antialiased}
.wrap{padding:28px}
.card{background:${C.card};border:1px solid ${C.border};border-radius:8px;box-shadow:0 1px 2px rgba(0,0,0,.1);overflow:hidden}
.bar{background:${C.navy};color:#fff;height:44px;display:flex;align-items:center;padding:0 16px;gap:12px;font-weight:600;font-size:15px}
.bar .logo{width:26px;height:26px;border-radius:6px}
.bar .crumb{font-weight:400;opacity:.8}
.bar .search{margin-left:auto;background:rgba(255,255,255,.16);border-radius:4px;padding:5px 12px;font-weight:400;font-size:13px;min-width:260px;font-family:${MONO}}
.hd{padding:14px 18px;border-bottom:1px solid ${C.border};display:flex;align-items:baseline;gap:12px}
.hd h2{font-size:16px;font-weight:700}
.hd .meta{color:${C.sub};font-size:13px}
.pill{display:inline-block;font-size:11px;font-weight:700;padding:2px 7px;border-radius:10px;letter-spacing:.3px}
.pill.err{background:${C.redBg};color:${C.red}}
.pill.ok{background:#E7F3FF;color:${C.blue}}
</style></head><body>${body}</body></html>`;

function shoot(name, html, w) {
  const f = join(build, `${name}.html`);
  writeFileSync(f, html);
  // First pass: let Chrome lay the page out and report its real height.
  writeFileSync(f, html.replace("</body>", `<script>document.title="H"+Math.ceil(document.body.getBoundingClientRect().height)</script></body>`));
  const dom = execFileSync(chrome, ["--headless=new", "--disable-gpu", `--window-size=${w},4000`, "--dump-dom", `file://${f}`], { encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] });
  const h = +dom.match(/<title>H(\d+)<\/title>/)[1];
  writeFileSync(f, html);
  const out = join(here, `${name}.png`);
  execFileSync(chrome, ["--headless=new", "--disable-gpu", "--hide-scrollbars", "--force-device-scale-factor=2",
    `--window-size=${w},${h}`, `--screenshot=${out}`, `file://${f}`], { stdio: "ignore" });
  console.log("wrote", out.replace(repo + "/", ""));
}

const logoSrc = existsSync(join(here, "logo.png")) ? "logo.png" : null;
const logoTag = (cls = "logo") => logoSrc ? `<img class="${cls}" src="file://${join(here, logoSrc)}">` : "";

// ---------- 1. Terminal: paths + blame ----------
function colorize(text, services) {
  const svc = new RegExp(`(?<![\\w-])(${services.map((s) => s.replace(/[()]/g, "\\$&")).join("|")})(?![\\w-])`, "g");
  return text.split("\n").map((line) => {
    let l = esc(line);
    if (/^\$ /.test(line)) return `<span style="color:#98C379">$</span> <span style="color:#E5E5E5">${l.slice(2)}</span>`;
    if (/^(COUNT|SERVICE)/.test(line)) return `<span style="color:#7F848E">${l}</span>`;
    if (/^(Upstream|Where|Trace|Downstream)/.test(line)) return `<span style="color:#E5E5E5;font-weight:700">${l}</span>`;
    l = l.replace(/(ERROR|\d+ err \(\d+%\))/g, `<span style="color:#FF6B6B">$1</span>`);
    l = l.replace(/([├└│─]+)/g, `<span style="color:#5C6370">$1</span>`);
    l = l.replace(/→/g, `<span style="color:#61AFEF">→</span>`);
    l = l.replace(svc, `<span style="color:#7CB7FF">$1</span>`);
    l = l.replace(/(p\d\d \d+ms|\+[\d.]+(?:ms|µs)|\b\d+ms\b)/g, `<span style="color:#D19A66">$1</span>`);
    return l;
  }).join("\n");
}

const services = run("services").trim().split("\n").slice(1).map((l) => l.split(/\s+/)[0]).concat(["(unknown)"]);
function terminal(name, title, cmds, w = 1000) {
  const text = cmds.map((c) => `$ upstream-trace ${c.join(" ")} examples/checkout-spans.ndjson\n` + run(...c).trimEnd()).join("\n\n");
  shoot(name, page(`<div class="wrap">
    <div style="background:#1E2127;border-radius:10px;box-shadow:0 12px 32px rgba(0,0,0,.25),0 0 0 1px rgba(0,0,0,.2);overflow:hidden">
      <div style="height:36px;background:#2C313A;display:flex;align-items:center;padding:0 14px;gap:8px">
        <span style="width:12px;height:12px;border-radius:50%;background:#FF5F56"></span>
        <span style="width:12px;height:12px;border-radius:50%;background:#FFBD2E"></span>
        <span style="width:12px;height:12px;border-radius:50%;background:#27C93F"></span>
        <span style="flex:1;text-align:center;color:#9DA5B4;font-size:13px;margin-right:52px">${esc(title)}</span>
      </div>
      <pre style="padding:18px 22px;font:14px/21px ${MONO};color:#ABB2BF">${colorize(text, services)}</pre>
    </div></div>`, w), w);
}

terminal("terminal-paths", "upstream-trace — paths & blame", [["paths", "--service", "checkout"], ["blame", "--service", "checkout"]]);
terminal("terminal-trees", "upstream-trace — callers & tree", [["callers", "--service", "checkout"], ["tree", "--trace", "t0017"]]);

// ---------- 2. Trace waterfall (span timeline) ----------
{
  const traceId = "t0017";
  const spans = readFileSync(example, "utf8").split("\n").filter((l) => l.includes(`"${traceId}"`)).map((l) => JSON.parse(l));
  const t0 = Math.min(...spans.map((s) => Date.parse(s.start) * 1000 + Number(s.start.match(/\.(\d+)/)?.[1]?.padEnd(6, "0").slice(3) ?? 0)));
  const us = (s) => Date.parse(s.start) * 1000 + Number(s.start.match(/\.(\d+)/)?.[1]?.padEnd(6, "0").slice(3) ?? 0) - t0;
  const byId = Object.fromEntries(spans.map((s) => [s.span_id, s]));
  const depth = (s) => (s.parent_id && byId[s.parent_id] ? 1 + depth(byId[s.parent_id]) : 0);
  // Order as a depth-first tree, children by start time.
  const kids = (id) => spans.filter((s) => (s.parent_id || null) === id).sort((a, b) => us(a) - us(b));
  const ordered = []; const walk = (id) => kids(id).forEach((s) => { ordered.push(s); walk(s.span_id); }); walk(null);
  const total = Math.max(...spans.map((s) => us(s) + s.duration_ms * 1000));
  // The blame origin: an error span with no erroring children.
  const origin = ordered.find((s) => s.error && !kids(s.span_id).some((k) => k.error));
  const hue = {}; const palette = [C.blue, C.teal, "#8C72CB", C.amber, "#54C7EC", C.green, "#6D84B4", "#A3CE71", "#F5A623"];
  [...new Set(ordered.map((s) => s.service))].forEach((s, i) => (hue[s] = palette[i % palette.length]));
  const W = 1200, labelW = 380, barW = W - 56 - labelW - 40;
  const fmt = (ms) => (ms >= 1 || ms === 0 ? `${+ms.toFixed(1)}ms` : `${Math.round(ms * 1000)}µs`);
  const ticks = [0, 0.25, 0.5, 0.75, 1].map((f) => `<div style="position:absolute;left:${f * 100}%;top:0;bottom:0;border-left:1px solid ${f ? "#EBEDF0" : C.border}"></div>
     <div style="position:absolute;left:${f * 100}%;top:-22px;transform:translateX(${f === 1 ? "-100%" : f ? "-50%" : "0"});font-size:11px;color:${C.sub}">${fmt((total / 1000) * f)}</div>`).join("");
  const rows = ordered.map((s) => {
    const d = depth(s), st = us(s) / total, wd = Math.max((s.duration_ms * 1000) / total, 0.004), isO = s === origin;
    const col = s.error ? C.red : hue[s.service];
    return `<div style="display:flex;align-items:center;height:38px;border-bottom:1px solid #F2F3F5;${isO ? `background:${C.redBg}` : ""}">
      <div style="width:${labelW}px;padding-left:${16 + d * 18}px;display:flex;align-items:center;gap:8px;white-space:nowrap;overflow:hidden">
        <span style="width:4px;height:22px;border-radius:2px;background:${hue[s.service]}"></span>
        <span style="font-weight:600;font-size:13px">${esc(s.service)}</span>
        <span style="color:${C.sub};font-size:13px">${esc(s.operation)}</span>
        ${s.error ? `<span class="pill err">${isO ? "ORIGIN" : "ERROR"}</span>` : ""}
      </div>
      <div style="position:relative;width:${barW}px;height:38px">
        ${[0.25, 0.5, 0.75].map((f) => `<div style="position:absolute;left:${f * 100}%;top:0;bottom:0;border-left:1px solid #F2F3F5"></div>`).join("")}
        <div style="position:absolute;top:11px;height:16px;left:${st * 100}%;width:${wd * 100}%;background:${col};border-radius:3px;${s.error && !isO ? "opacity:.55" : ""}"></div>
        <div style="position:absolute;top:11px;line-height:16px;font-size:12px;color:${C.sub};${st + wd > 0.8 ? `right:${(1 - st) * 100 + 0.6}%` : `left:calc(${(st + wd) * 100}% + 6px)`};white-space:nowrap">${fmt(s.duration_ms)}</div>
      </div></div>`;
  }).join("");
  shoot("trace-waterfall", page(`<div class="wrap"><div class="card">
    <div class="bar">${logoTag()}upstream-trace <span class="crumb">/ traces / ${traceId}</span><span class="search">tree --trace ${traceId}</span></div>
    <div class="hd"><h2>Trace ${traceId}</h2><span class="meta">${spans.length} spans · ${fmt(total / 1000)} · ${new Set(spans.map((s) => s.service)).size} services</span>
      <span style="margin-left:auto;font-size:13px;color:${C.sub}">Failure started in <b style="color:${C.red}">${esc(origin.service)} ${esc(origin.operation)}</b></span></div>
    <div style="display:flex;padding-top:34px;border-bottom:1px solid ${C.border}">
      <div style="width:${labelW}px;padding:0 16px 8px;font-size:11px;font-weight:700;color:${C.sub};letter-spacing:.5px">SERVICE · OPERATION</div>
      <div style="position:relative;width:${barW}px">${ticks}</div></div>
    ${rows}</div></div>`, W), W);
}

// ---------- 3. Upstream / downstream call graph ----------
{
  const up = json("callers", "--service", "checkout");
  const down = json("deps", "--service", "checkout");
  const W = 1300, H = 560, cx = W / 2, cy = H / 2 + 20;
  const nodeW = 196, nodeH = 58;
  const nodes = []; const edges = [];
  const place = (tree, dir, x0) => {
    // Lay out columns outward from checkout; dir -1 = upstream (left), +1 = downstream (right).
    const cols = [];
    const visit = (n, lvl, parent) => {
      (cols[lvl] ||= []).push({ n, parent });
      (n.children || []).forEach((c) => visit(c, lvl + 1, n));
    };
    (tree.children || []).forEach((c) => visit(c, 0, tree));
    cols.forEach((col, lvl) => {
      const x = x0 + dir * (lvl + 1) * 272;
      const gap = Math.min(110, (H - 120) / col.length);
      col.forEach(({ n, parent }, i) => {
        const y = cy + (i - (col.length - 1) / 2) * gap;
        n._x = x; n._y = y; nodes.push({ n, dir });
        edges.push({ from: dir < 0 ? n : parent, to: dir < 0 ? parent : n, count: n.count, errors: n.errors, dir });
      });
    });
  };
  up._x = down._x = cx; up._y = down._y = cy;
  place(up, -1, cx); place(down, 1, cx);
  const maxC = up.count;
  const edgeSvg = edges.map((e) => {
    const x1 = e.from._x + nodeW / 2, y1 = e.from._y, x2 = e.to._x - nodeW / 2, y2 = e.to._y, mx = (x1 + x2) / 2;
    const w = 2 + 12 * (e.count / maxC), err = e.errors > 0;
    const col = e.dir < 0 ? (err ? C.red : C.blue) : C.faint;
    return `<path d="M${x1},${y1} C${mx},${y1} ${mx},${y2} ${x2 - 8},${y2}" fill="none" stroke="${col}" stroke-opacity="${e.dir < 0 ? 0.55 : 0.9}" stroke-width="${w}" stroke-linecap="round"/>
      <path d="M${x2 - 10},${y2 - 6} L${x2},${y2} L${x2 - 10},${y2 + 6}" fill="none" stroke="${col}" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"/>
      <text x="${e.dir < 0 ? x1 + 10 : x2 - 16}" y="${(e.dir < 0 ? y1 : y2) - w / 2 - 7}" text-anchor="${e.dir < 0 ? "start" : "end"}" font-size="12" fill="${C.sub}" font-weight="600" paint-order="stroke" stroke="#fff" stroke-width="5" stroke-linejoin="round">${e.count} req${err ? ` · <tspan fill="${C.red}">${e.errors} err</tspan>` : ""}</text>`;
  }).join("");
  const box = (n, kind) => {
    const x = n._x - nodeW / 2, y = n._y - nodeH / 2;
    const center = kind === "center", upstream = kind === "up";
    const fill = center ? C.blue : "#fff", stroke = center ? C.blueDark : upstream ? C.border : "#E4E6EB";
    const tc = center ? "#fff" : upstream ? C.text : C.sub, sc = center ? "rgba(255,255,255,.85)" : C.sub;
    const rate = n.count ? Math.round((100 * n.errors) / n.count) : 0;
    return `<g><rect x="${x}" y="${y}" width="${nodeW}" height="${nodeH}" rx="8" fill="${fill}" stroke="${stroke}" filter="url(#sh)"/>
      ${n.errors && !center ? `<rect x="${x}" y="${y}" width="4" height="${nodeH}" rx="2" fill="${C.red}"/>` : ""}
      <text x="${n._x}" y="${n._y - 4}" text-anchor="middle" font-size="15" font-weight="700" fill="${tc}">${esc(n.service)}</text>
      <text x="${n._x}" y="${n._y + 15}" text-anchor="middle" font-size="11.5" fill="${sc}">p95 ${n.p95_ms}ms${n.errors ? ` · ${rate}% err` : ""}</text></g>`;
  };
  const svg = `<svg width="${W - 56}" height="${H}" viewBox="0 0 ${W} ${H}" font-family="${FONT}">
    <defs><filter id="sh" x="-10%" y="-10%" width="120%" height="140%"><feDropShadow dx="0" dy="1" stdDeviation="1.2" flood-opacity=".15"/></filter></defs>
    <text x="${cx - 136}" y="36" text-anchor="middle" font-size="12" font-weight="700" fill="${C.blue}" letter-spacing="1">◀ UPSTREAM · WHO CALLED IT</text>
    <text x="${cx + 136}" y="36" text-anchor="middle" font-size="12" font-weight="700" fill="${C.sub}" letter-spacing="1">DOWNSTREAM · WHAT IT CALLS ▶</text>
    <line x1="${cx}" y1="50" x2="${cx}" y2="${H - 10}" stroke="${C.border}" stroke-dasharray="4 5"/>
    ${edgeSvg}${nodes.map(({ n, dir }) => box(n, dir < 0 ? "up" : "down")).join("")}${box(up, "center")}</svg>`;
  shoot("call-graph", page(`<div class="wrap"><div class="card">
    <div class="bar">${logoTag()}upstream-trace <span class="crumb">/ services / checkout</span><span class="search">callers --service checkout</span></div>
    <div class="hd"><h2>checkout</h2><span class="meta">${up.count} requests · ${up.errors} errors (${Math.round((100 * up.errors) / up.count)}%) · p50 ${up.p50_ms}ms · p95 ${up.p95_ms}ms</span>
      <span style="margin-left:auto"><span class="pill ok">EDGE WIDTH = REQUESTS</span></span></div>
    ${svg}</div></div>`, W), W);
}

// ---------- 4. Banner ----------
{
  const W = 1280, H = 400;
  shoot("banner", page(`<div style="width:${W}px;height:${H}px;position:relative;overflow:hidden;background:linear-gradient(135deg,${C.navy} 0%,${C.blue} 100%)">
    <svg width="${W}" height="${H}" style="position:absolute;inset:0;opacity:.13">
      ${Array.from({ length: 14 }, (_, i) => `<line x1="${700 + i * 50}" y1="${H}" x2="${780 + i * 42}" y2="0" stroke="#fff" stroke-width="1"/>`).join("")}
      ${Array.from({ length: 22 }, (_, i) => { const x = 720 + ((i * 97) % 520), y = 30 + ((i * 61) % 340); return `<circle cx="${x}" cy="${y}" r="${4 + (i % 3) * 2}" fill="#fff"/>`; }).join("")}
    </svg>
    <div style="position:absolute;left:90px;top:0;bottom:0;display:flex;align-items:center;gap:40px">
      ${logoSrc ? `<img src="file://${join(here, logoSrc)}" style="width:190px;height:190px;border-radius:40px;box-shadow:0 14px 40px rgba(0,0,0,.28)">` : ""}
      <div style="color:#fff">
        <div style="font-size:64px;font-weight:800;letter-spacing:-1.5px">upstream-trace</div>
        <div style="font-size:24px;opacity:.92;margin-top:8px;max-width:640px;line-height:1.35">Who called this service, by which paths — and where did the failures start?</div>
        <div style="margin-top:22px;display:flex;gap:10px;font:600 14px ${MONO}">
          ${["paths", "callers", "deps", "blame", "tree"].map((c) => `<span style="background:rgba(255,255,255,.18);border:1px solid rgba(255,255,255,.3);border-radius:6px;padding:5px 12px">${c}</span>`).join("")}
        </div>
      </div>
    </div></div>`, W), W);
}
