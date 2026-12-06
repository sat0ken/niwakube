// niwakube の Web UI。ビルドの手順は無く、niwakubed に埋め込んで配信する。
// 画面はハッシュ (#/...) で切り替え、表示中の画面は 5 秒ごとに更新する。

import { RANGES, slotClass, renderChart, sumByTime, stats, axisNumber } from "./usage.js";

const app = document.getElementById("app");
const REFRESH_MS = 5000;
// SSH 経由用の kubeconfig の proxy-url (PC で ssh -D 1080 を使う前提)
const SSH_PROXY = "socks5://localhost:1080";
// ダッシュボードで選んだクラスタ (5 秒ごとの再描画でも消えないようにここで持つ)
const selectedClusters = new Set();

// ---------- 小さな道具 ----------

// html`...` はテンプレートの値を HTML エスケープする。エスケープしたくない断片は raw() で包む。
class Raw { constructor(s) { this.s = s; } toString() { return this.s; } }
const raw = (s) => new Raw(s);
const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
function html(strings, ...values) {
  let out = strings[0];
  values.forEach((v, i) => {
    if (Array.isArray(v)) out += v.map((x) => (x instanceof Raw ? x.s : esc(x))).join("");
    else out += v instanceof Raw ? v.s : esc(v);
    out += strings[i + 1];
  });
  return raw(out);
}

async function api(method, path, body) {
  const opts = { method, headers: {} };
  if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const res = await fetch(path, opts);
  if (res.status === 401 && path.startsWith("/api/")) {
    // ログインが切れた (または、まだしていない)。ログインの画面に切り替える
    showLogin();
    throw new Error("ログインしてください");
  }
  const text = await res.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch { data = text; }
  if (!res.ok) throw new Error((data && data.error) || `${res.status} ${res.statusText}`);
  return data;
}

let toastTimer;
function toast(msg, isError = false) {
  const t = document.getElementById("toast");
  t.textContent = msg;
  t.className = "show" + (isError ? " error" : "");
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { t.className = ""; }, isError ? 7000 : 3500);
}

const gib = (mib) => (mib / 1024).toFixed(mib % 1024 === 0 ? 0 : 1);
const pct = (a, b) => (b > 0 ? Math.min(100, Math.round((a / b) * 100)) : 0);

function phaseBadge(phase) {
  const cls = { ready: "ok", provisioning: "info", degraded: "warn", stopping: "", stopped: "" }[phase] ?? "warn";
  const label = { ready: "Ready", provisioning: "構築中", degraded: "異常", stopping: "停止中", stopped: "停止" }[phase] ?? phase;
  return html`<span class="badge ${cls}">${label}</span>`;
}

function stateBadge(state) {
  const cls = { running: "ok", stopped: "", paused: "info", unknown: "warn", "not-found": "danger" }[state] ?? "warn";
  const label = { running: "実行中", stopped: "停止", paused: "一時停止", unknown: "不明", "not-found": "なし" }[state] ?? state;
  return html`<span class="badge ${cls}">${label}</span>`;
}

// クラスタの進行中の操作 (operation) を表示用の文にする
function operationLabel(op) {
  if (!op) return "";
  if (op.startsWith("failed:")) return `失敗: ${op.slice(7).trim()}`;
  const snap = op.match(/^(snapshot|restore) ([^:]+): (.+)$/);
  if (snap) {
    const step = snap[3]
      .replace(/^starting nodes$/, "ノードを起動しています")
      .replace(/^stopping nodes$/, "ノードを止めています")
      .replace(/^starting$/, "準備しています")
      .replace(/^copying NFS data$/, "NFS のデータを複製しています")
      .replace(/^restoring NFS data$/, "NFS のデータを戻しています")
      .replace(/^copying (\S+) (.+)$/, "$1 を複製しています $2")
      .replace(/^restoring (\S+) (.+)$/, "$1 を戻しています $2")
      .replace(/^removing (\S+)$/, "$1 を消しています");
    return `${snap[1] === "snapshot" ? "スナップショット" : "復元"} ${snap[2]}: ${step}`;
  }
  for (const [re, label] of [[/^resizing (.+)$/, "サイズを変更中"], [/^adding (.+)$/, "ワーカーを追加中"], [/^removing (.+)$/, "ワーカーを削除中"]]) {
    const m = op.match(re);
    if (m) return `${label}: ${m[1]}`;
  }
  return op;
}

// クラスタの画面で操作が進んでいる間は、画面全体を 5 秒ごとに更新する
let clusterOpActive = false;

function setNav(name) {
  document.querySelectorAll("nav a").forEach((a) => a.classList.toggle("active", a.dataset.nav === name));
}

// 入力中 (フォームにフォーカスがある) は自動更新で書き換えない
const isEditing = () => document.activeElement && document.activeElement.closest && document.activeElement.closest("form");

// ---------- 画面: ダッシュボード ----------

async function viewHome() {
  setNav("home");
  const [host, clusters, upd] = await Promise.all([api("GET", "/api/host"), api("GET", "/api/clusters"),
    api("GET", "/api/update").catch(() => null)]); // 自己更新を使っていなければカードを出さない
  document.getElementById("host-name").textContent = `${host.hostname} · ${host.version}`;
  showUpdateBadge(upd);
  const memUsed = host.memory.totalMiB - host.memory.availableMiB;
  const diskUsed = host.disk.totalGiB - host.disk.freeGiB;
  app.innerHTML = html`
    <h1>ダッシュボード <a class="button" href="#/resources">リソースの使用量のグラフ</a></h1>
    <div class="grid">
      <div class="card stat">
        <div class="label">CPU</div>
        <div class="value">${host.allocated.cpus} / ${host.cpus}</div>
        <div class="sub">動いている VM に割り当てた vCPU / ホストの CPU${host.usage ? ` · 使用率 ${Math.round(host.usage.cpu)}%` : ""}</div>
        <div class="meter"><span data-pct="${pct(host.allocated.cpus, host.cpus)}"></span></div>
      </div>
      <div class="card stat">
        <div class="label">メモリ</div>
        <div class="value">${gib(memUsed)} / ${gib(host.memory.totalMiB)} GiB</div>
        <div class="sub">VM に割り当て ${gib(host.allocated.memoryMiB)} GiB</div>
        <div class="meter"><span data-pct="${pct(memUsed, host.memory.totalMiB)}"></span></div>
      </div>
      <div class="card stat">
        <div class="label">ディスク (${host.disk.path})</div>
        <div class="value">${diskUsed.toFixed(0)} / ${host.disk.totalGiB.toFixed(0)} GiB</div>
        <div class="sub">空き ${host.disk.freeGiB.toFixed(0)} GiB</div>
        <div class="meter"><span data-pct="${pct(diskUsed, host.disk.totalGiB)}"></span></div>
      </div>
      <div class="card stat">
        <div class="label">VM</div>
        <div class="value">${host.allocated.running} / ${host.allocated.machines}</div>
        <div class="sub">実行中 / 全体</div>
      </div>
    </div>
    ${upd ? updateCard(upd) : ""}
    <div class="card">
      <h1>クラスタ <a class="button" href="#/clusters/new">クラスタを作る</a></h1>
      ${clusters.length === 0
        ? html`<div class="empty">まだクラスタはありません。「クラスタを作る」から始めましょう。</div>`
        : html`<div class="table-wrap"><table>
            <thead><tr><th class="check"><input type="checkbox" id="sel-all" title="すべて選ぶ"
              ${clusters.every((c) => selectedClusters.has(c.name)) ? raw("checked") : ""}></th>
              <th>名前</th><th>状態</th><th>ディストリ</th><th>CNI</th><th class="num">ノード</th><th>API</th></tr></thead>
            <tbody>${clusters.map((c) => html`<tr>
              <td class="check"><input type="checkbox" data-sel="${c.name}" ${selectedClusters.has(c.name) ? raw("checked") : ""}></td>
              <td><a href="#/clusters/${encodeURIComponent(c.name)}"><strong>${c.name}</strong></a></td>
              <td>${phaseBadge(c.status.phase)}</td>
              <td>${c.distro} <span class="hint">${c.version}</span></td>
              <td>${c.cni}${c.hubble ? " + Hubble" : ""}</td>
              <td class="num">${c.status.readyNodes} / ${c.status.nodes}</td>
              <td><code>${c.endpoint}</code></td>
            </tr>`)}</tbody></table></div>
          <div class="actions spaced-top">
            <button data-kubeconfig="plain">選んだクラスタの kubeconfig</button>
            <button data-kubeconfig="ssh">選んだクラスタの kubeconfig (SSH 経由用)</button>
            <span class="hint" id="sel-count"></span>
          </div>
          <p class="hint">選んだクラスタを 1 つの kubeconfig にまとめます (クラスタごとに context が入る。切り替えは
            <code>kubectl config use-context &lt;名前&gt;</code>)。SSH 経由用は PC で <code>ssh -N -D 1080 &lt;ユーザー&gt;@&lt;ミニPC&gt;</code>
            をつないだまま使います。</p>`}
    </div>`;

  // 消えたクラスタは選択から外す
  for (const n of [...selectedClusters]) if (!clusters.some((c) => c.name === n)) selectedClusters.delete(n);
  const syncSelection = () => {
    const n = selectedClusters.size;
    app.querySelectorAll("[data-kubeconfig]").forEach((b) => { b.disabled = n === 0; });
    const count = document.getElementById("sel-count");
    if (count) count.textContent = n ? `${n} 個のクラスタを選択中` : "クラスタを選んでください";
    const all = document.getElementById("sel-all");
    if (all) all.checked = clusters.length > 0 && n === clusters.length;
  };
  app.querySelectorAll("[data-sel]").forEach((cb) => cb.addEventListener("change", () => {
    if (cb.checked) selectedClusters.add(cb.dataset.sel); else selectedClusters.delete(cb.dataset.sel);
    syncSelection();
  }));
  const all = document.getElementById("sel-all");
  if (all) all.addEventListener("change", () => {
    clusters.forEach((c) => { if (all.checked) selectedClusters.add(c.name); else selectedClusters.delete(c.name); });
    app.querySelectorAll("[data-sel]").forEach((cb) => { cb.checked = all.checked; });
    syncSelection();
  });
  app.querySelectorAll("[data-kubeconfig]").forEach((b) => b.addEventListener("click", () => {
    const params = new URLSearchParams();
    // 一覧の順に並べる (current-context は先頭のクラスタ)
    clusters.filter((c) => selectedClusters.has(c.name)).forEach((c) => params.append("cluster", c.name));
    if (b.dataset.kubeconfig === "ssh") params.set("proxy", SSH_PROXY);
    location.href = `/api/kubeconfig?${params}`;
  }));
  syncSelection();
  if (upd) bindUpdateCard(upd);
}

// ---------- niwakubed の自己更新 (ダッシュボードのカード) ----------

const UPDATE_STATE = {
  downloading: "ダウンロードしています",
  verifying: "確かめています",
  installing: "置き換えています",
  restarting: "再起動しています",
};

// showUpdateBadge は、新しいリリースがあれば上のバーに「更新があります」を出す。
function showUpdateBadge(upd) {
  const b = document.getElementById("update-badge");
  if (!b) return;
  b.hidden = !(upd && upd.available);
  if (upd && upd.latest) b.title = `${upd.latest.tag} が出ています`;
}

function updateCard(u) {
  const busy = u.state && u.state !== "failed";
  const fromSource = !/^v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$/.test(u.current) || /-\d+-g[0-9a-f]+/.test(u.current);
  return html`<div class="card" id="update-card">
    <h2>niwakubed のバージョン
      ${u.available ? html`<span class="badge info">${u.latest.tag} が出ています</span>` : u.latest ? html`<span class="badge ok">最新です</span>` : ""}</h2>
    <dl class="kv">
      <dt>今のバージョン</dt><dd><code>${u.current}</code>${fromSource ? html` <span class="hint">(ソースからビルドしたもの)</span>` : ""}</dd>
      <dt>最新のリリース</dt><dd>${u.latest
        ? html`<a href="${u.latest.url}" target="_blank" rel="noopener">${u.latest.tag}</a>
            ${u.latest.publishedAt ? html`<span class="hint">${new Date(u.latest.publishedAt).toLocaleDateString()}</span>` : ""}`
        : html`<span class="hint">${u.checkError ? `調べられません: ${u.checkError}` : "まだ調べていません"}</span>`}
        ${u.checkedAt ? html`<span class="hint"> · ${new Date(u.checkedAt).toLocaleString()} に確認</span>` : ""}</dd>
      ${u.previous ? html`<dt>前のバージョン</dt><dd><code>${u.previous}</code> <span class="hint">(戻せます)</span></dd>` : ""}
    </dl>
    ${u.available && u.latest.notes ? html`<details class="spaced-top"><summary class="hint">${u.latest.tag} の変更点</summary><pre class="log notes-log">${u.latest.notes}</pre></details>` : ""}
    ${busy ? html`<p class="spaced-top"><span class="badge info">${UPDATE_STATE[u.state] || u.state}</span></p>` : ""}
    ${u.state === "failed" ? html`<p class="error spaced-top">失敗しました: ${u.error}</p>` : ""}
    ${!u.enabled ? html`<p class="hint spaced-top">${u.reason}</p>` : u.busy ? html`<p class="hint spaced-top">今は更新できません: ${u.busy}</p>` : ""}
    <div class="actions spaced-top">
      ${u.available ? html`<button class="primary" data-update="apply" ${!u.enabled || u.busy || busy ? raw("disabled") : ""}>${u.latest.tag} に更新する</button>` : ""}
      <button data-update="check" ${busy ? raw("disabled") : ""}>今すぐ調べる</button>
      ${u.previous ? html`<button data-update="rollback" ${!u.enabled || u.busy || busy ? raw("disabled") : ""}>${u.previous} に戻す</button>` : ""}
    </div>
    <p class="hint spaced-top">GitHub のリリースからこのミニPC 用のバイナリを取ってきて、SHA256SUMS で確かめてから置き換え、niwakubed を再起動します。
      VM / コンテナは止まりません。開いているターミナルは切れるので、開き直してください。前のバージョンは残り、いつでも戻せます。</p>
  </div>`;
}

function bindUpdateCard(u) {
  const card = document.getElementById("update-card");
  if (!card) return;
  card.querySelectorAll("[data-update]").forEach((b) => b.addEventListener("click", async () => {
    const act = b.dataset.update;
    if (act === "apply" && !confirm(`niwakubed を ${u.latest.tag} に更新して再起動します。VM は止まりません。よろしいですか?`)) return;
    if (act === "rollback" && !confirm(`niwakubed を ${u.previous} に戻して再起動します。よろしいですか?`)) return;
    b.disabled = true;
    try {
      if (act === "check") {
        const st = await api("POST", "/api/update/check");
        toast(st.available ? `${st.latest.tag} が出ています` : "最新です");
        render();
        return;
      }
      await api("POST", act === "apply" ? "/api/update" : "/api/update/rollback");
      toast(act === "apply" ? "更新を始めました。再起動したら画面を読み直します" : "戻し始めました。再起動したら画面を読み直します");
      waitForRestart(u.current);
    } catch (err) { toast(err.message, true); b.disabled = false; }
  }));
}

// waitForRestart は、niwakubed のバージョンが変わる (再起動が終わる) まで待ってから画面を読み直す。
// 失敗したら (state が failed になったら) そのことを出して止める。
async function waitForRestart(from) {
  const deadline = Date.now() + 5 * 60 * 1000;
  while (Date.now() < deadline) {
    await new Promise((r) => setTimeout(r, 2000));
    try {
      const res = await fetch("/api/host");
      if (res.ok) {
        const h = await res.json();
        if (h.version !== from) { location.reload(); return; }
      }
      const u = await fetch("/api/update").then((r) => (r.ok ? r.json() : null)).catch(() => null);
      if (u && u.state === "failed") { toast(`失敗しました: ${u.error}`, true); render(); return; }
    } catch { /* 再起動中はつながらない */ }
  }
  toast("再起動が終わりません。ミニPC で journalctl -u niwakubed を見てください", true);
}

// ---------- 画面: クラスタを作る ----------

const SIZES = {
  small: { label: "small", cpus: 2, memoryMiB: 2048, diskGiB: 30 },
  medium: { label: "medium", cpus: 2, memoryMiB: 4096, diskGiB: 30 },
  large: { label: "large", cpus: 4, memoryMiB: 8192, diskGiB: 30 },
};

