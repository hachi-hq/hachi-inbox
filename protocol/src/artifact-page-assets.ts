// The sandbox's two static files for Pages (task #305): the one source of truth, served by the cloud's sandbox and the
// web's mock alike (decision D5). They began as design/html-artifacts/hachi-ui.css and _bridge.js, which stay only as
// the reference and are read by no code. Kept apart from artifact-page.ts so the web pane's bundle, which imports that
// file, never carries these strings.
//
// The bridge's three changes from the reference: (1) at start it reads #theme=light|dark from its address (the app adds
// it to the frame's src) and sets <html data-theme> before the first paint; (2) it takes a theme message only from its
// parent and only "light" or "dark"; (3) window.hachi is frozen, so the page cannot swap copy for something else.

/** The house style a Page links with <link rel="stylesheet" href="hachi-ui.css">: the app's tokens (light and dark) and a few parts. */
export const HACHI_UI_CSS = `/* hachi-ui.css: served at hachi-ui.css (relative) by the sandbox (task #305). The app's own tokens (light + dark), a few semantic parts. */
:root{color-scheme:light dark;
 --bg:oklch(1 0 0);--card:oklch(1 0 0);--fg:oklch(.2 .006 270);--muted:oklch(.45 .008 270);--hint:oklch(.54 .008 270);
 --line:oklch(.2 .006 270/.06);--line-strong:oklch(.2 .006 270/.13);--fill:oklch(.2 .006 270/.035);--fill-m:oklch(.2 .006 270/.06);--ink:oklch(.22 .006 270);--on-ink:#fff;
 --ok:oklch(.366 .06 130.11);--ok-soft:oklch(.9492 .0809 130.43);--warn:oklch(.361 .076 55.55);--warn-soft:oklch(.9413 .0275 40.2);--bad:oklch(.5154 .1715 32.56);--bad-soft:oklch(.9259 .0344 20);
 --r:14px;--r-s:10px;--font:"Inter Variable",-apple-system,BlinkMacSystemFont,"SF Pro Text","PingFang SC","Hiragino Sans GB","Microsoft YaHei",system-ui,sans-serif}
/* the app's theme, not only the system's, picks the browser's own controls and scrollbars (task #305 review) */
:root[data-theme=light]{color-scheme:light}:root[data-theme=dark]{color-scheme:dark}
:root[data-theme=dark]{--bg:#000;--card:oklch(.183 0 0);--fg:oklch(.95 0 0);--muted:oklch(.74 0 0);--hint:oklch(.62 0 0);
 --line:oklch(1 0 0/.055);--line-strong:oklch(1 0 0/.11);--fill:oklch(1 0 0/.03);--fill-m:oklch(1 0 0/.055);--ink:oklch(.95 0 0);--on-ink:#000;
 --ok:oklch(.86 .12 130);--ok-soft:oklch(.4997 .1193 153.22/.18);--warn:oklch(.82 .12 55);--warn-soft:oklch(.5204 .1197 50.16/.18);--bad:oklch(.7996 .1009 24.79);--bad-soft:oklch(.5509 .1903 29.01/.18)}
*{box-sizing:border-box}
html,body{margin:0;background:var(--bg);color:var(--fg);font:400 13.5px/20px var(--font);-webkit-font-smoothing:antialiased}
main{max-width:46rem;margin:0 auto;padding:24px}
h1{font-size:20px;line-height:28px;font-weight:700;margin:0}
h2{font-size:15px;line-height:22px;font-weight:600;margin:24px 0 8px}
p{margin:6px 0}
a{color:inherit;text-decoration:underline;text-decoration-color:var(--line-strong);text-underline-offset:2px}
.muted{color:var(--muted)}.hint{color:var(--hint)}.small{font-size:12px;line-height:17px}
.row{display:flex;align-items:center;gap:8px}.grow{flex:1;min-width:0}
/* band: the one line that matters, at the top */
.band{display:block;padding:12px 14px;border-radius:var(--r);margin:16px 0}
.band.ok{background:var(--ok-soft);color:var(--ok)}.band.warn{background:var(--warn-soft);color:var(--warn)}.band.bad{background:var(--bad-soft);color:var(--bad)}
.band b{display:block;font-weight:600}
/* stats */
.stats{display:grid;grid-template-columns:repeat(auto-fit,minmax(96px,1fr));gap:8px;margin:12px 0}
.stat{border:1px solid var(--line-strong);border-radius:var(--r);padding:10px 12px;background:var(--card)}
.stat .n{font-size:22px;line-height:28px;font-weight:700;font-variant-numeric:tabular-nums}.stat .l{font-size:12px;color:var(--muted)}
.stat.warn .n{color:var(--warn)}.stat.ok .n{color:var(--ok)}.stat.bad .n{color:var(--bad)}
/* card */
.card{border:1px solid var(--line-strong);border-radius:var(--r);background:var(--card);overflow:hidden;margin:8px 0}
.card>.item{padding:12px 14px;border-top:1px solid var(--line)}.card>.item:first-child{border-top:0}
/* badge */
.badge{display:inline-flex;align-items:center;height:20px;padding:0 8px;border-radius:999px;font-size:12px;font-weight:500;background:var(--fill-m);color:var(--muted);white-space:nowrap}
.badge.ok{background:var(--ok-soft);color:var(--ok)}.badge.warn{background:var(--warn-soft);color:var(--warn)}.badge.bad{background:var(--bad-soft);color:var(--bad)}
/* tabs (no script needed: radio + label) */
.tabs{display:flex;gap:2px;margin:20px 0 8px;border-bottom:1px solid var(--line)}
.tabs button{font:inherit;font-size:13px;border:0;background:none;color:var(--muted);padding:8px 10px;border-bottom:2px solid transparent;margin-bottom:-1px;cursor:pointer}
.tabs button[aria-selected=true]{color:var(--fg);font-weight:600;border-bottom-color:var(--ink)}
[role=tabpanel][hidden]{display:none}
/* details */
details{border-top:1px solid var(--line)}details:first-child{border-top:0}
summary{list-style:none;cursor:pointer;padding:11px 14px;display:flex;gap:8px;align-items:center}
summary::-webkit-details-marker{display:none}
summary::after{content:"";width:7px;height:7px;border-right:1.5px solid var(--hint);border-bottom:1.5px solid var(--hint);transform:rotate(-45deg);margin-left:auto;transition:transform .15s}
details[open] summary::after{transform:rotate(45deg)}
details>.body{padding:0 14px 12px 14px;color:var(--muted)}
/* table */
table{width:100%;border-collapse:collapse;font-size:13px}
th{text-align:left;font-weight:500;color:var(--muted);font-size:12px}
th,td{padding:8px 10px;border-bottom:1px solid var(--line);vertical-align:top}
/* buttons */
.btn{display:inline-flex;align-items:center;gap:6px;height:32px;padding:0 14px;border-radius:999px;font:500 13px var(--font);border:1px solid var(--line-strong);background:var(--card);color:var(--fg);cursor:pointer}
.btn.primary{background:var(--ink);color:var(--on-ink);border-color:transparent}
/* meter (a share of a whole; task #305: named meter, not bar, which a page took for its own footer row) */
.meter{height:8px;border-radius:999px;background:var(--fill-m);overflow:hidden}.meter>i{display:block;height:100%;background:var(--ink);border-radius:inherit}
.meter.warn>i{background:var(--warn)}
`;

