// リソースの使用量のグラフ (SVG)。ライブラリは使わない。
// 色はクラス (.s1〜.s7、.s-other、.s-host) で付け、値は style.css の変数で明るい・暗いを切り替える。

const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));

// 期間 (API の range と表示名)
export const RANGES = [["1h", "1 時間"], ["6h", "6 時間"], ["24h", "24 時間"], ["7d", "7 日"]];

// 色を付けられる系列の数。これを超えた分は「その他」にまとめる
export const MAX_SLOTS = 7;
export const slotClass = (i) => (i < MAX_SLOTS ? `s${i + 1}` : "s-other");

const M = { top: 12, right: 14, bottom: 26, left: 52 };

// scale は目盛りを 4 つ前後のきりのよい間隔にする。yMax までに収まれば yMax を上端にする (% の 100 など)。
function scale(top, yMax) {
  if (yMax > 0 && top <= yMax) return { max: yMax, step: yMax / 4 };
  const raw = Math.max(top * 1.05, 1e-9) / 4;
  const p = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map((m) => m * p).find((v) => v >= raw);
  return { max: step * Math.ceil((top * 1.05) / step), step };
}

function timeLabel(t, span) {
  const d = new Date(t * 1000);
  const hm = `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
  return span > 2 * 86400 ? `${d.getMonth() + 1}/${d.getDate()}` : span > 12 * 3600 ? `${d.getMonth() + 1}/${d.getDate()} ${hm}` : hm;
}

// 点の時刻の列を、間隔が step の 2.5 倍より空いたところで区切る (niwakubed が止まっていた・ノードが止まっていた)
function segments(times, step) {
  const out = [];
  let cur = [];
  for (const t of times) {
    if (cur.length && t - cur[cur.length - 1] > step * 2.5) { out.push(cur); cur = []; }
    cur.push(t);
  }
  if (cur.length) out.push(cur);
  return out;
}

// renderChart は el に積み上げの面グラフと折れ線を描き、ホバーで値を出す。
//   layers: [{label, cls, values: Map(t -> v)}]  下から積み上げる面
//   lines:  [{label, cls, values: Map(t -> v)}]  重ねる折れ線
//   cap:    {label, value}                       上限の破線 (搭載メモリなど)
//   fmt:    値を表示用の文字列にする関数
//   axisFmt: 目盛りの文字列 (既定は fmt)
export function renderChart(el, { from, to, step, layers = [], lines = [], cap = null, yMax = 0, fmt = (v) => String(v), axisFmt = null, empty = "まだデータがありません" }) {
  const times = [...new Set([...layers, ...lines].flatMap((s) => [...s.values.keys()]))].sort((a, b) => a - b);
  if (!times.length) {
    el.innerHTML = `<div class="chart-empty">${esc(empty)}</div>`;
    return;
  }
  const W = Math.max(320, el.clientWidth || 720);
  const H = 220;
  const pw = W - M.left - M.right, ph = H - M.top - M.bottom;
  // 積み上げ: 時刻ごとに下からの合計
  const stacks = new Map(times.map((t) => [t, []]));
  for (const t of times) {
    let acc = 0;
    for (const l of layers) {
      const v = l.values.get(t) || 0;
      stacks.get(t).push([acc, acc + v]);
      acc += v;
    }
  }
  let top = cap ? cap.value : 0;
  for (const t of times) {
    const s = stacks.get(t);
    if (s.length) top = Math.max(top, s[s.length - 1][1]);
    for (const l of lines) top = Math.max(top, l.values.get(t) || 0);
  }
  const sc = scale(top, yMax);
  const ymax = sc.max;
  const afmt = axisFmt || fmt;
  const x = (t) => M.left + ((t - from) / Math.max(1, to - from)) * pw;
  const y = (v) => M.top + ph - (v / ymax) * ph;
  const f1 = (n) => n.toFixed(1);

  let svg = `<svg class="chart" viewBox="0 0 ${W} ${H}" width="${W}" height="${H}" role="img">`;
  // 目盛り
  for (let v = 0; v <= ymax + sc.step / 1000; v += sc.step) {
    const yy = f1(y(v));
    svg += `<line class="grid" x1="${M.left}" x2="${W - M.right}" y1="${yy}" y2="${yy}"/>`;
    svg += `<text class="axis" x="${M.left - 6}" y="${yy}" text-anchor="end" dominant-baseline="middle">${esc(afmt(v))}</text>`;
  }
  const span = to - from;
  for (let i = 0; i <= 4; i++) {
    const t = from + (span / 4) * i;
    svg += `<text class="axis" x="${f1(x(t))}" y="${H - 6}" text-anchor="${i === 0 ? "start" : i === 4 ? "end" : "middle"}">${esc(timeLabel(t, span))}</text>`;
  }
  // 面 (区切りごと、層ごと)
  for (const seg of segments(times, step)) {
    layers.forEach((l, li) => {
      const upper = seg.map((t) => `${f1(x(t))},${f1(y(stacks.get(t)[li][1]))}`);
      const lower = seg.slice().reverse().map((t) => `${f1(x(t))},${f1(y(stacks.get(t)[li][0]))}`);
      if (seg.length === 1) {
        const xx = x(seg[0]);
        svg += `<rect class="area ${l.cls}" x="${f1(xx - 1.5)}" width="3" y="${f1(y(stacks.get(seg[0])[li][1]))}" height="${f1(Math.max(0, y(stacks.get(seg[0])[li][0]) - y(stacks.get(seg[0])[li][1])))}"/>`;
      } else {
        svg += `<polygon class="area ${l.cls}" points="${upper.join(" ")} ${lower.join(" ")}"/>`;
      }
    });
  }
  if (cap) {
    const yy = f1(y(cap.value));
    svg += `<line class="cap" x1="${M.left}" x2="${W - M.right}" y1="${yy}" y2="${yy}"/>`;
    svg += `<text class="axis cap-label" x="${W - M.right - 4}" y="${f1(y(cap.value) - 5)}" text-anchor="end">${esc(cap.label)}</text>`;
  }
  // 折れ線 (その線に値のある時刻だけで区切る)
  for (const l of lines) {
    const ts = times.filter((t) => l.values.has(t));
    for (const seg of segments(ts, step)) {
      if (seg.length === 1) svg += `<circle class="dot ${l.cls}" cx="${f1(x(seg[0]))}" cy="${f1(y(l.values.get(seg[0])))}" r="2.5"/>`;
      else svg += `<polyline class="line ${l.cls}" points="${seg.map((t) => `${f1(x(t))},${f1(y(l.values.get(t)))}`).join(" ")}"/>`;
    }
  }
  svg += `<line class="cursor" x1="0" x2="0" y1="${M.top}" y2="${M.top + ph}" visibility="hidden"/>`;
  svg += `<rect class="hit" x="${M.left}" y="${M.top}" width="${pw}" height="${ph}"/>`;
  svg += `</svg><div class="chart-tip" hidden></div>`;

  // 凡例 (2 系列以上のとき)
  const legend = [...layers, ...lines];
  if (legend.length >= 2 || cap) {
    svg += `<div class="legend">${legend.map((s) => `<span><i class="sw ${lines.includes(s) ? "sw-line" : ""} ${s.cls}"></i>${esc(s.label)}</span>`).join("")}</div>`;
  }
  el.innerHTML = svg;

  // ホバー: いちばん近い時刻の値を出す
  const svgEl = el.querySelector("svg"), hit = el.querySelector(".hit"), cursor = el.querySelector(".cursor"), tip = el.querySelector(".chart-tip");
  const show = (clientX) => {
    const r = svgEl.getBoundingClientRect();
    const px = ((clientX - r.left) / r.width) * W;
    const t0 = from + ((px - M.left) / pw) * span;
    let best = times[0];
    for (const t of times) if (Math.abs(t - t0) < Math.abs(best - t0)) best = t;
    const cx = x(best);
    cursor.setAttribute("x1", cx);
    cursor.setAttribute("x2", cx);
    cursor.setAttribute("visibility", "visible");
    const rows = [];
    for (const l of [...lines]) if (l.values.has(best)) rows.push([l, l.values.get(best)]);
    for (const l of [...layers].reverse()) if (l.values.has(best)) rows.push([l, l.values.get(best)]);
    const d = new Date(best * 1000);
    tip.innerHTML = `<div class="tip-time">${esc(d.toLocaleString())}</div>` +
      rows.map(([l, v]) => `<div><i class="sw ${lines.includes(l) ? "sw-line" : ""} ${l.cls}"></i>${esc(l.label)} <strong>${esc(fmt(v))}</strong></div>`).join("");
    tip.hidden = false;
    const left = (cx / W) * r.width;
    tip.style.left = `${Math.min(Math.max(0, left + 12), r.width - tip.offsetWidth)}px`;
    if (left + 12 + tip.offsetWidth > r.width) tip.style.left = `${Math.max(0, left - 12 - tip.offsetWidth)}px`;
  };
  const hide = () => { cursor.setAttribute("visibility", "hidden"); tip.hidden = true; };
  hit.addEventListener("pointermove", (e) => show(e.clientX));
  hit.addEventListener("pointerdown", (e) => show(e.clientX));
  hit.addEventListener("pointerleave", hide);
}

// axisNumber は目盛りの数を、要る桁だけで書く (2、2.5、0.25)。
export const axisNumber = (v) => String(Math.round(v * 1000) / 1000);

// sumByTime は系列 (点の配列) をまとめて、時刻ごとの合計 (pick で選んだ値) の Map にする。
export function sumByTime(pointLists, pick) {
  const m = new Map();
  for (const ps of pointLists) for (const p of ps) m.set(p.t, (m.get(p.t) || 0) + pick(p));
  return m;
}

// stats は Map(t -> v) の、最新 (to から 2 刻み以内に点があれば)・平均・最大を返す。
export function stats(values, to, step) {
  let last = null, lastT = -Infinity, sum = 0, max = 0, n = 0;
  for (const [t, v] of values) {
    sum += v; n++;
    max = Math.max(max, v);
    if (t > lastT) { lastT = t; last = v; }
  }
  return { now: lastT >= to - step * 2 - 15 ? last : null, avg: n ? sum / n : null, max: n ? max : null };
}