function presetPicker(name, selected) {
  return html`<div class="presets" data-preset="${name}">${Object.entries(SIZES).map(([k, s]) => html`
    <button type="button" class="preset ${k === selected ? "selected" : ""}" data-size="${k}">
      <strong>${s.label}</strong><span class="hint">${s.cpus} vCPU · ${gib(s.memoryMiB)} GiB · ${s.diskGiB} GiB</span>
    </button>`)}</div>`;
}

async function viewNewCluster() {
  setNav("new");
  const [distros, defaults] = await Promise.all([api("GET", "/api/distros"), api("GET", "/api/cluster-defaults")]);
  const def = distros.find((d) => d.default) || distros[0];
  app.innerHTML = html`
    <h1>クラスタを作る</h1>
    <form class="card" id="new-cluster" autocomplete="off">
      <div class="row"><label for="f-name">名前</label>
        <div><input id="f-name" name="name" required pattern="[a-z0-9]([a-z0-9\\-]{0,18}[a-z0-9])?" placeholder="demo" maxlength="20">
        <div class="hint">英小文字・数字・ハイフン、20 文字まで。ノードは「名前-cp-1」「名前-worker-1」…になる</div></div></div>
      <div class="row"><label for="f-handson">ハンズオン</label>
        <div><label class="inline"><input type="checkbox" id="f-handson" name="handson"> CloudNative Days のハンズオン用にする</label>
        <div class="hint" id="f-profile-note"></div></div></div>
      <div class="row"><label for="f-distro">ディストリ</label>
        <div class="inline"><select id="f-distro" name="distro">${distros.map((d) => html`<option value="${d.name}" ${d.name === def.name ? raw("selected") : ""}>${d.name}</option>`)}</select>
        <input id="f-version" name="version" placeholder="${def.defaultVersion}"><span class="hint">空なら既定のバージョン</span></div></div>
      <div class="row"><label for="f-workers">ワーカー</label>
        <div class="inline"><input id="f-workers" name="workers" type="number" min="0" max="50" value="2"><span class="hint">台 (コントロールプレーンは 1 台)</span></div></div>
      <div class="row"><label>コントロールプレーン</label>${presetPicker("controlPlane", "medium")}</div>
      <div class="row"><label>ワーカー 1 台</label>${presetPicker("worker", "medium")}</div>
      <div class="row"><label for="f-cni">CNI</label>
        <div class="inline"><select id="f-cni" name="cni">
          <option value="cilium" ${defaults.cni === "cilium" ? raw("selected") : ""}>Cilium (kube-proxy を置き換え)</option>
          <option value="flannel" ${defaults.cni === "flannel" ? raw("selected") : ""}>flannel</option></select>
          <label class="inline"><input type="checkbox" id="f-hubble" name="hubble" checked> Hubble</label></div></div>
      <div class="row"><label for="f-runtime">コンテナランタイム</label>
        <div class="inline"><select id="f-runtime" name="runtimeDefault">
          ${["runc", "crun", "youki"].map((r) => html`<option value="${r}" ${r === defaults.runtime.default ? raw("selected") : ""}>${r}</option>`)}</select>
          <span class="hint">追加で入れる:</span>
          ${["crun", "youki"].map((r) => html`<label class="inline"><input type="checkbox" name="install" value="${r}" ${(defaults.runtime.install || []).includes(r) ? raw("checked") : ""}> ${r}</label>`)}
        </div></div>
      <div class="row"><span></span><div class="hint" id="f-note"></div></div>
      <div class="row"><span></span><div class="actions"><button class="primary" type="submit" id="f-submit">作成する</button><a class="button" href="#/">キャンセル</a></div></div>
    </form>`;

  const form = document.getElementById("new-cluster");
  const sizes = { controlPlane: "medium", worker: "medium" };
  form.querySelectorAll(".presets").forEach((p) => p.addEventListener("click", (e) => {
    const b = e.target.closest(".preset");
    if (!b) return;
    sizes[p.dataset.preset] = b.dataset.size;
    p.querySelectorAll(".preset").forEach((x) => x.classList.toggle("selected", x === b));
  }));

  const sync = () => {
    // ハンズオン用は kind と同じ kubeadm、ハンズオンの設定の Cilium + Hubble に決まっている
    const handson = form.handson.checked;
    if (handson) {
      form.distro.value = "kubeadm";
      form.cni.value = "cilium";
      form.hubble.checked = true;
    }
    form.distro.disabled = handson;
    form.cni.disabled = handson;
    document.getElementById("f-profile-note").innerHTML = handson
      ? html`<a href="https://github.com/cloudnativedaysjp/cnd-handson" target="_blank" rel="noopener">cnd-handson</a> の
        chapter_cluster-create の環境 (Kubernetes v1.36、Cilium、Envoy Gateway、Gateway handson-gateway) を作り、
        ホストの 80・8080・8443・18080・18443 番をクラスタにつなぎます (ハンズオン用のクラスタは同時に 1 つまで)。
        Prometheus や KubeVirt まで進めるなら、ワーカーは large がおすすめです。Istio ambient の章のクラスタは、作ったあとにハンズオンの画面から作れます。`
      : "";
    const d = distros.find((x) => x.name === form.distro.value);
    form.version.placeholder = handson ? "v1.36" : d.defaultVersion;
    const talos = d.name === "talos";
    const cilium = form.cni.value === "cilium";
    form.hubble.disabled = !cilium || handson;
    if (!cilium) form.hubble.checked = false;
    form.runtimeDefault.disabled = talos;
    form.querySelectorAll("input[name=install]").forEach((i) => { i.disabled = talos; if (talos) i.checked = false; });
    if (talos) form.runtimeDefault.value = "runc";
    document.getElementById("f-note").textContent = talos
      ? "Talos はシェルも SSH も無く、talosctl で操作します。コンテナランタイムは runc のみです。"
      : "";
  };
  form.distro.addEventListener("change", sync);
  form.cni.addEventListener("change", sync);
  form.handson.addEventListener("change", sync);
  sync();

  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const btn = document.getElementById("f-submit");
    btn.disabled = true;
    btn.textContent = "作成中…";
    const install = [...form.querySelectorAll("input[name=install]:checked")].map((i) => i.value);
    const size = (k) => { const s = SIZES[sizes[k]]; return { cpus: s.cpus, memoryMiB: s.memoryMiB, diskGiB: s.diskGiB }; };
    const body = {
      name: form.name.value.trim(),
      distro: form.distro.value,
      workers: Number(form.workers.value),
      controlPlane: size("controlPlane"),
      worker: size("worker"),
      cni: form.cni.value,
      hubble: form.hubble.checked,
      runtime: { default: form.runtimeDefault.value, install },
    };
    if (form.version.value.trim()) body.version = form.version.value.trim();
    if (form.handson.checked) body.profile = "cnd-handson";
    try {
      const c = await api("POST", "/api/clusters", body);
      toast(`クラスタ ${c.name} を作りました。構築は数分かかります`);
      location.hash = `#/clusters/${encodeURIComponent(c.name)}`;
    } catch (err) {
      toast(err.message, true);
      btn.disabled = false;
      btn.textContent = "作成する";
    }
  });
}

// ---------- 画面: クラスタの詳細 ----------

const serialState = { machine: "", auto: true };