/** The bridge every html answer of the sandbox loads first (withPageBridge): theme, links to other sites, copy, errors. */
export const PAGE_BRIDGE_JS = `// Served by the sandbox at /<prefix>/_bridge.js and added to every page (task #305). Four things only: theme, links,
// copy, errors. Talks to the app by postMessage; the app checks who sent it and every field.
(() => {
  const up = (m) => parent.postMessage({ hachi: 1, ...m }, "*");
  const theme = (t) => { if (t === "light" || t === "dark") document.documentElement.dataset.theme = t; };
  theme((/[#&]theme=(light|dark)(?:&|$)/.exec(location.hash) || [])[1]);
  addEventListener("message", (e) => { if (e.source === parent && e.data && e.data.hachi === 1) theme(e.data.theme); });
  addEventListener("click", (e) => { const a = e.target.closest?.("a[href]"); if (!a) return; const u = new URL(a.href, location.href);
    if (u.origin !== location.origin) { e.preventDefault(); up({ open: u.href }); } }, true);
  window.hachi = Object.freeze({ copy: (text) => up({ copy: String(text).slice(0, 20000) }) });
  addEventListener("error", (e) => up({ error: String(e.message).slice(0, 500) }));
  addEventListener("unhandledrejection", (e) => up({ error: String(e.reason).slice(0, 500) }));
  up({ ready: 1 });
})();
`;