async function loadSerial(name) {
  const el = document.getElementById("serial");
  if (!el || !name) return;
  try {
    const res = await fetch(`/api/vms/${encodeURIComponent(name)}/serial?bytes=65536`);
    let text = await res.text();
    if (!res.ok) {
      try { text = JSON.parse(text).error; } catch { /* そのまま */ }
      text = `(シリアルログを読めません: ${text})`;
    }
    const atBottom = el.scrollTop + el.clientHeight >= el.scrollHeight - 20;
    el.textContent = text.replace(/\x1b\[[0-9;?]*[A-Za-z]/g, "") || "(まだ出力がありません)";
    if (atBottom) el.scrollTop = el.scrollHeight;
  } catch (err) {
    el.textContent = err.message;
  }
}

// ハンズオン (cnd-handson) のクラスタで、PC の hosts と、資料の読み替えを案内する
const HANDSON_HOSTS = ["hello-world", "rollout", "blue-green", "app", "prometheus", "grafana", "jaeger", "argocd",
  "app-argocd", "app-cicd", "dev-kustomize-argocd", "prd-kustomize-argocd", "helm-argocd", "app-preview-argocd",
  "headlamp", "argocdupdate", "app-rollouts", "app-preview-rollouts", "kiali", "kiali-ambient", "app-cilium",
  "hubble-cilium", "pyroscope", "troubleshoot", "cnd-web"];

function handsonCard(c, host, progress, ambient) {
  const ip = (host && host.lanAddress) || "<ミニPC の IP>";
  const hosts = HANDSON_HOSTS.map((h) => `${ip}    ${h}.example.com`).join("\n");
  const done = progress ? Object.keys(progress.done).length : 0;
  return html`<div class="card">
    <h2>CloudNative Days のハンズオン</h2>
    <div class="actions spaced-bottom"><a class="button primary" href="#/clusters/${encodeURIComponent(c.name)}/handson">資料とターミナルを並べて開く</a>
      ${ambient
        ? html`<a class="button" href="#/clusters/${encodeURIComponent(ambient.name)}">Istio ambient の章のクラスタ (${ambient.name})</a>`
        : html`<button type="button" id="ho-ambient" title="chapter_istio-ambient-mode の 2 つ目のクラスタ (Cilium 無し) を作ります">Istio ambient の章のクラスタを作る</button>`}</div>
    ${progress ? html`<div class="spaced-bottom"><p>進み具合: <b>${done} / ${progress.total}</b> 章</p>
      <div class="meter"><span data-pct="${pct(done, progress.total)}"></span></div></div>` : ""}
    <p><a href="https://github.com/cloudnativedaysjp/cnd-handson" target="_blank" rel="noopener">cnd-handson</a> の
      chapter_cluster-create (kind・Cilium・Envoy Gateway・Gateway) までは済んでいます。
      <code>helmfile sync -f helm/helmfile.yaml</code> は実行せず、「アプリケーションのデプロイ」から進めてください。
      ほかの読み替えは <a href="https://github.com/sat0ken/niwakube/blob/main/docs/cnd-handson.md" target="_blank" rel="noopener">docs/cnd-handson.md</a> にあります。</p>
    <ul class="hint">
      <li>作業は「ターミナル」で。ホームは閉じても残り、<code>git clone https://github.com/cloudnativedaysjp/cnd-handson.git</code> から始めます。
        helmfile・cilium・hubble も入っています。sudo は使えないので、資料の <code>sudo mv ... /usr/local/bin</code> は <code>~/bin</code> に置きます</li>
      <li>ターミナルでは <code>*.example.com</code> がミニPC に向いているので、資料の <code>curl</code> はそのまま動きます</li>
      <li><code>docker exec kind-worker</code> は <code>ssh worker</code>、kind のノード名 (kind-control-plane など) は ${c.name}-cp-1 などに読み替えます</li>
    </ul>
    <p>ブラウザで開く PC の hosts (Windows は <code>C:\\Windows\\System32\\drivers\\etc\\hosts</code>、Mac / Linux は <code>/etc/hosts</code>) に足すもの:</p>
    <pre class="log">${hosts}</pre>
  </div>`;
}

async function viewCluster(name) {
  setNav("");
  const [c, forwards, snapshots, host] = await Promise.all([
    api("GET", `/api/clusters/${encodeURIComponent(name)}`),
    api("GET", `/api/clusters/${encodeURIComponent(name)}/forwards`),
    api("GET", `/api/clusters/${encodeURIComponent(name)}/snapshots`).catch(() => null), // 使えなければカードを出さない
    api("GET", "/api/host").catch(() => null),
  ]);
  // ハンズオン用のクラスタ: 進み具合と、Istio ambient の章の 2 つ目のクラスタ
  let progress = null, ambient = null;
  if (c.profile === "cnd-handson") {
    const [p, all] = await Promise.all([
      api("GET", `/api/clusters/${encodeURIComponent(name)}/handson/progress`).catch(() => null),
      api("GET", "/api/clusters").catch(() => []),
    ]);
    progress = p;
    ambient = all.find((x) => x.profile === "cnd-handson-ambient") || null;
  }
  if (!serialState.machine || !c.machines.some((m) => m.name === serialState.machine)) {
    serialState.machine = c.machines[0] ? c.machines[0].name : "";
  }
  const enc = encodeURIComponent(c.name);
  const clusterBusy = !!c.operation && !c.operation.startsWith("failed:");
  app.innerHTML = html`
    <h1>${c.name} ${phaseBadge(c.status.phase)}
      <span class="hint">${c.status.readyNodes} / ${c.status.nodes} ノード Ready${c.status.message ? ` · ${c.status.message}` : ""}</span>
      ${c.operation ? html`<span class="badge ${c.operation.startsWith("failed:") ? "danger" : "info"}">${operationLabel(c.operation)}</span>` : ""}</h1>
    <div class="card">
      <div class="actions">
        <a class="button primary" href="#/clusters/${enc}/terminal">ターミナル</a>
        <a class="button" href="/api/clusters/${enc}/kubeconfig" download>kubeconfig をダウンロード</a>
        <a class="button" href="/api/clusters/${enc}/kubeconfig?proxy=${encodeURIComponent(SSH_PROXY)}" download
          title="ミニPC の外 (SSH でつないでいる PC) から使う kubeconfig。proxy-url: ${SSH_PROXY} 入り">SSH 経由用の kubeconfig</a>
        ${c.distro === "talos" ? html`<a class="button" href="/api/clusters/${enc}/talosconfig" download>talosconfig をダウンロード</a>
          <a class="button" href="/api/clusters/${enc}/talosconfig?proxy=${encodeURIComponent(SSH_PROXY)}" download
            title="ミニPC の外 (SSH でつないでいる PC) から使う talosconfig。proxy-url: ${SSH_PROXY} 入り">SSH 経由用の talosconfig</a>` : ""}
        <button data-act="start" ${c.desiredState === "running" ? raw("disabled") : ""}>起動</button>
        <button data-act="stop" ${c.desiredState === "stopped" ? raw("disabled") : ""}>停止</button>
        <button class="danger" data-act="delete">削除</button>
      </div>
      <p class="hint spaced-top">「SSH 経由用の kubeconfig${c.distro === "talos" ? " / talosconfig" : ""}」は、PC で <code>ssh -N -D 1080 &lt;ユーザー&gt;@&lt;ミニPC&gt;</code> をつないだまま、
        PC の kubectl${c.distro === "talos" ? " / talosctl" : ""} で使います (クラスタがいくつあっても SSH は 1 本でよい)。ミニPC の上では普通の kubeconfig を使います。</p>
    </div>
    ${c.profile === "cnd-handson" ? handsonCard(c, host, progress, ambient) : ""}
    ${c.profile === "cnd-handson-ambient" ? html`<div class="card"><h2>Istio ambient の章のクラスタ</h2>
      <p>ハンズオンの chapter_istio-ambient-mode で使う 2 つ目のクラスタです (Cilium 無し、kube-proxy あり)。
        ハンズオン用のクラスタのターミナルを開き直すと、<code>kind-istio-ambient</code> のコンテキストで使えます。
        Kiali はホストの 28080 番 (<code>http://kiali-ambient.example.com:28080</code>) で開けます。章を終えたら、このクラスタは削除して構いません。</p></div>` : ""}
    <div class="card">
      <h2>概要</h2>
      <dl class="kv">
        <dt>ディストリ</dt><dd>${c.distro} ${c.version}</dd>
        <dt>CNI</dt><dd>${c.cni}${c.hubble ? " + Hubble" : ""}</dd>
        <dt>コンテナランタイム</dt><dd>${c.runtime.default}${c.runtime.install && c.runtime.install.length ? ` (RuntimeClass: runc, ${c.runtime.install.join(", ")})` : ""}</dd>
        <dt>API</dt><dd><code>${c.endpoint}</code></dd>
        <dt>サブネット</dt><dd><code>${c.subnet}</code></dd>
        ${c.loadBalancerPool ? html`<dt>LoadBalancer の IP</dt><dd><code>${c.loadBalancerPool}</code></dd>` : ""}
        ${c.storageClasses ? html`<dt>StorageClass</dt><dd>${c.storageClasses.map((s, i) => html`<span class="tag">${s}${i === 0 ? " (既定)" : ""}</span>`)}</dd>` : ""}
        ${c.addons ? html`<dt>アドオン</dt><dd>${c.addons === "applied" ? "適用済み" : c.addons === "pending" ? "クラスタの準備ができたら適用します" : c.addons}</dd>` : ""}
        <dt>作成日時</dt><dd>${new Date(c.createdAt).toLocaleString()}</dd>
      </dl>
    </div>
    <div class="card">
      <h2>ノード</h2>
      <div class="table-wrap"><table>
        <thead><tr><th>名前</th><th>役割</th><th>状態</th><th>IP</th><th class="num">vCPU</th><th class="num">メモリ</th><th class="num">ディスク</th></tr></thead>
        <tbody>${c.machines.map((m) => html`<tr>
          <td><a href="#/vms/${encodeURIComponent(m.name)}">${m.name}</a></td><td>${m.role}</td><td>${stateBadge(m.status.state)}</td>
          <td><code>${m.ip}</code></td><td class="num">${m.cpus}</td><td class="num">${gib(m.memoryMiB)} GiB</td><td class="num">${m.diskGiB} GiB</td></tr>`)}</tbody>
      </table></div>
    </div>
    <div class="card" id="usage-card" data-cluster="${c.name}"><h2>リソースの使用量</h2><p class="hint">読み込み中…</p></div>
    <div class="card">
      <h2>ワーカーの台数を変える</h2>
      <p class="hint">増やすと、新しいワーカーを作ってクラスタに参加させます (サイズは今のワーカーのサイズ)。
        減らすと、番号の大きいワーカーから 1 台ずつ drain (Pod をほかのノードへ移す) してから Node とマシンを消します。
        消したワーカーのディスクのデータ (hostPath や local-path の PV) は残りません。</p>
      <form id="scale-form" class="inline" autocomplete="off">
        <label class="inline">ワーカー <input name="workers" type="number" min="0" max="50" value="${c.machines.filter((m) => m.role === "worker").length}" required> 台</label>
        <button class="primary" type="submit" ${(c.operation && !c.operation.startsWith("failed:")) || c.desiredState !== "running" ? raw("disabled") : ""}>適用</button>
        ${c.desiredState !== "running" ? html`<span class="hint">クラスタを起動してから変えられます</span>` : ""}
      </form>
    </div>
    <div class="card">
      <h2>ノードのサイズを変える</h2>
      <p class="hint">選んだ役割のノードを 1 台ずつ、drain (Pod をほかのノードへ移す) → 止めてサイズを変えて起動 → Ready に戻ったら次へ、の順に変えます。
        ワーカーが 2 台以上ならサービスは止まりません。コントロールプレーンは 1 台なので、再起動中の 1〜2 分は API が使えません。
        ディスクは広げるだけで、パーティションは起動時に広がります。これから足すノードも新しいサイズになります。</p>
      <form id="resize-form" class="inline" autocomplete="off">
        <select name="role">
          <option value="worker">ワーカー (${c.machines.filter((m) => m.role === "worker").length} 台)</option>
          <option value="control-plane">コントロールプレーン (${c.machines.filter((m) => m.role === "control-plane").length} 台)</option>
        </select>
        <label class="inline">vCPU <input name="cpus" type="number" min="1" max="32" required></label>
        <label class="inline">メモリ GiB <input name="mem" type="number" min="0.5" max="64" step="0.5" required></label>
        <label class="inline">ディスク GiB <input name="disk" type="number" max="1024" required></label>
        <button class="primary" type="submit" ${c.operation && !c.operation.startsWith("failed:") ? raw("disabled") : ""}>適用</button>
      </form>
      <div class="actions spaced-top">${Object.entries(SIZES).map(([k, s]) => html`<button type="button" data-size-preset="${k}">${s.label} (${s.cpus} vCPU · ${gib(s.memoryMiB)} GiB)</button>`)}</div>
    </div>
    ${snapshots ? html`<div class="card">
      <h2>スナップショット</h2>
      <p class="hint">クラスタをいったん止めて、全ノードのディスク (etcd を含む) と NFS の PV のデータを丸ごと保存し、また起動します。
        戻すと、ノードの台数・サイズ・中身がその時点に戻ります (あとで足したノードは消え、消したノードは戻ります)。
        止めている間 (1〜2 分) はクラスタを使えません。XFS なら容量はほとんど使いません。</p>
      ${snapshots.length ? html`<div class="table-wrap"><table>
        <thead><tr><th>名前</th><th>日時</th><th>ノード</th><th></th></tr></thead>
        <tbody>${snapshots.map((sn) => html`<tr><td><strong>${sn.name}</strong></td><td>${new Date(sn.createdAt).toLocaleString()}</td>
          <td>${sn.nodes.length} 台${sn.nfs ? " + NFS" : ""}</td>
          <td class="actions"><button data-restore-snap="${sn.name}" ${clusterBusy ? raw("disabled") : ""}>戻す</button>
            <button class="danger" data-del-snap="${sn.name}" ${clusterBusy ? raw("disabled") : ""}>削除</button></td></tr>`)}</tbody>
      </table></div>` : html`<p class="hint">まだありません。</p>`}
      <form id="snap-form" class="inline spaced-top" autocomplete="off">
        <input name="name" placeholder="before-upgrade (省略すると日時)" pattern="[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?" title="英小文字・数字・-">
        <button class="primary" type="submit" ${clusterBusy ? raw("disabled") : ""}>スナップショットを取る</button>
      </form>
    </div>` : ""}
    <div class="card" id="addons-card"><h2>アドオン</h2><p class="hint">読み込み中…</p></div>
    <div class="card">
      <h2>ポートの転送 (LAN からの入口)</h2>
      <p class="hint">ミニPC のポートをクラスタの IP (LoadBalancer の IP など) に転送します。LAN の PC から <code>&lt;ミニPC の IP&gt;:ポート</code> で届きます。</p>
      ${forwards.length ? html`<div class="table-wrap"><table>
        <thead><tr><th>プロトコル</th><th class="num">ホストのポート</th><th>転送先</th><th></th></tr></thead>
        <tbody>${forwards.map((f) => html`<tr><td>${f.proto}</td><td class="num">${f.hostPort}</td><td><code>${f.ip}:${f.port}</code></td>
          <td><button class="danger" data-del-forward="${f.proto}/${f.hostPort}">削除</button></td></tr>`)}</tbody></table></div>` : ""}
      <form id="forward-form" class="inline spaced-top">
        <select name="proto"><option>tcp</option><option>udp</option></select>
        <label class="inline">ホストのポート <input name="hostPort" type="number" min="1" max="65535" placeholder="8080" required></label>
        <span>→</span>
        <input name="ip" placeholder="${c.loadBalancerPool ? c.loadBalancerPool.split("-")[0] : "172.30.x.y"}" required>
        <span>:</span>
        <input name="port" type="number" min="1" max="65535" placeholder="80" required>
        <button type="submit">追加</button>
      </form>
    </div>
    <div class="card">
      <h2>シリアルコンソールのログ</h2>
      <div class="inline spaced-bottom">
        <select id="serial-machine">${c.machines.map((m) => html`<option ${m.name === serialState.machine ? raw("selected") : ""}>${m.name}</option>`)}</select>
        <label class="inline"><input type="checkbox" id="serial-auto" ${serialState.auto ? raw("checked") : ""}> 自動更新</label>
      </div>
      <pre class="log" id="serial">読み込み中…</pre>
    </div>`;

  app.querySelectorAll("[data-act]").forEach((b) => b.addEventListener("click", async () => {
    const act = b.dataset.act;
    if (act === "delete" && !confirm(`クラスタ ${c.name} を削除します。ノードと PV (NFS を含む) のデータも消えます。よろしいですか?`)) return;
    b.disabled = true;
    try {
      if (act === "delete") {
        await api("DELETE", `/api/clusters/${enc}`);
        toast(`クラスタ ${c.name} を削除しました`);
        location.hash = "#/";
        return;
      }
      await api("POST", `/api/clusters/${enc}/${act}`);
      toast(act === "start" ? "起動しました" : "停止しました");
      render();
    } catch (err) { toast(err.message, true); b.disabled = false; }
  }));
  const ambientBtn = document.getElementById("ho-ambient");
  if (ambientBtn) ambientBtn.addEventListener("click", async () => {
    // chapter_istio-ambient-mode の 2 つ目のクラスタ。名前は kind の istio-ambient に合わせる
    ambientBtn.disabled = true;
    ambientBtn.textContent = "作成中…";
    try {
      const a = await api("POST", "/api/clusters", { name: "istio-ambient", profile: "cnd-handson-ambient", worker: c.worker });
      toast(`クラスタ ${a.name} を作りました。準備ができたら、ハンズオンのターミナルを開き直してください`);
      render();
    } catch (err) { toast(err.message, true); ambientBtn.disabled = false; ambientBtn.textContent = "Istio ambient の章のクラスタを作る"; }
  });
  loadAddons(c);
  loadClusterUsage(c);
  app.querySelectorAll("[data-del-forward]").forEach((b) => b.addEventListener("click", async () => {
    try { await api("DELETE", `/api/clusters/${enc}/forwards/${b.dataset.delForward}`); toast("転送を削除しました"); render(); } catch (err) { toast(err.message, true); }
  }));
  clusterOpActive = !!c.operation && !c.operation.startsWith("failed:");
  const rf = document.getElementById("resize-form");
  const fillResize = () => {
    const sz = rf.role.value === "worker" ? c.worker : c.controlPlane;
    rf.cpus.value = sz.cpus;
    rf.mem.value = sz.memoryMiB / 1024;
    rf.disk.value = sz.diskGiB;
    rf.disk.min = sz.diskGiB; // ディスクは広げるだけ
  };
  fillResize();
  rf.role.addEventListener("change", fillResize);
  app.querySelectorAll("[data-size-preset]").forEach((b) => b.addEventListener("click", () => {
    const s = SIZES[b.dataset.sizePreset];
    rf.cpus.value = s.cpus;
    rf.mem.value = s.memoryMiB / 1024;
  }));
  rf.addEventListener("submit", async (e) => {
    e.preventDefault();
    const role = rf.role.value;
    const n = c.machines.filter((m) => m.role === role).length;
    const size = { cpus: Number(rf.cpus.value), memoryMiB: Math.round(Number(rf.mem.value) * 1024), diskGiB: Number(rf.disk.value) };
    const label = role === "worker" ? "ワーカー" : "コントロールプレーン";
    if (!confirm(`${label} ${n} 台を 1 台ずつ再起動して、${size.cpus} vCPU · ${gib(size.memoryMiB)} GiB · ディスク ${size.diskGiB} GiB にします。よろしいですか?`)) return;
    try {
      await api("POST", `/api/clusters/${enc}/resize`, { role, size });
      toast(`${label}のサイズの変更を始めました。1 台ずつ再起動します`);
      document.activeElement.blur();
      render();
    } catch (err) { toast(err.message, true); }
  });
  const snapForm = document.getElementById("snap-form");
  if (snapForm) snapForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    const n = snapForm.name.value.trim();
    if (!confirm(`クラスタ ${c.name} をいったん止めてスナップショット${n ? ` ${n}` : ""} を取ります。止めている間はクラスタを使えません。よろしいですか?`)) return;
    try {
      await api("POST", `/api/clusters/${enc}/snapshots`, n ? { name: n } : {});
      toast("スナップショットを取り始めました");
      document.activeElement.blur();
      render();
    } catch (err) { toast(err.message, true); }
  });
  app.querySelectorAll("[data-restore-snap]").forEach((b) => b.addEventListener("click", async () => {
    const n = b.dataset.restoreSnap;
    if (!confirm(`クラスタ ${c.name} をスナップショット ${n} の状態に戻します。それ以降の変更 (Kubernetes の中身、ノードの台数・サイズ、NFS のデータ) はすべて消えます。よろしいですか?`)) return;
    try { await api("POST", `/api/clusters/${enc}/snapshots/${encodeURIComponent(n)}/restore`); toast(`${n} に戻し始めました`); render(); } catch (err) { toast(err.message, true); }
  }));
  app.querySelectorAll("[data-del-snap]").forEach((b) => b.addEventListener("click", async () => {
    const n = b.dataset.delSnap;
    if (!confirm(`スナップショット ${n} を削除します。よろしいですか?`)) return;
    try { await api("DELETE", `/api/clusters/${enc}/snapshots/${encodeURIComponent(n)}`); toast("削除しました"); render(); } catch (err) { toast(err.message, true); }
  }));
  const sf = document.getElementById("scale-form");
  sf.addEventListener("submit", async (e) => {
    e.preventDefault();
    const have = c.machines.filter((m) => m.role === "worker").length;
    const workers = Number(sf.workers.value);
    if (workers === have) return;
    if (workers < have && !confirm(`ワーカーを ${have} 台から ${workers} 台に減らします。番号の大きい ${have - workers} 台を drain してから削除します。よろしいですか?`)) return;
    try {
      await api("POST", `/api/clusters/${enc}/scale`, { workers });
      toast(workers > have ? `ワーカーを ${workers - have} 台追加しています` : `ワーカーを ${have - workers} 台減らしています`);
      document.activeElement.blur();
      render();
    } catch (err) { toast(err.message, true); }
  });
  document.getElementById("forward-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const f = e.target;
    try {
      await api("POST", `/api/clusters/${enc}/forwards`, { proto: f.proto.value, hostPort: Number(f.hostPort.value), ip: f.ip.value.trim(), port: Number(f.port.value) });
      toast("転送を追加しました");
      f.reset();
      render();
    } catch (err) { toast(err.message, true); }
  });
  document.getElementById("serial-machine").addEventListener("change", (e) => { serialState.machine = e.target.value; loadSerial(serialState.machine); });
  document.getElementById("serial-auto").addEventListener("change", (e) => { serialState.auto = e.target.checked; });
  loadSerial(serialState.machine);
}

// ---------- 画面: Kubernetes The Hard Way ----------

function kthwPhaseBadge(phase) {
  const cls = { running: "ok", stopped: "", degraded: "warn" }[phase] ?? "warn";
  const label = { running: "実行中", stopped: "停止", degraded: "異常" }[phase] ?? phase;
  return html`<span class="badge ${cls}">${label}</span>`;
}

async function viewKTHW() {
  setNav("kthw");
  const st = await api("GET", "/api/kthw");
  const env = st.env;
  const intro = html`<p><a href="${st.repoURL}" target="_blank" rel="noopener">Kubernetes The Hard Way</a> (Kelsey Hightower) を、
    niwakube の VM で進めます。資料が求める 4 台 (jumpbox / server / node-0 / node-1) を、資料の Debian 12 ではなく最新の Debian 13 (trixie) で作ります。</p>
    <ul class="hint">
      <li>niwakube が済ませること: 4 台の用意 (01)、4 台への root の SSH、jumpbox の root の鍵の配布、ホスト名 (server.kubernetes.local など)、
        jumpbox の <code>/root/machines.txt</code>。03 の「Enable root SSH Access」と「Generate and Distribute SSH Keys」は飛ばせます</li>
      <li>02 で <code>git clone</code> したら、<code>cp ~/machines.txt kubernetes-the-hard-way/</code> で machines.txt を作業ディレクトリに置きます</li>
      <li>資料は、原典 (英語) の最新版を niwakube が日本語に訳したものを、ターミナルと並べて表示します。コマンドは原典のままです
        (訳文のライセンスは原典と同じ CC BY-NC-SA 4.0)。章ごとに niwakube と Debian 13 での読み替えを出します</li>
      <li>章を終えたところで 4 台のスナップショットを取っておくと、失敗してもその章の終わりからやり直せます</li>
    </ul>`;
  if (!env) {
    current.live = false;
    app.innerHTML = html`
      <h1>Kubernetes The Hard Way</h1>
      <div class="card">${intro}</div>
      <div class="card">
        <h2>4 台を作る</h2>
        ${st.available
          ? html`<p class="hint">jumpbox (1 vCPU · 1 GiB · 10 GiB) と server・node-0・node-1 (2 vCPU · 2 GiB · 20 GiB) を作ります。起動して SSH できるまで 1〜2 分かかります。</p>
            <div class="actions"><button class="primary" id="kthw-create">作成する</button></div>`
          : html`<div class="card error">${st.reason}</div>`}
      </div>`;
    const btn = document.getElementById("kthw-create");
    if (btn) btn.addEventListener("click", async () => {
      btn.disabled = true;
      btn.textContent = "作成中…";
      try {
        await api("POST", "/api/kthw");
        toast("4 台を作りました。SSH できるまで 1〜2 分かかります");
        current.live = true;
        render();
      } catch (err) { toast(err.message, true); btn.disabled = false; btn.textContent = "作成する"; }
    });
    return;
  }
  current.live = true;
  const rows = env.hosts.map((h) => html`<tr>
    <td>${h.machine ? html`<a href="#/vms/${encodeURIComponent(h.machine.name)}">${h.name}</a>` : h.name}</td>
    <td>${h.machine ? stateBadge(h.machine.status.state) : stateBadge("not-found")}</td>
    <td><code>${h.fqdn}</code></td><td><code>${h.ip || "-"}</code></td><td>${h.podSubnet ? html`<code>${h.podSubnet}</code>` : ""}</td>
    <td class="num">${h.machine ? h.machine.cpus : ""}</td><td class="num">${h.machine ? `${gib(h.machine.memoryMiB)} GiB` : ""}</td>
  </tr>`);
  app.innerHTML = html`
    <h1>Kubernetes The Hard Way ${kthwPhaseBadge(env.phase)}</h1>
    <div class="card">${intro}
      <div class="actions spaced-top"><a class="button primary" href="#/kthw/docs">資料とターミナルを並べて開く</a></div>
    </div>
    <div class="card">
      <h2>4 台</h2>
      ${env.message ? html`<p class="hint">${env.message}</p>` : ""}
      ${env.operation ? html`<p><span class="badge">処理中</span> ${env.operation}</p>` : ""}
      ${env.operationError ? html`<p class="error">失敗しました: ${env.operationError}</p>` : ""}
      <div class="table-wrap"><table>
        <thead><tr><th>名前</th><th>状態</th><th>FQDN</th><th>IP</th><th>Pod のサブネット</th><th class="num">vCPU</th><th class="num">メモリ</th></tr></thead>
        <tbody>${rows}</tbody></table></div>
      <div class="actions spaced-top">
        <button data-kthw-act="start" ${env.operation ? raw("disabled") : ""}>起動</button>
        <button data-kthw-act="stop" ${env.operation ? raw("disabled") : ""}>停止</button>
        <button class="danger" data-kthw-act="delete" ${env.operation ? raw("disabled") : ""}>削除</button>
      </div>
      <p class="hint">章を終えたところの状態は、<a href="#/kthw/docs">資料の画面</a>の「章の終わりを保存」で保存して、あとから戻せます。4 台を消すと保存したものも消えます。</p>
    </div>
    <div class="card">
      <h2>jumpbox に入る</h2>
      <p>ミニPC から root で入ります (資料の <code>ssh root@jumpbox</code>):</p>
      ${env.ssh ? html`<pre class="log">${env.ssh}</pre>` : html`<div class="empty">jumpbox がありません</div>`}
      <p class="spaced-top">jumpbox の <code>/root/machines.txt</code> (資料の machine database):</p>
      <pre class="log">${env.machinesTxt}</pre>
    </div>`;
  app.querySelectorAll("[data-kthw-act]").forEach((b) => b.addEventListener("click", async () => {
    const act = b.dataset.kthwAct;
    if (act === "delete" && !confirm("Kubernetes The Hard Way の 4 台を削除します。VM の中身はすべて消えます。よろしいですか?")) return;
    b.disabled = true;
    try {
      if (act === "delete") {
        await api("DELETE", "/api/kthw");
        toast("4 台を削除しました");
      } else {
        await api("POST", `/api/kthw/${act}`);
        toast(act === "start" ? "4 台を起動しました" : "4 台を止めました");
      }
    } catch (err) { toast(err.message, true); }
    render();
  }));
}

// viewKTHWDocs は、左に Kubernetes The Hard Way の資料 (日本語訳)、右に jumpbox のターミナルを並べる。
const KTHW_KEY = "niwakube.kthw.chapter";

async function viewKTHWDocs(chapterId) {
  setNav("kthw");
  const [chapters, st] = await Promise.all([api("GET", "/api/kthw/chapters"), api("GET", "/api/kthw")]);
  if (!chapterId) chapterId = storageGet(KTHW_KEY) || "00";
  if (!chapters.some((c) => c.id === chapterId)) chapterId = chapters[0].id;
  app.innerHTML = html`
    <h1><a href="#/kthw">Kubernetes The Hard Way</a> / 資料</h1>
    <div class="practice-grid handson-grid">
      <div>
        <div class="card">
          <div class="inline">
            <label class="inline">章 <select id="kt-chapter">${chapters.map((c) => html`<option value="${c.id}" ${c.id === chapterId ? raw("selected") : ""}>${c.id}. ${c.title}</option>`)}</select></label>
            <a class="button" id="kt-source" target="_blank" rel="noopener">原文 (英語) を開く</a>
          </div>
          <p class="hint">資料は <a href="${st.repoURL}" target="_blank" rel="noopener">kelseyhightower/kubernetes-the-hard-way</a> を niwakube が日本語に訳したものです
            (訳文のライセンスは原文と同じ <a href="https://creativecommons.org/licenses/by-nc-sa/4.0/deed.ja" target="_blank" rel="noopener">CC BY-NC-SA 4.0</a>)。
            コマンドの「ターミナルに貼る」で右に貼り、Enter で実行します。</p>
        </div>
        <div id="kt-notes"></div>
        <div class="card md" id="kt-doc"><p class="hint">読み込み中…</p></div>
        <div class="card"><div class="actions"><button type="button" id="kt-prev">前の章</button><button type="button" class="primary" id="kt-next">次の章へ</button></div></div>
        <div class="card" id="kt-snap"></div>
      </div>
      <div>
        <div class="inline spaced-bottom"><strong>ターミナル (jumpbox)</strong> <span class="badge" id="term-status">未接続</span> <button id="term-reconnect" hidden>再接続</button></div>
        ${st.env ? html`<div class="term-wrap" id="term"></div>`
          : html`<div class="card"><p>4 台がまだありません。<a href="#/kthw">Kubernetes The Hard Way の画面</a>で作ると、ここに jumpbox のターミナルが出ます。</p></div>`}
      </div>
    </div>`;
  app.classList.add("wide");
  let closeTerm = () => {};
  let paste = () => toast("ターミナルがありません", true);
  if (st.env) {
    await loadXterm();
    closeTerm = mountTerminal(document.getElementById("term"), "kthw", document.getElementById("term-status"), document.getElementById("term-reconnect"), "/api/kthw/terminal");
    paste = (text) => closeTerm.paste(text);
  }
  let pollTimer = null;
  teardown = () => { closeTerm(); clearTimeout(pollTimer); app.classList.remove("wide"); };

  // 章の終わりのスナップショット。取る・戻すは裏で進むので、終わるまで GET /api/kthw を見に行く
  const snapEl = document.getElementById("kt-snap");
  let env = st.env, snaps = [];
  const title = (id) => { const c = chapters.find((x) => x.id === id); return c ? `${c.id}. ${c.title}` : id; };
  const renderSnaps = () => {
    const id = document.getElementById("kt-chapter").value;
    if (!env) {
      snapEl.innerHTML = html`<h2>章の終わりを保存</h2><p class="hint">4 台を作ると、章を終えたところの状態を保存して、あとから戻せます。</p>`;
      return;
    }
    const busy = !!env.operation;
    const savable = id !== "00" && id !== "13";
    const mine = snaps.find((x) => x.chapter === id);
    const before = [...snaps].reverse().find((x) => x.chapter < id); // この章の始め = 前にある一番近い章の終わり
    snapEl.innerHTML = html`
      <h2>章の終わりを保存</h2>
      ${busy ? html`<p><span class="badge">処理中</span> ${env.operation}</p>` : ""}
      ${env.operationError ? html`<p class="error">失敗しました: ${env.operationError}</p>` : ""}
      <div class="actions">
        ${savable ? html`<button type="button" class="primary" data-kt-snap="${id}" ${busy ? raw("disabled") : ""}>${mine ? "この章の終わりを保存し直す" : "この章の終わりを保存"}</button>` : ""}
        ${before ? html`<button type="button" data-kt-restore="${before.chapter}" ${busy ? raw("disabled") : ""}>この章の始めに戻す (${title(before.chapter)} の終わり)</button>` : ""}
      </div>
      ${snaps.length ? html`<div class="table-wrap spaced-top"><table>
        <thead><tr><th>章の終わり</th><th>保存した日時</th><th></th></tr></thead>
        <tbody>${snaps.map((x) => html`<tr><td>${title(x.chapter)}</td><td>${new Date(x.createdAt).toLocaleString()}</td>
          <td><div class="actions"><button type="button" data-kt-restore="${x.chapter}" ${busy ? raw("disabled") : ""}>戻す</button>
          <button type="button" class="danger" data-kt-delsnap="${x.chapter}" ${busy ? raw("disabled") : ""}>削除</button></div></td></tr>`)}</tbody>
      </table></div>` : html`<p class="hint">まだ保存していません。</p>`}
      <p class="hint">保存するときと戻すときは、4 台を止めて複製し、また起動します (1〜2 分)。そのあいだターミナルは切れるので、終わったら「再接続」を押してください。
        11 章で足したルートは再起動で消えるので、11 章より後の状態を保存・復元したあとは、11 章のコマンドをもう一度実行します。</p>`;
  };
  const refreshSnaps = async () => {
    clearTimeout(pollTimer);
    try {
      const [s2, list] = await Promise.all([api("GET", "/api/kthw"), st.env ? api("GET", "/api/kthw/snapshots").catch(() => []) : []]);
      const wasBusy = env && env.operation;
      env = s2.env;
      snaps = list;
      if (wasBusy && env && !env.operation && !env.operationError) toast("終わりました。ターミナルは「再接続」でつなぎ直してください");
    } catch (err) { toast(err.message, true); }
    if (!document.body.contains(snapEl)) return;
    renderSnaps();
    if (env && env.operation) pollTimer = setTimeout(refreshSnaps, 3000);
  };
  snapEl.addEventListener("click", async (e) => {
    const b = e.target.closest("button");
    if (!b) return;
    try {
      if (b.dataset.ktSnap) {
        b.disabled = true;
        await api("POST", "/api/kthw/snapshots", { chapter: b.dataset.ktSnap });
        toast(`${title(b.dataset.ktSnap)} の終わりを保存し始めました`);
      } else if (b.dataset.ktRestore) {
        if (!confirm(`4 台を「${title(b.dataset.ktRestore)}」の終わりの状態に戻します。いまの状態は消えます。よろしいですか?`)) return;
        b.disabled = true;
        await api("POST", `/api/kthw/snapshots/${encodeURIComponent(b.dataset.ktRestore)}/restore`);
        toast(`${title(b.dataset.ktRestore)} の終わりに戻し始めました`);
      } else if (b.dataset.ktDelsnap) {
        if (!confirm(`「${title(b.dataset.ktDelsnap)}」の終わりのスナップショットを削除します。よろしいですか?`)) return;
        await api("DELETE", `/api/kthw/snapshots/${encodeURIComponent(b.dataset.ktDelsnap)}`);
        toast("削除しました");
      } else return;
    } catch (err) { toast(err.message, true); }
    refreshSnaps();
  });

  const docEl = document.getElementById("kt-doc");
  const load = async (id, anchor) => {
    const i = chapters.findIndex((x) => x.id === id);
    const c = chapters[i];
    document.getElementById("kt-chapter").value = id;
    history.replaceState(null, "", `#/kthw/docs/${encodeURIComponent(id)}`);
    storageSet(KTHW_KEY, id);
    document.getElementById("kt-prev").disabled = i === 0;
    document.getElementById("kt-next").disabled = i === chapters.length - 1;
    renderSnaps();
    document.getElementById("kt-notes").innerHTML = c.notes && c.notes.length
      ? html`<div class="card notes"><h2>niwakube と Debian 13 での読み替え</h2><ul>${c.notes.map((n) => html`<li>${n}</li>`)}</ul>
        <p class="hint">ほかの章も含めた一覧は <a href="https://github.com/sat0ken/niwakube/blob/main/docs/kthw.md" target="_blank" rel="noopener">docs/kthw.md</a></p></div>`
      : "";
    docEl.innerHTML = html`<p class="hint">読み込み中…</p>`;
    try {
      const page = await api("GET", `/api/kthw/chapters/${encodeURIComponent(id)}`);
      document.getElementById("kt-source").href = page.source;
      docEl.innerHTML = page.html; // サーバーで決まったタグと属性だけにしてある
      decorateDoc(docEl, paste);
      const target = anchor && document.getElementById(anchor);
      if (target) target.scrollIntoView(); else window.scrollTo(0, 0);
    } catch (err) {
      docEl.innerHTML = html`<p class="error">資料を読み込めませんでした: ${err.message}</p>`;
    }
  };
  const step = (d) => {
    const i = chapters.findIndex((x) => x.id === document.getElementById("kt-chapter").value) + d;
    if (i >= 0 && i < chapters.length) load(chapters[i].id);
  };
  document.getElementById("kt-chapter").addEventListener("change", (e) => load(e.target.value));
  document.getElementById("kt-prev").addEventListener("click", () => step(-1));
  document.getElementById("kt-next").addEventListener("click", () => step(1));
  // 資料の中のリンク: ほかの章はこの画面で開き、見出しへのリンクはスクロールする
  docEl.addEventListener("click", (e) => {
    const a = e.target.closest("a[href^='#']");
    if (!a) return;
    const href = a.getAttribute("href");
    e.preventDefault();
    if (href.startsWith("#doc:")) {
      load(href.slice(5));
    } else if (href.startsWith("#md-")) {
      const target = document.getElementById(href.slice(1));
      if (target) target.scrollIntoView({ behavior: "smooth" });
    }
  });
  await load(chapterId);
  refreshSnaps();
}

// ---------- 画面: 可観測性のハンズオン ----------

const O11Y_KEY = "niwakube.o11y";

// o11yIntro はハンズオンの画面に出す、可観測性のハンズオンへの案内。
const o11yIntro = () => html`<div class="card">
  <h2>可観測性のハンズオン (niwakube オリジナル)</h2>
  <p>kube-prometheus-stack (Prometheus・Alertmanager・Grafana) と Loki + Alloy で、メトリクス・ログ・アラートを使って障害を追いかけます。
    どのクラスタでも進められます (ワーカーのメモリは 4 GiB 以上がおすすめです)。</p>
  <div class="actions spaced-top"><a class="button primary" href="#/o11y">資料とターミナルを並べて開く</a></div>
</div>`;

// viewO11y は、左に可観測性のハンズオンの資料、右に選んだクラスタのターミナルを並べる。
async function viewO11y(name, chapterId) {
  setNav("handson");
  const [meta, clusters] = await Promise.all([api("GET", "/api/o11y/chapters"), api("GET", "/api/clusters")]);
  const chapters = meta.chapters;
  const saved = (storageGet(O11Y_KEY) || "").split("/");
  const ready = clusters.filter((c) => c.status.phase === "ready");
  if (!name) name = saved[0];
  if (!ready.some((c) => c.name === name)) name = ready.length ? ready[0].name : "";
  if (!chapterId) chapterId = saved[1];
  if (!chapters.some((c) => c.id === chapterId)) chapterId = chapters[0].id;
  app.innerHTML = html`
    <h1><a href="#/handson">ハンズオン</a> / 可観測性</h1>
    <div class="practice-grid handson-grid">
      <div>
        <div class="card">
          <div class="inline">
            <label class="inline">章 <select id="ob-chapter">${chapters.map((c) => html`<option value="${c.id}" ${c.id === chapterId ? raw("selected") : ""}>${c.id}. ${c.title}</option>`)}</select></label>
            <a class="button" id="ob-source" target="_blank" rel="noopener">GitHub で開く</a>
          </div>
          <p class="hint">niwakube オリジナルの教材です。コマンドの「ターミナルに貼る」で右に貼り、Enter で実行します。</p>
        </div>
        <div class="card md" id="ob-doc"><p class="hint">読み込み中…</p></div>
        <div class="card"><div class="actions"><button type="button" id="ob-prev">前の章</button><button type="button" class="primary" id="ob-next">次の章へ</button></div></div>
      </div>
      <div>
        ${ready.length ? html`
          <div class="inline spaced-bottom"><label class="inline">クラスタ <select id="ob-cluster">${ready.map((c) => html`<option value="${c.name}" ${c.name === name ? raw("selected") : ""}>${c.name}</option>`)}</select></label>
            <span class="badge" id="term-status">未接続</span> <button id="term-reconnect" hidden>再接続</button></div>
          <div class="card" id="ob-addons"><p class="hint">アドオンを確かめています…</p></div>
          <div class="term-wrap" id="term"></div>`
        : html`<div class="card"><p>準備のできたクラスタがありません。<a href="#/clusters/new">クラスタを作る</a>と、ここにターミナルが出ます (ワーカーのメモリは 4 GiB 以上がおすすめです)。</p></div>`}
      </div>
    </div>`;
  app.classList.add("wide");
  let closeTerm = () => {};
  let paste = () => toast("ターミナルがありません", true);
  let addonTimer2 = null;
  teardown = () => { closeTerm(); clearTimeout(addonTimer2); app.classList.remove("wide"); };
  if (name) {
    await loadXterm();
    closeTerm = mountTerminal(document.getElementById("term"), name, document.getElementById("term-status"), document.getElementById("term-reconnect"));
    paste = (text) => closeTerm.paste(text);
    document.getElementById("ob-cluster").addEventListener("change", (e) => {
      location.hash = `#/o11y/${encodeURIComponent(e.target.value)}/${encodeURIComponent(document.getElementById("ob-chapter").value)}`;
    });
  }

  // 使うアドオン (kube-prometheus-stack と Loki) の状態。入っていなければここから入れられる
  const addonsEl = document.getElementById("ob-addons");
  const loadO11yAddons = async () => {
    clearTimeout(addonTimer2);
    if (!addonsEl) return;
    const enc = encodeURIComponent(name);
    let list;
    try {
      list = (await api("GET", `/api/clusters/${enc}/addons`)).filter((a) => meta.addons.includes(a.id));
    } catch (err) {
      addonsEl.innerHTML = html`<p class="hint">アドオンを読み込めません: ${err.message}</p>`;
      return;
    }
    if (!document.body.contains(addonsEl)) return;
    const busy = list.some((a) => a.state === "installing" || a.state === "uninstalling");
    const all = list.length === meta.addons.length && list.every((a) => a.state === "installed");
    addonsEl.innerHTML = html`
      <div class="inline"><strong>使うアドオン</strong> ${all ? html`<span class="badge ok">そろっています</span>` : ""}</div>
      <ul class="plain">${list.map((a) => {
        const [cls, label] = ADDON_STATE[a.state] || ["", "入っていません"];
        return html`<li>${a.name} ${a.state ? html`<span class="badge ${cls}">${label}</span>` : html`<span class="hint">${label}</span>`}
          ${a.state !== "installed" && a.available ? html`<button type="button" class="primary" data-ob-install="${a.id}" ${busy ? raw("disabled") : ""}>入れる</button>` : ""}
          ${!a.available && a.reason ? html`<span class="hint">${a.reason}</span>` : ""}
          ${a.error ? html`<div class="hint">${a.error}</div>` : ""}</li>`;
      })}</ul>
      ${all ? "" : html`<p class="hint">1 章の「準備」で入れます (数分かかります)。クラスタの画面のアドオンの欄からも入れられます。</p>`}`;
    if (busy) addonTimer2 = setTimeout(loadO11yAddons, 5000);
  };
  if (addonsEl) {
    addonsEl.addEventListener("click", async (e) => {
      const b = e.target.closest("[data-ob-install]");
      if (!b) return;
      b.disabled = true;
      try { await api("POST", `/api/clusters/${encodeURIComponent(name)}/addons/${b.dataset.obInstall}`); toast("入れ始めました (数分かかります)"); } catch (err) { toast(err.message, true); }
      loadO11yAddons();
    });
    loadO11yAddons();
  }

  const docEl = document.getElementById("ob-doc");
  const load = async (id, anchor) => {
    const i = chapters.findIndex((x) => x.id === id);
    if (i < 0) return;
    document.getElementById("ob-chapter").value = id;
    history.replaceState(null, "", name ? `#/o11y/${encodeURIComponent(name)}/${encodeURIComponent(id)}` : `#/o11y`);
    storageSet(O11Y_KEY, `${name}/${id}`);
    document.getElementById("ob-prev").disabled = i === 0;
    document.getElementById("ob-next").disabled = i === chapters.length - 1;
    docEl.innerHTML = html`<p class="hint">読み込み中…</p>`;
    try {
      const page = await api("GET", `/api/o11y/chapters/${encodeURIComponent(id)}`);
      document.getElementById("ob-source").href = page.source;
      docEl.innerHTML = page.html; // サーバーで決まったタグと属性だけにしてある
      decorateDoc(docEl, paste);
      const target = anchor && document.getElementById(anchor);
      if (target) target.scrollIntoView(); else window.scrollTo(0, 0);
    } catch (err) {
      docEl.innerHTML = html`<p class="error">資料を読み込めませんでした: ${err.message}</p>`;
    }
  };
  const step = (d) => {
    const i = chapters.findIndex((x) => x.id === document.getElementById("ob-chapter").value) + d;
    if (i >= 0 && i < chapters.length) load(chapters[i].id);
  };
  document.getElementById("ob-chapter").addEventListener("change", (e) => load(e.target.value));
  document.getElementById("ob-prev").addEventListener("click", () => step(-1));
  document.getElementById("ob-next").addEventListener("click", () => step(1));
  docEl.addEventListener("click", (e) => {
    const a = e.target.closest("a[href^='#']");
    if (!a) return;
    const href = a.getAttribute("href");
    e.preventDefault();
    if (href.startsWith("#doc:")) load(href.slice(5));
    else if (href.startsWith("#md-")) {
      const target = document.getElementById(href.slice(1));
      if (target) target.scrollIntoView({ behavior: "smooth" });
    }
  });
  await load(chapterId);
}

// ---------- 画面: VM ----------

async function viewVMs() {
  setNav("vms");
  const vms = await api("GET", "/api/vms");
  const standalone = vms.filter((v) => !v.cluster);
  const inCluster = vms.filter((v) => v.cluster);
  const rows = (list, actions) => list.map((v) => html`<tr>
    <td><a href="#/vms/${encodeURIComponent(v.name)}">${v.name}</a></td><td>${stateBadge(v.status.state)}</td>
    ${v.cluster ? html`<td><a href="#/clusters/${encodeURIComponent(v.cluster)}">${v.cluster}</a> <span class="hint">${v.role}</span></td>` : html`<td>${v.image}</td>`}
    <td><code>${v.ip}</code></td><td class="num">${v.cpus}</td><td class="num">${gib(v.memoryMiB)} GiB</td><td class="num">${v.diskGiB} GiB</td>
    ${actions ? html`<td><div class="actions"><button data-vm-act="start" data-vm="${v.name}">起動</button><button data-vm-act="stop" data-vm="${v.name}">停止</button><button class="danger" data-vm-act="delete" data-vm="${v.name}">削除</button></div></td>` : ""}
  </tr>`);
  app.innerHTML = html`
    <h1>VM</h1>
    <div class="card">
      <h2>単体の VM</h2>
      ${standalone.length ? html`<div class="table-wrap"><table>
        <thead><tr><th>名前</th><th>状態</th><th>イメージ</th><th>IP</th><th class="num">vCPU</th><th class="num">メモリ</th><th class="num">ディスク</th><th></th></tr></thead>
        <tbody>${rows(standalone, true)}</tbody></table></div>` : html`<div class="empty">単体の VM はありません</div>`}
      <form id="vm-form" class="inline spaced-top" autocomplete="off">
        <input name="name" placeholder="名前" required pattern="[a-z0-9]([a-z0-9\\-]{0,30}[a-z0-9])?" maxlength="32">
        <label class="inline">vCPU <input name="cpus" type="number" min="1" max="32" value="2"></label>
        <label class="inline">メモリ GiB <input name="mem" type="number" min="1" max="64" value="4"></label>
        <label class="inline">ディスク GiB <input name="disk" type="number" min="5" max="1024" value="30"></label>
        <button class="primary" type="submit">VM を作る</button>
      </form>
      <p class="hint">Ubuntu 26.04 の VM を作ります。ミニPC から <code>ssh -i /var/lib/niwakube/ssh/id_ed25519 ubuntu@&lt;IP&gt;</code> でログインできます。</p>
    </div>
    <div class="card">
      <h2>クラスタのノード</h2>
      ${inCluster.length ? html`<div class="table-wrap"><table>
        <thead><tr><th>名前</th><th>状態</th><th>クラスタ</th><th>IP</th><th class="num">vCPU</th><th class="num">メモリ</th><th class="num">ディスク</th></tr></thead>
        <tbody>${rows(inCluster, false)}</tbody></table></div>` : html`<div class="empty">ありません</div>`}
    </div>`;

  app.querySelectorAll("[data-vm-act]").forEach((b) => b.addEventListener("click", async () => {
    const name = b.dataset.vm, act = b.dataset.vmAct;
    if (act === "delete" && !confirm(`VM ${name} を削除します。よろしいですか?`)) return;
    b.disabled = true;
    try {
      if (act === "delete") await api("DELETE", `/api/vms/${encodeURIComponent(name)}`);
      else await api("POST", `/api/vms/${encodeURIComponent(name)}/${act}`);
      toast(`${name}: ${{ start: "起動しました", stop: "停止しました", delete: "削除しました" }[act]}`);
      render();
    } catch (err) { toast(err.message, true); b.disabled = false; }
  }));
  document.getElementById("vm-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const f = e.target;
    const btn = f.querySelector("button[type=submit]");
    btn.disabled = true;
    try {
      const vm = await api("POST", "/api/vms", { name: f.name.value.trim(), cpus: Number(f.cpus.value), memoryMiB: Number(f.mem.value) * 1024, diskGiB: Number(f.disk.value) });
      toast(`VM ${vm.name} を作りました (${vm.ip})`);
      f.reset();
      render();
    } catch (err) { toast(err.message, true); } finally { btn.disabled = false; }
  });
}

async function viewVM(name) {
  setNav("vms");
  const v = await api("GET", `/api/vms/${encodeURIComponent(name)}`);
  serialState.machine = v.name;
  app.innerHTML = html`
    <h1>${v.name} ${stateBadge(v.status.state)}</h1>
    <div class="card">
      <dl class="kv">
        ${v.cluster ? html`<dt>クラスタ</dt><dd><a href="#/clusters/${encodeURIComponent(v.cluster)}">${v.cluster}</a> (${v.role})</dd>` : ""}
        <dt>IP / MAC</dt><dd><code>${v.ip}</code> <code>${v.mac}</code></dd>
        <dt>リソース</dt><dd>${v.cpus} vCPU · ${gib(v.memoryMiB)} GiB · ${v.diskGiB} GiB</dd>
        <dt>イメージ</dt><dd>${v.image}</dd>
        <dt>バックエンド</dt><dd>${v.backend}</dd>
        ${v.status.detail ? html`<dt>詳細</dt><dd>${v.status.detail}</dd>` : ""}
      </dl>
    </div>
    <div class="card">
      <h2>サイズを変える</h2>
      ${v.cluster
        ? html`<p class="hint">クラスタのノードは、<a href="#/clusters/${encodeURIComponent(v.cluster)}">クラスタの画面</a>の「ノードのサイズを変える」から変えます
            (drain してから 1 台ずつ再起動します)。</p>`
        : html`<p class="hint">${v.status.state === "running" ? "VM を止めてサイズを変え、起動し直します。" : "止まっている VM のサイズを変えます。"}
            ディスクは広げるだけで、パーティションは起動時に広がります。</p>
          <form id="vm-resize-form" class="inline" autocomplete="off">
            <label class="inline">vCPU <input name="cpus" type="number" min="1" max="32" value="${v.cpus}" required></label>
            <label class="inline">メモリ GiB <input name="mem" type="number" min="0.5" max="64" step="0.5" value="${v.memoryMiB / 1024}" required></label>
            <label class="inline">ディスク GiB <input name="disk" type="number" min="${v.diskGiB}" max="1024" value="${v.diskGiB}" required></label>
            <button class="primary" type="submit">適用</button>
          </form>`}
    </div>
    <div class="card">
      <h2>シリアルコンソールのログ</h2>
      <label class="inline spaced-bottom"><input type="checkbox" id="serial-auto" ${serialState.auto ? raw("checked") : ""}> 自動更新</label>
      <pre class="log" id="serial">読み込み中…</pre>
    </div>`;
  document.getElementById("serial-auto").addEventListener("change", (e) => { serialState.auto = e.target.checked; });
  const vf = document.getElementById("vm-resize-form");
  if (vf) vf.addEventListener("submit", async (e) => {
    e.preventDefault();
    const req = { cpus: Number(vf.cpus.value), memoryMiB: Math.round(Number(vf.mem.value) * 1024), diskGiB: Number(vf.disk.value) };
    if (v.status.state === "running" && !confirm(`${v.name} を再起動して、${req.cpus} vCPU · ${gib(req.memoryMiB)} GiB · ディスク ${req.diskGiB} GiB にします。よろしいですか?`)) return;
    const btn = vf.querySelector("button[type=submit]");
    btn.disabled = true;
    btn.textContent = "変更中…";
    try {
      await api("POST", `/api/vms/${encodeURIComponent(v.name)}/resize`, req);
      toast(`${v.name} のサイズを変えました`);
      document.activeElement.blur();
      render();
    } catch (err) {
      toast(err.message, true);
      btn.disabled = false;
      btn.textContent = "適用";
    }
  });
  loadSerial(v.name);
}

// ---------- 画面: ターミナル ----------

function loadScript(src) {
  return new Promise((resolve, reject) => {
    if (document.querySelector(`script[src="${src}"]`)) return resolve();
    const s = document.createElement("script");
    s.src = src;
    s.onload = resolve;
    s.onerror = () => reject(new Error(`${src} を読み込めません`));
    document.head.appendChild(s);
  });
}

function loadCSS(href) {
  if (document.querySelector(`link[href="${href}"]`)) return;
  const l = document.createElement("link");
  l.rel = "stylesheet";
  l.href = href;
  document.head.appendChild(l);
}

// loadXterm は xterm.js を読み込む (ターミナルを使う画面で 1 度だけ)。
async function loadXterm() {
  loadCSS("/ui/vendor/xterm/xterm.css");
  await loadScript("/ui/vendor/xterm/xterm.js");
  await loadScript("/ui/vendor/xterm/addon-fit.js");
}

// mountTerminal は el にクラスタ name のシェル (ミニPC の一時ユーザーのサンドボックス) をつなぐ。
// statusEl に接続の状態を出し、reconnectBtn を切断時に表示する。戻り値は後片付けの関数。
function mountTerminal(el, name, statusEl, reconnectBtn, path = `/api/clusters/${encodeURIComponent(name)}/terminal`) {
  const term = new Terminal({
    cursorBlink: true,
    fontSize: 14,
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, "Noto Sans Mono CJK JP", monospace',
    scrollback: 5000,
    theme: { background: "#111613", foreground: "#e3ebe6" },
  });
  const fit = new FitAddon.FitAddon();
  term.loadAddon(fit);
  term.open(el);
  fit.fit();
  term.focus();

  const encoder = new TextEncoder();
  let ws = null;
  const status = (text, cls) => { statusEl.textContent = text; statusEl.className = `badge ${cls}`; };
  const send = (data) => { if (ws && ws.readyState === WebSocket.OPEN) ws.send(data); };
  const sendSize = () => send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows }));
  const connect = () => {
    const proto = location.protocol === "https:" ? "wss:" : "ws:";
    ws = new WebSocket(`${proto}//${location.host}${path}`);
    ws.binaryType = "arraybuffer";
    status("接続中", "info");
    reconnectBtn.hidden = true;
    ws.onopen = () => { status("接続済み", "ok"); sendSize(); };
    ws.onmessage = (e) => term.write(typeof e.data === "string" ? e.data : new Uint8Array(e.data));
    ws.onclose = (e) => {
      status("切断", "");
      term.write(`\r\n\x1b[33m[切断されました${e.reason ? `: ${e.reason}` : ""}]\x1b[0m\r\n`);
      reconnectBtn.hidden = false;
    };
  };
  term.onData((d) => send(encoder.encode(d)));
  term.onBinary((d) => send(Uint8Array.from(d, (c) => c.charCodeAt(0))));
  term.onResize(sendSize);
  const onWindowResize = () => fit.fit();
  window.addEventListener("resize", onWindowResize);
  const onReconnect = () => { term.reset(); connect(); term.focus(); };
  reconnectBtn.addEventListener("click", onReconnect);
  connect();

  const cleanup = () => {
    window.removeEventListener("resize", onWindowResize);
    reconnectBtn.removeEventListener("click", onReconnect);
    if (ws) { ws.onclose = null; ws.close(); }
    term.dispose();
  };
  // paste は文字列をターミナルに貼る (実行はしない。複数行は bracketed paste で 1 度に貼る)
  cleanup.paste = (text) => { term.paste(text); term.focus(); };
  return cleanup;
}

// viewTerminal はクラスタの kubeconfig を設定したシェルを開く。
async function viewTerminal(name) {
  setNav("");
  await loadXterm();
  const enc = encodeURIComponent(name);
  app.innerHTML = html`
    <h1><a href="#/clusters/${enc}">${name}</a> のターミナル <span class="badge info" id="term-status">接続中</span></h1>
    <div class="term-wrap" id="term"></div>
    <div class="actions spaced-top">
      <button id="term-reconnect" hidden>再接続</button>
      <a class="button" href="#/clusters/${enc}">クラスタの画面に戻る</a>
    </div>
    <p class="hint">kubectl (<code>k</code>) が設定済みのシェルです (Talos のクラスタは talosctl も)。
      ミニPC の権限の無い一時ユーザーで動き、ホームはこのセッションだけのもので、閉じると消えます。</p>`;
  // ほかの画面に移るときに閉じる
  teardown = mountTerminal(document.getElementById("term"), name, document.getElementById("term-status"), document.getElementById("term-reconnect"));
}

// ---------- アドオンのカタログ ----------

const ADDON_STATE = { installing: ["warn", "入れています…"], uninstalling: ["warn", "外しています…"], installed: ["ok", "入っています"], failed: ["danger", "失敗"] };
let addonTimer = null;

// loadAddons はクラスタの画面のアドオンのカードを埋める。入れている・外している間は 5 秒ごとに読み直す。
async function loadAddons(c) {
  clearTimeout(addonTimer);
  const card = document.getElementById("addons-card");
  if (!card) return;
  const enc = encodeURIComponent(c.name);
  let list;
  try {
    list = await api("GET", `/api/clusters/${enc}/addons`);
  } catch (err) {
    card.innerHTML = html`<h2>アドオン</h2><p class="hint">読み込めません: ${err.message}</p>`;
    return;
  }
  if (!document.body.contains(card)) return; // ほかの画面に移った
  const busy = list.some((a) => a.state === "installing" || a.state === "uninstalling");
  card.innerHTML = html`
    <h2>アドオン</h2>
    <p class="hint">よく使うものを Helm chart で入れます (ミニPC の helm を使い、そのときの最新の chart を入れます。もう一度押すと最新に上げます)。
      入れ終わるまで数分かかります。メモリは目安で、ワーカーに空きが要ります。</p>
    <div class="table-wrap"><table>
      <thead><tr><th>アドオン</th><th>状態</th><th class="num">メモリの目安</th><th></th></tr></thead>
      <tbody>${list.map((a) => {
        const [cls, label] = ADDON_STATE[a.state] || ["", "入っていません"];
        const installed = a.state === "installed" || (a.state === "failed" && a.version);
        return html`<tr>
          <td><strong>${a.name}</strong> <span class="tag">${a.category}</span><div class="hint">${a.description}</div>
            ${installed ? html`<details><summary class="hint">使い方</summary><p class="hint">${a.usage}</p></details>` : ""}</td>
          <td>${a.state ? html`<span class="badge ${cls}">${label}</span>` : html`<span class="hint">${label}</span>`}
            ${a.version ? html`<div class="hint">chart ${a.version}${a.appVersion ? ` · ${a.appVersion}` : ""}</div>` : ""}
            ${a.url ? html`<div><a href="${a.url}" target="_blank" rel="noopener">${a.url}</a> <span class="hint">(ミニPC から。LAN からは下のポートの転送で)</span></div>` : ""}
            ${a.error ? html`<div class="hint">${a.error}</div>` : ""}
            ${!a.available && a.reason ? html`<div class="hint">${a.reason}</div>` : ""}</td>
          <td class="num">${a.memoryMiB >= 1024 ? `${a.memoryMiB / 1024} GiB` : `${a.memoryMiB} MiB`}</td>
          <td class="actions">${a.available ? html`
            <button class="${installed ? "" : "primary"}" data-addon-install="${a.id}" ${busy ? raw("disabled") : ""}>${installed ? "最新に上げる" : "入れる"}</button>
            ${installed ? html`<button class="danger" data-addon-uninstall="${a.id}" ${busy ? raw("disabled") : ""}>外す</button>` : ""}` : ""}</td>
        </tr>`;
      })}</tbody>
    </table></div>`;
  card.querySelectorAll("[data-addon-install]").forEach((b) => b.addEventListener("click", async () => {
    b.disabled = true;
    try { await api("POST", `/api/clusters/${enc}/addons/${b.dataset.addonInstall}`); toast("入れ始めました (数分かかります)"); } catch (err) { toast(err.message, true); }
    loadAddons(c);
  }));
  card.querySelectorAll("[data-addon-uninstall]").forEach((b) => b.addEventListener("click", async () => {
    const a = list.find((x) => x.id === b.dataset.addonUninstall);
    if (!confirm(`${a.name} を外します。${a.namespace === "kube-system" ? "" : `Namespace ${a.namespace} も消えます。`}よろしいですか?`)) return;
    b.disabled = true;
    try { await api("DELETE", `/api/clusters/${enc}/addons/${a.id}`); toast("外し始めました"); } catch (err) { toast(err.message, true); }
    loadAddons(c);
  }));
  if (busy) addonTimer = setTimeout(() => loadAddons(c), 5000);
}

// ---------- リソースの使用量 (ダッシュボードの「リソースの使用量」とクラスタの画面) ----------

// 選んだ期間は画面を移っても、再読み込みしても残す
let usageRange = (() => { try { return localStorage.getItem("niwakube.usageRange") || "1h"; } catch { return "1h"; } })();
function setUsageRange(r) {
  usageRange = r;
  try { localStorage.setItem("niwakube.usageRange", r); } catch { /* 残せなくてもよい */ }
}
// 読み直す間隔: 1 時間は 10 秒刻みなので 10 秒ごと、ほかは 1 分ごと
const usageRefreshMs = () => (usageRange === "1h" ? 10000 : 60000);
const fmtCores = (v) => (v == null ? "—" : v.toFixed(v < 10 ? 2 : 1));
const fmtGiB = (mib) => (mib == null ? "—" : `${(mib / 1024).toFixed(1)} GiB`);
const fmtPct = (v) => `${v.toFixed(v > 0 && v < 10 ? 1 : 0)}%`;
const scaleMap = (m, k) => new Map([...m].map(([t, v]) => [t, v * k]));

function rangeButtons() {
  return html`<span class="segmented" role="group" aria-label="期間">${RANGES.map(([r, label]) =>
    html`<button type="button" data-range="${r}" class="${r === usageRange ? "active" : ""}" aria-pressed="${r === usageRange ? "true" : "false"}">${label}</button>`)}</span>`;
}

// foldLayers は系列のうち色を付けられない分 (s-other) を「その他」の 1 つにまとめる。
function foldLayers(items) {
  const out = items.filter((i) => i.cls !== "s-other");
  const rest = items.filter((i) => i.cls === "s-other");
  if (rest.length) {
    const values = new Map();
    for (const r of rest) for (const [t, v] of r.values) values.set(t, (values.get(t) || 0) + v);
    out.push({ label: `その他 (${rest.length})`, cls: "s-other", values });
  }
  return out;
}

// groupByCluster はノードの履歴をクラスタごとにまとめる。色は、期間を変えても変わらないように
// 今あるクラスタ (名前順)、単体の VM、消したクラスタ (名前順) の順に割り当てる。
function groupByCluster(nodes, existing) {
  const groups = new Map();
  for (const n of nodes) {
    const key = n.cluster || "";
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(n);
  }
  const deleted = [...groups.keys()].filter((k) => k && !existing.includes(k)).sort();
  const order = [...existing, "", ...deleted];
  return order.map((key, i) => ({ key, i, nodes: groups.get(key) })).filter((g) => g.nodes).map((g) => ({
    key: g.key,
    label: g.key === "" ? "単体の VM" : existing.includes(g.key) ? g.key : `${g.key} (削除済み)`,
    exists: existing.includes(g.key),
    cls: slotClass(g.i),
    nodes: g.nodes,
  }));
}

function bindRangeButtons(root, onChange) {
  root.querySelectorAll("[data-range]").forEach((b) => b.addEventListener("click", () => {
    if (b.dataset.range === usageRange) return;
    setUsageRange(b.dataset.range);
    onChange();
  }));
}

let usageTimer = null;

async function viewResources() {
  setNav("resources");
  clearTimeout(usageTimer);
  const [m, clusters] = await Promise.all([
    api("GET", `/api/metrics?range=${usageRange}`),
    api("GET", "/api/clusters").catch(() => []),
  ]);
  const existing = clusters.map((c) => c.name).sort();
  const groups = groupByCluster(m.nodes, existing);
  const cur = m.current;
  const memTotal = m.memTotalMiB;
  const rows = groups.map((g) => {
    const running = g.nodes.filter((n) => n.current);
    const cpu = stats(sumByTime(g.nodes.map((n) => n.points), (p) => p.cpu), m.to, m.step);
    const mem = stats(sumByTime(g.nodes.map((n) => n.points), (p) => p.mem), m.to, m.step);
    return {
      g, running: running.length, nodes: g.nodes.length,
      allocCPU: running.reduce((a, n) => a + n.cpus, 0), allocMem: running.reduce((a, n) => a + n.memoryMiB, 0),
      cpuNow: running.length ? running.reduce((a, n) => a + n.current.cpu, 0) : null, cpuMax: cpu.max,
      memNow: running.length ? running.reduce((a, n) => a + n.current.mem, 0) : null, memMax: mem.max,
    };
  });
  const sum = (k) => rows.reduce((a, r) => a + (r[k] || 0), 0);
  app.innerHTML = html`
    <h1>リソースの使用量 ${rangeButtons()}</h1>
    <div class="grid">
      <div class="card stat">
        <div class="label">CPU の使用率</div>
        <div class="value">${cur ? fmtPct(cur.cpu) : "—"}</div>
        <div class="sub">ホスト全体 (${m.cpus} CPU)</div>
        <div class="meter"><span data-pct="${cur ? Math.min(100, Math.round(cur.cpu)) : 0}"></span></div>
      </div>
      <div class="card stat">
        <div class="label">メモリ</div>
        <div class="value">${cur ? `${(cur.mem / 1024).toFixed(1)} / ${(memTotal / 1024).toFixed(1)} GiB` : "—"}</div>
        <div class="sub">うちノードが ${fmtGiB(sum("memNow"))}${cur && m.swapTotalMiB ? ` · スワップ ${fmtGiB(cur.swap)}` : ""}</div>
        <div class="meter"><span data-pct="${cur ? pct(cur.mem, memTotal) : 0}"></span></div>
      </div>
      <div class="card stat">
        <div class="label">待ち (PSI、直近 10 秒)</div>
        <div class="value">${cur ? `${fmtPct(cur.psiCpu)} / ${fmtPct(cur.psiMem)}` : "—"}</div>
        <div class="sub">CPU / メモリを待っていた時間の割合</div>
      </div>
    </div>
    <div class="card">
      <h2>CPU の使用率</h2>
      <p class="hint">ホスト全体の CPU のうち、何 % を使っているか。面はクラスタごとの使用量 (ノードの cgroup)、線はホスト全体 (niwakubed などホストのプロセスを含む)。</p>
      <div class="chart-box" id="ch-cpu"></div>
    </div>
    <div class="card">
      <h2>メモリ</h2>
      <p class="hint">面はクラスタごとに、ノードがホストから使っているメモリ (すぐに捨てられるページキャッシュを除く)、線はホスト全体で使っているメモリ。
        VM (cloud-hypervisor) は、ゲストが一度使ったメモリをホストに返さないので、ゲストの中で空いても減りません。</p>
      <div class="chart-box" id="ch-mem"></div>
    </div>
    <div class="card">
      <h2>リソースの待ち (PSI)</h2>
      <p class="hint">CPU やメモリが足りずに、処理が待たされていた時間の割合 (直近 10 秒の平均)。使用率に余裕があっても、ここが上がっていれば詰まっています。
        「メモリ (全部)」は、すべてのタスクが同時に待たされていた時間で、0 から離れるようならクラスタを止めるかサイズを下げる目安です。</p>
      <div class="chart-box" id="ch-psi"></div>
    </div>
    <div class="card">
      <h2>クラスタごと</h2>
      ${rows.length ? html`<div class="table-wrap"><table>
        <thead><tr><th>クラスタ</th><th class="num">動いているノード</th><th class="num">vCPU (割り当て)</th><th class="num">CPU 今 (コア)</th><th class="num">CPU 最大</th>
          <th class="num">メモリ (割り当て)</th><th class="num">メモリ 今</th><th class="num">メモリ 最大</th></tr></thead>
        <tbody>${rows.map((r) => html`<tr>
          <td><i class="sw ${r.g.cls}"></i>${r.g.exists ? html`<a href="#/clusters/${encodeURIComponent(r.g.key)}"><strong>${r.g.label}</strong></a>` : html`<strong>${r.g.label}</strong>`}</td>
          <td class="num">${r.running} / ${r.nodes}</td><td class="num">${r.allocCPU || "—"}</td>
          <td class="num">${fmtCores(r.cpuNow)}</td><td class="num">${fmtCores(r.cpuMax)}</td>
          <td class="num">${r.allocMem ? fmtGiB(r.allocMem) : "—"}</td><td class="num">${fmtGiB(r.memNow)}</td><td class="num">${fmtGiB(r.memMax)}</td></tr>`)}
          <tr class="total"><td>合計</td><td class="num">${sum("running")} / ${sum("nodes")}</td><td class="num">${sum("allocCPU")}</td><td class="num">${fmtCores(sum("cpuNow"))}</td><td></td>
            <td class="num">${fmtGiB(sum("allocMem"))}</td><td class="num">${fmtGiB(sum("memNow"))}</td><td></td></tr></tbody>
      </table></div>
      <p class="hint">最大は選んだ期間の中での値です (${usageRange === "1h" ? "10 秒" : usageRange === "7d" ? "10 分" : "1 分"}ごとの平均の最大)。</p>`
        : html`<div class="empty">この期間に動いていたノードはありません。</div>`}
    </div>`;

  const range = { from: m.from, to: m.to, step: m.step };
  const host = (pick) => new Map(m.host.map((p) => [p.t, pick(p)]));
  const byCluster = (pick, k) => foldLayers(groups.map((g) => ({ label: g.label, cls: g.cls, values: scaleMap(sumByTime(g.nodes.map((n) => n.points), pick), k) })));
  renderChart(document.getElementById("ch-cpu"), { ...range, yMax: 100, fmt: fmtPct, axisFmt: (v) => `${axisNumber(v)}%`,
    layers: byCluster((p) => p.cpu, 100 / m.cpus), lines: [{ label: "ホスト全体", cls: "s-host", values: host((p) => p.cpu) }] });
  renderChart(document.getElementById("ch-mem"), { ...range, fmt: (v) => `${v.toFixed(1)} GiB`, axisFmt: (v) => `${axisNumber(v)} GiB`,
    layers: byCluster((p) => p.mem, 1 / 1024), lines: [{ label: "ホスト全体", cls: "s-host", values: host((p) => p.mem / 1024) }],
    cap: { label: `搭載 ${(memTotal / 1024).toFixed(0)} GiB`, value: memTotal / 1024 } });
  renderChart(document.getElementById("ch-psi"), { ...range, yMax: 4, fmt: (v) => `${v.toFixed(2)}%`, axisFmt: (v) => `${axisNumber(v)}%`, lines: [
    { label: "CPU", cls: "s1", values: host((p) => p.psiCpu) },
    { label: "メモリ", cls: "s2", values: host((p) => p.psiMem) },
    { label: "メモリ (全部)", cls: "s3", values: host((p) => p.psiMemFull) },
  ] });
  bindRangeButtons(app, render);

  const tick = () => {
    if (current.view !== viewResources) return;
    if (document.hidden) { usageTimer = setTimeout(tick, 5000); return; }
    render();
  };
  usageTimer = setTimeout(tick, usageRefreshMs());
  teardown = () => clearTimeout(usageTimer);
}

// loadClusterUsage はクラスタの画面の「リソースの使用量」のカードを埋める (ノードごとの積み上げ)。
let clusterUsageTimer = null;
async function loadClusterUsage(c) {
  clearTimeout(clusterUsageTimer);
  const card = document.getElementById("usage-card");
  if (!card || card.dataset.cluster !== c.name) return;
  let m;
  try {
    m = await api("GET", `/api/metrics?range=${usageRange}&cluster=${encodeURIComponent(c.name)}`);
  } catch (err) {
    card.innerHTML = html`<h2>リソースの使用量</h2><p class="hint">読み込めません: ${err.message}</p>`;
    return;
  }
  if (!document.body.contains(card)) return; // ほかの画面に移った
  // 色はノードの一覧の順 (今は無いノードはそのあと)
  const order = c.machines.map((x) => x.name);
  const idx = (n) => (order.includes(n.name) ? order.indexOf(n.name) : order.length + m.nodes.filter((x) => !order.includes(x.name)).indexOf(n));
  const nodes = m.nodes.slice().sort((a, b) => idx(a) - idx(b));
  const allocCPU = c.machines.reduce((a, x) => a + x.cpus, 0);
  const allocMem = c.machines.reduce((a, x) => a + x.memoryMiB, 0);
  card.innerHTML = html`
    <h2>リソースの使用量 ${rangeButtons()}</h2>
    <p class="hint">ノードがホストから使っている CPU とメモリ (ノードの cgroup)。破線は割り当ての合計です。
      VM のメモリは、ゲストが一度使った分をホストに返さないので、ゲストの中で空いても減りません。</p>
    <div class="chart-pair">
      <div><h3>CPU (コア)</h3><div class="chart-box" id="cu-cpu"></div></div>
      <div><h3>メモリ</h3><div class="chart-box" id="cu-mem"></div></div>
    </div>
    ${nodes.length ? html`<div class="table-wrap"><table>
      <thead><tr><th>ノード</th><th>役割</th><th class="num">vCPU</th><th class="num">CPU 今 (コア)</th><th class="num">CPU 最大</th>
        <th class="num">メモリ (割り当て)</th><th class="num">メモリ 今</th><th class="num">メモリ 最大</th></tr></thead>
      <tbody>${nodes.map((n) => {
        const cs = stats(new Map(n.points.map((p) => [p.t, p.cpu])), m.to, m.step);
        const ms = stats(new Map(n.points.map((p) => [p.t, p.mem])), m.to, m.step);
        return html`<tr><td><i class="sw ${slotClass(idx(n))}"></i>${n.name}${order.includes(n.name) ? "" : html` <span class="hint">(削除済み)</span>`}</td><td>${n.role}</td>
          <td class="num">${n.cpus}</td><td class="num">${fmtCores(n.current ? n.current.cpu : null)}</td><td class="num">${fmtCores(cs.max)}</td>
          <td class="num">${fmtGiB(n.memoryMiB)}</td><td class="num">${fmtGiB(n.current ? n.current.mem : null)}</td><td class="num">${fmtGiB(ms.max)}</td></tr>`;
      })}</tbody></table></div>` : ""}`;
  const range = { from: m.from, to: m.to, step: m.step };
  const layers = (pick) => foldLayers(nodes.map((n) => ({ label: n.name, cls: slotClass(idx(n)), values: new Map(n.points.map((p) => [p.t, pick(p)])) })));
  const empty = c.desiredState === "running" ? "まだデータがありません (10 秒ごとに読みます)" : "この期間は動いていません";
  renderChart(document.getElementById("cu-cpu"), { ...range, empty, fmt: (v) => fmtCores(v), axisFmt: axisNumber, layers: layers((p) => p.cpu),
    cap: { label: `割り当て ${allocCPU} vCPU`, value: allocCPU } });
  renderChart(document.getElementById("cu-mem"), { ...range, empty, fmt: (v) => `${v.toFixed(1)} GiB`, axisFmt: (v) => `${axisNumber(v)} GiB`, layers: layers((p) => p.mem / 1024),
    cap: { label: `割り当て ${gib(allocMem)} GiB`, value: allocMem / 1024 } });
  bindRangeButtons(card, () => loadClusterUsage(c));
  clusterUsageTimer = setTimeout(() => loadClusterUsage(c), usageRefreshMs());
}

// ---------- 練習問題 (CKA / CKAD / CKS) ----------

const PRACTICE_CLUSTER_KEY = "niwakube.practice.cluster";
const storageGet = (k) => { try { return localStorage.getItem(k); } catch { return null; } };
const storageSet = (k, v) => { try { localStorage.setItem(k, v); } catch { /* 保存できなくても動く */ } };

// viewPractice は練習問題の一覧。
async function viewPractice() {
  setNav("practice");
  const problems = await api("GET", "/api/practice/problems");
  const exams = [...new Set(problems.map((p) => p.exam))];
  app.innerHTML = html`
    <h1>練習問題 (CKA / CKAD / CKS / トラブルシューティング)</h1>
    <div class="card">
      <p>本物のクラスタで CKA / CKAD / CKS の練習ができます。問題を開くと、左に問題文、右にクラスタのターミナルが出ます。
        「出題する」で問題の Namespace を作り直し、ターミナルの kubectl で解いたら「採点」を押します。</p>
      <p>トラブルシューティングの課題では、niwakube がクラスタをわざと壊します (コンテナランタイムを止める、ディスクを埋める、
        ノードの通信を切る、コントロールプレーンや CoreDNS の設定を壊す、など)。原因を探して直し、「採点」で確かめます。
        壊したものは、ほかの問題を出すときに元に戻ります。</p>
      <p>CKS の問題では、NetworkPolicy、Pod Security Admission、監査ログ、Secret の暗号化、AppArmor、gVisor、kubelet の設定など、
        クラスタとノードの守りを固めます。kube-apiserver の設定を書き換える問題もあるので、練習用のクラスタで解いてください。</p>
      <p class="hint">問題は公開されている出題範囲に沿ったオリジナルで、本物の試験問題ではありません。
        練習用のクラスタを 1 つ作っておくと、ほかのクラスタを壊す心配がありません (試験と同じ kubeadm、ワーカー 1 台以上がおすすめ)。
        「ノードに SSH」の問題 (CKA) は、ターミナルから ssh cp / ssh worker でノードに入って解きます。
        この機能より前に作ったクラスタにはノードの鍵が無いので、新しく作ったクラスタを使ってください。</p>
    </div>
    ${exams.map((exam) => html`<div class="card">
      <h2>${exam}</h2>
      <div class="table-wrap"><table>
        <thead><tr><th>問題</th><th>分野</th><th>使えるクラスタ</th><th class="num">配点</th></tr></thead>
        <tbody>${problems.filter((p) => p.exam === exam).map((p) => html`<tr>
          <td><a href="#/practice/${encodeURIComponent(p.id)}">${p.title}</a></td><td>${p.domain}</td>
          <td>${p.requires ? html`<span class="tag">${p.requires}</span>` : html`<span class="hint">どれでも</span>`}${p.nodes ? html`<span class="tag">ノードに SSH</span>` : ""}</td>
          <td class="num">${p.weight}</td></tr>`)}</tbody>
      </table></div>
    </div>`)}`;
}

function practiceResult(r) {
  const all = r.passed === r.total;
  return html`<div class="practice-result ${all ? "all" : ""}">
    <p><strong>${r.score} / ${r.weight} 点</strong> <span class="hint">(${r.passed} / ${r.total} 項目)</span>${all ? html` <span class="badge ok">正解</span>` : ""}</p>
    <ul class="checks">${r.checks.map((c) => html`<li class="${c.passed ? "pass" : "fail"}">
      <span class="mark">${c.passed ? "✓" : "✗"}</span> ${c.description}${c.message ? html` <span class="hint">(${c.message})</span>` : ""}</li>`)}</ul>
  </div>`;
}

// viewProblem は 1 問の画面。試験と同じく、左に問題文、右にターミナルを置く。
async function viewProblem(id) {
  setNav("practice");
  const [p, clusters] = await Promise.all([api("GET", `/api/practice/problems/${encodeURIComponent(id)}`), api("GET", "/api/clusters")]);
  const ready = clusters.filter((c) => c.status.phase === "ready" && (!p.requires || c.distro === p.requires)).map((c) => c.name);
  const saved = storageGet(PRACTICE_CLUSTER_KEY);
  let chosen = ready.includes(saved) ? saved : ready[0];
  app.innerHTML = html`
    <h1><a href="#/practice">練習問題</a> / ${p.title} <span class="badge info">${p.exam}</span></h1>
    <div class="practice-grid">
      <div>
        <div class="card">
          <p class="hint">${p.domain} · 配点 ${p.weight}</p>
          <div class="task">${p.task}</div>
        </div>
        <div class="card">
          ${ready.length ? html`<div class="inline">
            <label class="inline">クラスタ <select id="pr-cluster">${ready.map((n) => html`<option ${n === chosen ? raw("selected") : ""}>${n}</option>`)}</select></label>
            <button class="primary" id="pr-setup">出題する</button>
            <button id="pr-check">採点</button>
          </div>
          <p class="hint">${(p.namespaces || []).length ? `「出題する」は Namespace ${p.namespaces.join(", ")} を消して作り直します。` : "「出題する」で出題直後の状態にします。"}
            やり直すときももう一度押します。${p.resetSnapshot ? "この問題は最初の出題でクラスタのスナップショットを取り (数分かかります)、2 回目からはそれに戻します。" : ""}</p>
          <div id="pr-avail"></div>`
          : html`<p>${p.requires ? `${p.requires} の` : ""}Ready のクラスタがありません。<a href="#/clusters/new">練習用のクラスタを作って</a>から開いてください。</p>`}
          <div id="pr-result"></div>
        </div>
        ${p.hint ? html`<details class="card"><summary>ヒント</summary><div class="task">${p.hint}</div></details>` : ""}
        ${p.solution ? html`<details class="card"><summary>解説と解き方の例</summary><div class="task">${p.solution}</div>
          ${ready.length ? html`<div class="actions spaced-top"><button id="pr-solve">模範解答をクラスタに当てる</button></div>
          <p class="hint">解き方の例と同じ状態をクラスタに作ります。当てたあとに「採点」で満点になることを確かめられます。</p>` : ""}</details>` : ""}
      </div>
      <div>
        <div class="inline spaced-bottom"><strong>ターミナル</strong> <span class="badge" id="term-status">未接続</span> <button id="term-reconnect" hidden>再接続</button></div>
        <div class="term-wrap" id="term"></div>
      </div>
    </div>`;
  if (!ready.length) return;

  app.classList.add("wide"); // 問題文とターミナルを並べるので広く使う
  await loadXterm();
  let closeTerm = null;
  const open = () => {
    if (closeTerm) closeTerm();
    document.getElementById("term").replaceChildren();
    closeTerm = mountTerminal(document.getElementById("term"), chosen, document.getElementById("term-status"), document.getElementById("term-reconnect"));
  };
  open();
  teardown = () => { if (closeTerm) closeTerm(); app.classList.remove("wide"); };

  const result = document.getElementById("pr-result");
  document.getElementById("pr-cluster").addEventListener("change", (e) => {
    chosen = e.target.value;
    storageSet(PRACTICE_CLUSTER_KEY, chosen);
    result.replaceChildren();
    open();
  });
  const run = async (btn, busy, fn) => {
    const label = btn.textContent;
    btn.disabled = true;
    btn.textContent = busy;
    try { await fn(); } catch (err) { toast(err.message, true); } finally { btn.disabled = false; btn.textContent = label; }
  };
  // 選んだクラスタでこの問題を出せるか (ディストリ、ノードの鍵、バージョン)
  const avail = document.getElementById("pr-avail");
  const checkAvail = async () => {
    avail.replaceChildren();
    let ok = true;
    try {
      const list = await api("GET", `/api/practice/problems?cluster=${encodeURIComponent(chosen)}`);
      const me = list.find((x) => x.id === p.id);
      if (me && me.available === false) {
        ok = false;
        avail.innerHTML = html`<p class="badge warn">このクラスタでは出せません</p> <span class="hint">${me.reason}</span>`;
      }
    } catch { /* 確かめられなければ出題のときにエラーが出る */ }
    ["pr-setup", "pr-check", "pr-solve"].forEach((bid) => { const b = document.getElementById(bid); if (b) b.disabled = !ok; });
  };
  checkAvail();
  document.getElementById("pr-cluster").addEventListener("change", checkAvail);
  const setupBtn = document.getElementById("pr-setup");
  setupBtn.addEventListener("click", () => run(setupBtn, "出題中…", async () => {
    await api("POST", `/api/practice/problems/${encodeURIComponent(p.id)}/setup`, { cluster: chosen });
    result.replaceChildren();
    toast(`${chosen} に出題しました。右のターミナルで解いてください`);
  }));
  const solveBtn = document.getElementById("pr-solve");
  if (solveBtn) solveBtn.addEventListener("click", () => {
    if (!confirm(`模範解答を ${chosen} に当てます。自分の解答は上書きされます。よろしいですか?`)) return;
    run(solveBtn, "当てています…", async () => {
      await api("POST", `/api/practice/problems/${encodeURIComponent(p.id)}/solve`, { cluster: chosen });
      result.replaceChildren();
      toast("模範解答を当てました。少し待ってから「採点」を押してください");
    });
  });
  const checkBtn = document.getElementById("pr-check");
  checkBtn.addEventListener("click", () => run(checkBtn, "採点中…", async () => {
    const r = await api("POST", `/api/practice/problems/${encodeURIComponent(p.id)}/check`, { cluster: chosen });
    result.innerHTML = practiceResult(r);
  }));
}

// ---------- CloudNative Days のハンズオン (資料とターミナルを並べる) ----------

const HANDSON_KEY = "niwakube.handson.doc"; // クラスタごとに、最後に開いた資料

const ALERTS = { NOTE: "Note", TIP: "Tip", IMPORTANT: "Important", WARNING: "Warning", CAUTION: "Caution" };

// decorateDoc は資料の HTML に、ターミナルに貼るボタンと GitHub の注記 ([!NOTE] など) の見た目を足す。
function decorateDoc(el, paste) {
  el.querySelectorAll("pre > code").forEach((code) => {
    const lang = (code.className.match(/language-(\S+)/) || [])[1] || "";
    if (lang && !["bash", "sh", "shell", "console", "zsh"].includes(lang)) return; // yaml や出力の例には付けない
    const text = code.textContent.replace(/\n+$/, "");
    const bar = document.createElement("div");
    bar.className = "code-actions";
    const pasteBtn = document.createElement("button");
    pasteBtn.type = "button";
    pasteBtn.textContent = "ターミナルに貼る";
    pasteBtn.title = "右のターミナルに貼ります (Enter で実行)";
    pasteBtn.addEventListener("click", () => paste(text));
    const copyBtn = document.createElement("button");
    copyBtn.type = "button";
    copyBtn.textContent = "コピー";
    copyBtn.addEventListener("click", async () => {
      try { await navigator.clipboard.writeText(text); toast("コピーしました"); } catch { toast("コピーできませんでした", true); }
    });
    bar.append(pasteBtn, copyBtn);
    code.parentElement.before(bar);
  });
  el.querySelectorAll("blockquote").forEach((q) => {
    const p = q.querySelector("p");
    const m = p && p.firstChild && p.firstChild.nodeType === Node.TEXT_NODE && p.firstChild.textContent.match(/^\s*\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*/);
    if (!m) return;
    p.firstChild.textContent = p.firstChild.textContent.slice(m[0].length);
    q.classList.add("alert", `alert-${m[1].toLowerCase()}`);
    const title = document.createElement("p");
    title.className = "alert-title";
    title.textContent = ALERTS[m[1]];
    q.prepend(title);
  });
}

// viewHandsonHome は上のメニューの「ハンズオン」。ハンズオン用のクラスタと進み具合、章の一覧を出す。
// クラスタがまだ無ければ、その場で作れるようにする (ポートの転送があるので、ハンズオン用のクラスタは 1 つまで)。
async function viewHandsonHome() {
  setNav("handson");
  const [clusters, chapters] = await Promise.all([api("GET", "/api/clusters"), api("GET", "/api/handson/chapters")]);
  const c = clusters.find((x) => x.profile === "cnd-handson");
  const ambient = clusters.find((x) => x.profile === "cnd-handson-ambient");
  const intro = html`<p><a href="https://github.com/cloudnativedaysjp/cnd-handson" target="_blank" rel="noopener">cloudnativedaysjp/cnd-handson</a>
    (CloudNative Days Winter 2026 実行委員会『一日で学ぶクラウドネイティブ技術実践ハンズオン』) を、niwakube のクラスタで進めます。
    資料が kind で用意する環境 (Kubernetes v1.36、Cilium、Envoy Gateway) は niwakube が作るので、chapter_cluster-create の「アプリケーションのデプロイ」から始められます。
    章ごとの読み替えは <a href="https://github.com/sat0ken/niwakube/blob/main/docs/cnd-handson.md" target="_blank" rel="noopener">docs/cnd-handson.md</a> にあります。</p>`;
  if (!c) {
    current.live = false; // 作成のフォームは自動更新で書き換えない (選んだサイズが戻らないように)
    app.innerHTML = html`
      <h1>CloudNative Days のハンズオン</h1>
      <div class="card">${intro}</div>
      ${o11yIntro()}
      <form class="card" id="ho-create" autocomplete="off">
        <h2>ハンズオン用のクラスタを作る</h2>
        <div class="row"><label for="ho-name">名前</label>
          <div><input id="ho-name" name="name" required pattern="[a-z0-9]([a-z0-9\\-]{0,18}[a-z0-9])?" value="cnd" maxlength="20"></div></div>
        <div class="row"><label>ワーカー 1 台</label>${presetPicker("worker", "large")}</div>
        <div class="row"><span></span><div class="hint">kubeadm (v1.36)、CP 1 台 + ワーカー 2 台、Cilium + Hubble、Envoy Gateway で作り、ホストの 80・8080・8443・18080・18443 番をクラスタにつなぎます。
          Prometheus・Loki・KubeVirt の章まで進めるなら、ワーカーは large がおすすめです。</div></div>
        <div class="row"><span></span><div class="actions"><button class="primary" type="submit" id="ho-submit">作成する</button></div></div>
      </form>`;
    const form = document.getElementById("ho-create");
    let size = "large";
    form.querySelectorAll(".presets").forEach((p) => p.addEventListener("click", (e) => {
      const b = e.target.closest(".preset");
      if (!b) return;
      size = b.dataset.size;
      p.querySelectorAll(".preset").forEach((x) => x.classList.toggle("selected", x === b));
    }));
    form.addEventListener("submit", async (e) => {
      e.preventDefault();
      const btn = document.getElementById("ho-submit");
      btn.disabled = true;
      btn.textContent = "作成中…";
      const s = SIZES[size];
      try {
        const created = await api("POST", "/api/clusters", { name: form.name.value.trim(), profile: "cnd-handson",
          worker: { cpus: s.cpus, memoryMiB: s.memoryMiB, diskGiB: s.diskGiB } });
        toast(`クラスタ ${created.name} を作りました。準備ができるまで数分かかります`);
        render();
      } catch (err) { toast(err.message, true); btn.disabled = false; btn.textContent = "作成する"; }
    });
    return;
  }
  const enc = encodeURIComponent(c.name);
  const progress = await api("GET", `/api/clusters/${enc}/handson/progress`).catch(() => null);
  const done = progress ? progress.done : {};
  const n = Object.keys(done).length;
  const ready = c.status.phase === "ready";
  app.innerHTML = html`
    <h1>CloudNative Days のハンズオン</h1>
    <div class="card">
      ${intro}
      <div class="actions spaced-top">
        <a class="button primary" href="#/clusters/${enc}/handson">資料とターミナルを並べて開く</a>
        <a class="button" href="#/clusters/${enc}">クラスタ ${c.name} の画面 (PC の hosts の設定など)</a>
        ${ambient ? html`<a class="button" href="#/clusters/${encodeURIComponent(ambient.name)}">Istio ambient の章のクラスタ (${ambient.name})</a>` : ""}
      </div>
      <p class="spaced-top">クラスタ <b>${c.name}</b> ${phaseBadge(c.status.phase)}
        <span class="hint">${c.status.readyNodes} / ${c.status.nodes} ノード Ready${ready ? "" : " · 準備ができるまで数分かかります"}</span></p>
      ${progress ? html`<p>進み具合: <b>${n} / ${progress.total}</b> 章</p><div class="meter"><span data-pct="${pct(n, progress.total)}"></span></div>` : ""}
    </div>
    <div class="card">
      <h2>章</h2>
      <div class="table-wrap"><table>
        <thead><tr><th>#</th><th>章</th><th>読み替え</th><th>終えた日</th></tr></thead>
        <tbody>${chapters.map((ch, i) => html`<tr>
          <td>${i}</td>
          <td><a href="#/clusters/${enc}/handson/${encodeURIComponent(ch.id)}">${done[ch.id] ? "✓ " : ""}${ch.title}</a></td>
          <td>${ch.notes && ch.notes.length ? html`<span class="tag">${ch.notes.length} 件</span>` : html`<span class="hint">そのまま</span>`}</td>
          <td>${done[ch.id] ? new Date(done[ch.id]).toLocaleDateString() : ""}</td></tr>`)}</tbody>
      </table></div>
    </div>
    ${o11yIntro()}`;
}

// viewHandson は、左にハンズオンの資料 (GitHub の README)、右にクラスタのターミナルを並べる。
async function viewHandson(name, chapterId, file) {
  setNav("handson");
  const enc = encodeURIComponent(name);
  const [chapters, progress] = await Promise.all([
    api("GET", "/api/handson/chapters"),
    api("GET", `/api/clusters/${enc}/handson/progress`).catch(() => null), // 覚えられなければ出さない
  ]);
  if (!chapterId) {
    const saved = (storageGet(`${HANDSON_KEY}.${name}`) || "").split("/");
    if (chapters.some((c) => c.id === saved[0])) [chapterId, file] = saved;
  }
  if (!chapters.some((c) => c.id === chapterId)) chapterId = chapters[0].id;
  app.innerHTML = html`
    <h1><a href="#/clusters/${enc}">${name}</a> / CloudNative Days のハンズオン</h1>
    <div class="practice-grid handson-grid">
      <div>
        <div class="card">
          <div class="inline">
            <label class="inline">章 <select id="ho-chapter">${chapters.map((c, i) => html`<option value="${c.id}" ${c.id === chapterId ? raw("selected") : ""}>${i}. ${c.title}</option>`)}</select></label>
            <span id="ho-docs" class="inline"></span>
            <a class="button" id="ho-source" target="_blank" rel="noopener">GitHub で開く</a>
          </div>
          ${progress ? html`<div class="inline spaced-top"><button type="button" id="ho-done"></button>
            <span class="hint" id="ho-count"></span></div>` : ""}
          <p class="hint">資料は <a href="https://github.com/cloudnativedaysjp/cnd-handson" target="_blank" rel="noopener">cloudnativedaysjp/cnd-handson</a> から取っています。
            コマンドの「ターミナルに貼る」で右に貼り、Enter で実行します。</p>
        </div>
        <div id="ho-notes"></div>
        <div class="card md" id="ho-doc"><p class="hint">読み込み中…</p></div>
        ${progress ? html`<div class="card"><div class="actions"><button type="button" class="primary" id="ho-next">この章を終えて次の章へ</button></div></div>` : ""}
      </div>
      <div>
        <div class="inline spaced-bottom"><strong>ターミナル</strong> <span class="badge" id="term-status">未接続</span> <button id="term-reconnect" hidden>再接続</button>
          <button type="button" id="term-reopen" title="kubeconfig を読み直します (Istio ambient の章のクラスタを作ったあとなど)">開き直す</button></div>
        <div class="term-wrap" id="term"></div>
      </div>
    </div>`;

  app.classList.add("wide");
  await loadXterm();
  let closeTerm = null;
  const openTerm = () => {
    if (closeTerm) closeTerm();
    document.getElementById("term").replaceChildren();
    closeTerm = mountTerminal(document.getElementById("term"), name, document.getElementById("term-status"), document.getElementById("term-reconnect"));
  };
  openTerm();
  document.getElementById("term-reopen").addEventListener("click", openTerm);
  const paste = (text) => closeTerm.paste(text);
  teardown = () => { closeTerm(); app.classList.remove("wide"); };

  // 進み具合 (終えた章)。章のメニューに ✓ を付け、「この章を終えた」で切り替える
  const done = progress ? progress.done : {};
  let currentId = chapterId;
  const showProgress = () => {
    const sel = document.getElementById("ho-chapter");
    chapters.forEach((c, i) => { sel.options[i].textContent = `${i}. ${done[c.id] ? "✓ " : ""}${c.title}`; });
    if (!progress) return;
    const n = Object.keys(done).length;
    document.getElementById("ho-count").textContent = `進み具合 ${n} / ${progress.total} 章`;
    const b = document.getElementById("ho-done");
    b.textContent = done[currentId] ? "✓ 終えた章 (取り消す)" : "この章を終えた";
    b.classList.toggle("primary", !done[currentId]);
  };
  const markDone = async (id, value) => {
    const r = await api("PUT", `/api/clusters/${enc}/handson/progress/${encodeURIComponent(id)}`, { done: value });
    Object.keys(done).forEach((k) => delete done[k]);
    Object.assign(done, r.done);
    showProgress();
  };

  const docEl = document.getElementById("ho-doc");
  // 章を変えてもターミナルはつないだまま (hashchange を起こさないように replaceState で URL だけ変える)
  const load = async (id, f, anchor) => {
    const c = chapters.find((x) => x.id === id);
    currentId = id;
    showProgress();
    f = f && c.docs.some((d) => d.file === f) ? f : c.docs[0].file;
    document.getElementById("ho-chapter").value = id;
    history.replaceState(null, "", `#/clusters/${enc}/handson/${encodeURIComponent(id)}/${encodeURIComponent(f)}`);
    storageSet(`${HANDSON_KEY}.${name}`, `${id}/${f}`);
    document.getElementById("ho-docs").innerHTML = c.docs.length > 1
      ? c.docs.map((d) => html`<button type="button" class="${d.file === f ? "primary" : ""}" data-doc="${d.file}">${d.title}</button>`).join("")
      : "";
    document.getElementById("ho-notes").innerHTML = c.notes && c.notes.length
      ? html`<div class="card notes"><h2>niwakube での読み替え</h2><ul>${c.notes.map((n) => html`<li>${n}</li>`)}</ul>
        <p class="hint">ほかの章も含めた一覧は <a href="https://github.com/sat0ken/niwakube/blob/main/docs/cnd-handson.md" target="_blank" rel="noopener">docs/cnd-handson.md</a></p></div>`
      : "";
    docEl.innerHTML = html`<p class="hint">読み込み中…</p>`;
    try {
      const page = await api("GET", `/api/handson/chapters/${encodeURIComponent(id)}?doc=${encodeURIComponent(f)}`);
      document.getElementById("ho-source").href = page.source;
      docEl.innerHTML = page.html; // サーバーで決まったタグと属性だけにしてある
      decorateDoc(docEl, paste);
      const target = anchor && document.getElementById(anchor);
      if (target) target.scrollIntoView(); else window.scrollTo(0, 0);
    } catch (err) {
      docEl.innerHTML = html`<p class="error">資料を読み込めませんでした: ${err.message}</p>
        <p class="hint">ミニPC から GitHub (raw.githubusercontent.com) に届くか確かめてください。</p>`;
    }
  };
  document.getElementById("ho-chapter").addEventListener("change", (e) => load(e.target.value));
  if (progress) {
    document.getElementById("ho-done").addEventListener("click", () => markDone(currentId, !done[currentId]).catch((err) => toast(err.message, true)));
    document.getElementById("ho-next").addEventListener("click", async () => {
      try {
        await markDone(currentId, true);
        const i = chapters.findIndex((c) => c.id === currentId);
        if (i + 1 < chapters.length) load(chapters[i + 1].id);
        else toast("最後の章まで終えました。おつかれさまでした");
      } catch (err) { toast(err.message, true); }
    });
  }
  document.getElementById("ho-docs").addEventListener("click", (e) => {
    const b = e.target.closest("[data-doc]");
    if (b) load(document.getElementById("ho-chapter").value, b.dataset.doc);
  });
  // 資料の中のリンク: ほかの章の資料はこの画面で開き、見出しへのリンクはスクロールする
  docEl.addEventListener("click", (e) => {
    const a = e.target.closest("a[href^='#']");
    if (!a) return;
    const href = a.getAttribute("href");
    e.preventDefault();
    if (href.startsWith("#doc:")) {
      const [id, f] = href.slice(5).split("/");
      load(id, f);
    } else if (href.startsWith("#md-")) {
      const target = document.getElementById(href.slice(1));
      if (target) target.scrollIntoView({ behavior: "smooth" });
    }
  });
  await load(chapterId, file);
}

// ---------- ルーター ----------

// 表示中の画面の後片付け (ターミナルの WebSocket を閉じるなど)
let teardown = null;

function route() {
  const parts = location.hash.replace(/^#\/?/, "").split("/").map(decodeURIComponent);
  if (parts[0] === "clusters" && parts[1] === "new") return { view: viewNewCluster, live: false };
  if (parts[0] === "clusters" && parts[1] && parts[2] === "terminal") return { view: () => viewTerminal(parts[1]), live: false };
  if (parts[0] === "clusters" && parts[1] && parts[2] === "handson") return { view: () => viewHandson(parts[1], parts[3], parts[4]), live: false };
  if (parts[0] === "clusters" && parts[1]) return { view: () => viewCluster(parts[1]), live: true, serial: true };
  if (parts[0] === "practice" && parts[1]) return { view: () => viewProblem(parts[1]), live: false };
  if (parts[0] === "practice") return { view: viewPractice, live: false };
  if (parts[0] === "handson") return { view: viewHandsonHome, live: true };
  if (parts[0] === "o11y") return { view: () => viewO11y(parts[1], parts[2]), live: false };
  if (parts[0] === "kthw" && parts[1] === "docs") return { view: () => viewKTHWDocs(parts[2]), live: false };
  if (parts[0] === "kthw") return { view: viewKTHW, live: true };
  if (parts[0] === "vms" && parts[1]) return { view: () => viewVM(parts[1]), live: true, serial: true };
  if (parts[0] === "vms") return { view: viewVMs, live: true };
  if (parts[0] === "resources") return { view: viewResources, live: false };
  return { view: viewHome, live: true };
}

let current = route();

async function render() {
  try {
    await current.view();
    // CSP で style 属性は使えないので、メーターの幅はここで設定する
    app.querySelectorAll("[data-pct]").forEach((el) => { el.style.width = `${el.dataset.pct}%`; });
  } catch (err) {
    if (loginShown) return; // ログインの画面に切り替えた
    app.innerHTML = html`<div class="card error">読み込めませんでした: ${err.message}</div>`;
  }
}

window.addEventListener("hashchange", () => {
  if (teardown) { teardown(); teardown = null; }
  clusterOpActive = false;
  current = route();
  window.scrollTo(0, 0);
  render();
});

setInterval(() => {
  if (document.hidden || !current.live) return;
  if (current.serial) {
    // 詳細画面は、表の更新でスクロール位置が飛ばないようにシリアルログだけを更新する。
    // ただしクラスタの操作 (サイズの変更) が進んでいる間は、進み具合が見えるよう画面全体を更新する
    if (clusterOpActive && !isEditing()) { render(); return; }
    if (serialState.auto) loadSerial(serialState.machine);
    return;
  }
  if (!isEditing()) render();
}, REFRESH_MS);

// ---------- ログイン (Google / GitHub。niwakubed に設定があるときだけ) ----------

let loginShown = false;

// showLogin は、ログインのボタンを並べた画面を出す (API が 401 を返したとき)。
async function showLogin() {
  if (loginShown) return;
  loginShown = true;
  if (teardown) { teardown(); teardown = null; }
  current = { view: showLogin, live: false };
  document.querySelector(".topbar nav").hidden = true;
  let providers = [];
  try { providers = await (await fetch("/auth/providers")).json(); } catch { /* 下で案内する */ }
  const next = location.pathname + location.hash;
  app.innerHTML = html`
    <div class="card login">
      <img class="login-icon" src="/ui/icon.png" alt="">
      <h1>niwakube にログイン</h1>
      ${providers.length
        ? html`<p class="hint">許可されたアカウントでログインしてください。</p>
          <div class="login-buttons">${providers.map((p) => html`<a class="button primary" href="/auth/login/${encodeURIComponent(p.name)}?next=${encodeURIComponent(next)}">${p.label}</a>`)}</div>`
        : html`<p>この niwakubed は API トークンでだけ使えます (ログインのプロバイダーが設定されていません)。</p>`}
    </div>`;
}

// loadUser は、ログインしている人を上のバーに出す。ログインを使っていなければ (/auth/me が無い) 何も出さない。
async function loadUser() {
  const res = await fetch("/auth/me").catch(() => null);
  if (!res || res.status === 404) return true; // ログインなし
  if (res.status === 401) { showLogin(); return false; }
  const me = await res.json();
  document.getElementById("user-name").textContent = me.name;
  document.getElementById("user").hidden = false;
  document.getElementById("logout").addEventListener("click", async () => {
    await fetch("/auth/logout", { method: "POST" });
    location.reload();
  });
  return true;
}

loadUser().then((ok) => {
  if (!ok) return;
  api("GET", "/api/host").then((h) => { document.getElementById("host-name").textContent = `${h.hostname} · ${h.version}`; }).catch(() => {});
  api("GET", "/api/update").then(showUpdateBadge).catch(() => {});
  render();
});
