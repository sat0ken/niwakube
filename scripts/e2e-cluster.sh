#!/usr/bin/env bash
# shellcheck disable=SC2016  # ssh_vm に渡すコマンドは VM 側で展開させるため
# niwakubed でクラスタを作る E2E テスト。実際に VM を作って Kubernetes を構築し、Pod を動かす。
#
#   make build && sudo ./scripts/e2e-cluster.sh bin/niwakubed
#
# 前提: scripts/host-setup.sh を実行済みであること。
# 環境変数: DISTRO (既定 k3s), CNI (cilium), RUNTIME (既定のランタイム、runc), RUNTIMES (追加で入れるもの、空白区切り),
#           LIFECYCLE (1 でサイズ・台数の変更とスナップショットも), ADDONS (アドオンのカタログから入れるもの), NAME (e2ek), CLUSTER_TIMEOUT (900), LISTEN (127.0.0.1:18081)
set -euo pipefail

BIN=${1:?usage: $0 path/to/niwakubed}
DISTRO=${DISTRO:-k3s}
CNI=${CNI:-cilium}
# cloud-hypervisor (VM) か nspawn (systemd-nspawn のコンテナ。CNI は flannel)
BACKEND=${BACKEND:-cloud-hypervisor}
RUNTIME=${RUNTIME:-runc}
RUNTIMES=${RUNTIMES:-}
# LIFECYCLE=1 なら、ワーカーのサイズの変更・台数の変更・スナップショットも試す (時間がかかるので CI では 1 ジョブだけ)
LIFECYCLE=${LIFECYCLE:-}
# ADDONS はアドオンのカタログから入れて確かめるもの (空白区切り。最後のものは外すことも確かめる)
ADDONS=${ADDONS:-}
# PROFILE=cnd-handson なら、CloudNative Days のハンズオン用のクラスタ (Envoy Gateway・Cilium Ingress・ポートの転送) を試す
PROFILE=${PROFILE:-}
NAME=${NAME:-e2ek}
CLUSTER_TIMEOUT=${CLUSTER_TIMEOUT:-900}
LISTEN=${LISTEN:-127.0.0.1:18081}
NIWAKUBE_DIR=${NIWAKUBE_DIR:-/var/lib/niwakube}
LOG_DIR=${LOG_DIR:-$PWD/e2e-logs}
API=http://$LISTEN/api
SSH_KEY=$NIWAKUBE_DIR/ssh/id_ed25519
KUBECONFIG_FILE=$LOG_DIR/$NAME.kubeconfig
TEST_IMAGE=registry.k8s.io/e2e-test-images/agnhost:2.39
BUSYBOX_IMAGE=registry.k8s.io/e2e-test-images/busybox:1.36.1-1

log() { printf '\e[1;34m==>\e[0m %s\n' "$*"; }
die() { printf '\e[1;31mxx\e[0m %s\n' "$*" >&2; exit 1; }

[[ $EUID -eq 0 ]] || die "root で実行してください"
[[ -x $BIN ]] || die "$BIN がありません (make build)"
mkdir -p "$LOG_DIR"

ssh_to() {
  local ip=$1
  shift
  ssh -i "$SSH_KEY" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
      -o LogLevel=ERROR -o ConnectTimeout=5 "ubuntu@$ip" "$@"
}

"$BIN" --listen "$LISTEN" --data-dir "$NIWAKUBE_DIR" --backend "$BACKEND" >"$LOG_DIR/niwakubed-cluster.log" 2>&1 &
DAEMON_PID=$!

cleanup() {
  local rc=$?
  if [[ $rc -ne 0 ]]; then
    log "失敗したのでログを集めます ($LOG_DIR)"
    curl -s "$API/clusters/$NAME" >"$LOG_DIR/cluster.json" 2>/dev/null || true
    for m in $(jq -r '.machines[]? | "\(.name)=\(.ip)"' "$LOG_DIR/cluster.json" 2>/dev/null); do
      local name=${m%=*} ip=${m#*=}
      curl -s "$API/vms/$name/serial?bytes=2097152" >"$LOG_DIR/$name-serial.log" || true
      ssh_to "$ip" 'sudo cat /var/log/cloud-init-output.log; sudo journalctl --no-pager -u "k3s*" -u kubelet -u containerd | tail -300; sudo kubectl --kubeconfig /etc/rancher/k3s/k3s.yaml get pods -A -o wide 2>/dev/null || sudo kubectl --kubeconfig /etc/kubernetes/admin.conf get pods -A -o wide 2>/dev/null' \
        >"$LOG_DIR/$name-guest.log" 2>&1 || true
    done
    # Artifacts を取れない環境でも原因が分かるように、要点をジョブのログにも出す
    for f in "$LOG_DIR"/*-serial.log "$LOG_DIR"/*-guest.log; do
      [[ -s $f ]] || continue
      echo "----- tail $f"
      tail -n 80 "$f"
    done
    for f in "$LOG_DIR"/*-guest.log; do
      [[ -s $f ]] || continue
      echo "----- errors in $f"
      grep -n -i -E 'error|fail|not found|exit [1-9]' "$f" | grep -v -E 'level=info' | tail -n 40 || true
      # set -x のスクリプトが最後に実行したコマンド (メッセージを出さずに失敗したときの手がかり)
      echo "----- last commands in $f"
      grep -a -E '^\+ ' "$f" | tail -n 15 || true
    done
    if [[ -s $KUBECONFIG_FILE ]]; then
      echo "----- pods / events"
      kubectl --kubeconfig "$KUBECONFIG_FILE" get pods -A -o wide 2>&1 | tail -n 40 || true
      kubectl --kubeconfig "$KUBECONFIG_FILE" get events -A --sort-by=.lastTimestamp 2>&1 | tail -n 40 || true
    fi
    echo "----- machine status (niwakubed)"
    jq -c '.machines[]? | {name, ip, status}' "$LOG_DIR/cluster.json" 2>/dev/null || true
    echo "----- vm.info (直接)"
    for sock in /run/niwakube/"$NAME"-*.sock; do
      [[ -S $sock ]] || continue
      printf '%s: ' "$sock"
      curl -s --max-time 5 --unix-socket "$sock" http://localhost/api/v1/vm.info | jq -c '{state}' 2>&1 || echo "(failed)"
    done
    echo "----- systemctl status niwakube-vm-*"
    systemctl status --no-pager -l 'niwakube-vm-*' 2>&1 | tail -n 60 || true
    echo "----- journalctl -u niwakube-vm-*"
    journalctl --no-pager -u 'niwakube-vm-*' 2>&1 | tail -n 80 || true
    echo "----- niwakubed"
    grep -v 'msg=http ' "$LOG_DIR/niwakubed-cluster.log" | tail -n 40 || true
  fi
  if [[ ${KEEP:-} != 1 ]]; then
    curl -s -o /dev/null -X DELETE "$API/clusters/$NAME" || true
  fi
  kill "$DAEMON_PID" 2>/dev/null || true
  wait "$DAEMON_PID" 2>/dev/null || true
  exit "$rc"
}
trap cleanup EXIT

for _ in $(seq 1 50); do
  curl -fs "http://$LISTEN/healthz" >/dev/null && break
  sleep 0.2
done
curl -fs "http://$LISTEN/healthz" >/dev/null || die "niwakubed が起動しませんでした"

if ! command -v kubectl >/dev/null; then
  log "kubectl をダウンロード"
  ver=$(curl -fsSL https://dl.k8s.io/release/stable.txt)
  curl -fsSLo /usr/local/bin/kubectl "https://dl.k8s.io/release/$ver/bin/linux/amd64/kubectl"
  chmod +x /usr/local/bin/kubectl
fi
k() { kubectl --kubeconfig "$KUBECONFIG_FILE" "$@"; }

# --- クラスタを作る ---
# 可観測性のハンズオンは、教材の求めるとおりワーカーを大きくする (kube-prometheus-stack と Loki をワーカー 1 台に載せるため。
# 3 GiB では probe が時間切れになり、Prometheus などが再起動を繰り返した)
w_cpus=2 w_mem=3072
[[ ${O11Y:-} == 1 ]] && w_cpus=3 w_mem=6144
log "$DISTRO クラスタを作成: $NAME (CP 1 + ワーカー 1 ($w_cpus vCPU · $w_mem MiB)、CNI $CNI、ランタイム $RUNTIME${RUNTIMES:+ + $RUNTIMES})"
# shellcheck disable=SC2086  # 空白で分割したい
install_json=$(printf '%s\n' $RUNTIMES | jq -R . | jq -s -c 'map(select(. != ""))')
body=$(cat <<EOF
{"name":"$NAME","distro":"$DISTRO","workers":1,"cni":"$CNI","profile":"$PROFILE","version":"",
 "runtime":{"default":"$RUNTIME","install":$install_json},
 "controlPlane":{"cpus":2,"memoryMiB":3072,"diskGiB":15},
 "worker":{"cpus":$w_cpus,"memoryMiB":$w_mem,"diskGiB":15}}
EOF
)
out=$(curl -s -w '\n%{http_code}' -X POST "$API/clusters" -d "$body")
code=${out##*$'\n'}
[[ $code == 201 ]] || die "HTTP $code: ${out%$'\n'*}"
jq -c '{name, distro, version, cni, hubble, runtime, subnet, endpoint, machines: [.machines[] | {name, ip, role}]}' <<<"${out%$'\n'*}"

log "準備完了を待つ (最大 ${CLUSTER_TIMEOUT}s)"
start=$SECONDS
last=""
degraded_since=""
while :; do
  st=$(curl -s "$API/clusters/$NAME" | jq -r '"\(.status.phase) \(.status.readyNodes)/\(.status.nodes) \(.status.message // "")"')
  if [[ $st != "$last" ]]; then
    printf '    [%4ds] %s\n' $((SECONDS - start)) "$st"
    last=$st
  fi
  [[ $st == ready* ]] && break
  # VM が止まった状態が続いたら、待たずに失敗にする
  if [[ $st == degraded* ]]; then
    degraded_since=${degraded_since:-$SECONDS}
    (( SECONDS - degraded_since < 60 )) || die "VM が止まったままです: $st"
  else
    degraded_since=""
  fi
  if (( SECONDS - start >= CLUSTER_TIMEOUT )); then
    # CP の構築 (kubeadm init・CNI のインストール) の出力。シリアルのログには最後しか残らないので、ここで見る
    cp_ip=$(curl -fs "$API/clusters/$NAME" | jq -r '.machines[] | select(.role == "control-plane") | .ip' | head -n 1)
    echo "----- $cp_ip: /var/log/cloud-init-output.log (最初の cilium install と、エラーらしい行)"
    # ssh はリモートのシェルにつないで渡すので、コマンドは 1 つの文字列にする
    ssh_to "$cp_ip" "sudo grep -m 1 -A 12 -- '^+ cilium install' /var/log/cloud-init-output.log" || true
    ssh_to "$cp_ip" "sudo grep -n -i -E 'error|fail|unable|invalid|denied' /var/log/cloud-init-output.log" 2>/dev/null |
      grep -v -E 'daemonsets.apps "cilium" not found|errors\b' | tail -n 30 || true
    echo "----- $cp_ip: /var/log/cloud-init-output.log (tail)"
    ssh_to "$cp_ip" sudo tail -n 40 /var/log/cloud-init-output.log || true
    die "${CLUSTER_TIMEOUT}s 待っても準備完了になりませんでした"
  fi
  sleep 5
done
log "クラスタの準備完了 ($((SECONDS - start))s)"

# --- kubeconfig で操作する ---
curl -fs "$API/clusters/$NAME/kubeconfig" >"$KUBECONFIG_FILE"
k get nodes -o wide
[[ $(k get nodes --no-headers | wc -l) == 2 ]] || die "ノード数が違います"

# --- Web UI のターミナル (WebSocket → systemd-run の一時ユーザーのサンドボックスのシェル) ---
# 入力はそのまま画面に返る (エコー) ので、確かめる値は計算させて、入力と区別できるようにする
log "Web UI のターミナルで kubectl を使う (root ではなく、データディレクトリは見えない)"
TERMCHECK=$(dirname "$BIN")/termcheck
term_cmd='echo "U=$(id -u)"; ls '"$NIWAKUBE_DIR"' >/dev/null 2>&1 && echo "H=$((1+1))" || echo "H=$((2+2))"; kubectl get nodes -o name | sed "s/^/N:/"; helm version --short | sed "s/^/HELM:/"; exit'
if ! "$TERMCHECK" -url "ws://$LISTEN/api/clusters/$NAME/terminal" -send "$term_cmd" \
  -expect "N:node/" -expect "H=4" -expect "HELM:v" -reject "U=0"$'\r' -timeout 90s >"$LOG_DIR/terminal.log" 2>&1; then
  cat "$LOG_DIR/terminal.log"
  journalctl --no-pager -n 50 -u 'niwakube-term-*' || true
  die "ターミナルで kubectl が使えません"
fi
if [[ $DISTRO != talos ]]; then
  # クラスタの鍵で、ターミナルからノードに ssh できること (CKA の練習問題で使う)
  ssh_cmd='ssh -o ConnectTimeout=10 worker "echo SSH=\$(hostname)"; exit'
  if ! "$TERMCHECK" -url "ws://$LISTEN/api/clusters/$NAME/terminal" -send "$ssh_cmd" \
    -expect "SSH=$NAME-worker-1" -timeout 90s >"$LOG_DIR/terminal-ssh.log" 2>&1; then
    cat "$LOG_DIR/terminal-ssh.log"
    die "ターミナルからノードに ssh できません"
  fi
  echo "    ssh worker: OK"
fi
grep -a 'U=\|H=\|N:node' "$LOG_DIR/terminal.log" | grep -v 'echo' | sed 's/^/    /'

if [[ $CNI == cilium ]]; then
  log "Cilium (kube-proxy の置き換え) と Hubble"
  k -n kube-system rollout status daemonset/cilium --timeout=300s
  kpr=$(k -n kube-system exec ds/cilium -c cilium-agent -- cilium-dbg status | grep -i '^KubeProxyReplacement' || true)
  echo "    $kpr"
  [[ $kpr == *True* ]] || die "Cilium が kube-proxy を置き換えていません"
  if k -n kube-system get daemonset kube-proxy >/dev/null 2>&1; then
    die "kube-proxy が動いています"
  fi
  k -n kube-system rollout status deployment/hubble-relay --timeout=300s
  k -n kube-system rollout status deployment/hubble-ui --timeout=300s
fi

log "Deployment を作る (kubeadm と Talos は CP に taint があるので、Pod はワーカーに載る)"
k create deployment hello --image="$TEST_IMAGE" --replicas=2 --port=8080 -- /agnhost netexec --http-port=8080
k rollout status deployment/hello --timeout=300s

# ノードの containerd は niwakubed のイメージのキャッシュをミラーとして使う (届かなければ元のレジストリから取る)。
# 黙って元のレジストリに逃げていないことを、キャッシュに入ったレイヤーの数で確かめる。
# ノードが Ready になった時点ではまだイメージを取っていないことがある (k3s + flannel) ので、Deployment が動いたあとに見る
cache=$(curl -fs "$API/cache")
echo "    イメージのキャッシュ: $(jq -c '{blobs, manifests, bytes, blobHits, blobMisses, manifestHits, manifestMisses}' <<<"$cache")"
(( $(jq '.blobs' <<<"$cache") > 0 )) || die "ノードがイメージのキャッシュを使っていません"

# --- リソースの使用量: ホストと、クラスタの全ノードの cgroup が読めていること ---
log "リソースの使用量 (ホストの /proc とノードの cgroup)"
metrics=$(curl -fs "$API/metrics?range=1h&cluster=$NAME") || die "使用量の履歴を取れません"
jq -c '{host: .current, nodes: [.nodes[] | {name, cpu: .current.cpu, memMiB: .current.mem, points: (.points | length)}]}' <<<"$metrics"
jq -e '.current.mem > 0' <<<"$metrics" >/dev/null || die "ホストの使用量が読めていません"
nodes_total=$(curl -fs "$API/clusters/$NAME" | jq '.machines | length')
nodes_read=$(jq '[.nodes[] | select(.current != null and .current.mem > 64)] | length' <<<"$metrics")
(( nodes_read == nodes_total )) || die "ノードの使用量が読めていません ($nodes_read / $nodes_total)"
k get pods -o wide

# probe NAME TARGET NODE: NODE 上の Pod から TARGET (host:port) に TCP 接続できるかを確かめる。
# restartPolicy=OnFailure なので、つながるまでコンテナが再起動して再試行する。
probe() {
  local name=$1 target=$2 node=$3
  k run "$name" --image="$TEST_IMAGE" --restart=OnFailure \
    --overrides="{\"spec\":{\"nodeName\":\"$node\"}}" \
    --command -- /agnhost connect --timeout=10s "$target" >/dev/null
  if ! k wait --for=jsonpath='{.status.phase}'=Succeeded "pod/$name" --timeout=180s; then
    k describe "pod/$name" | tail -n 20 || true
    k logs "pod/$name" || true
    die "$node から $target に接続できませんでした"
  fi
  echo "    $node -> $target: OK"
}

log "Service を作り、エンドポイントが揃うのを待つ"
k expose deployment hello --port=8080
for _ in $(seq 1 60); do
  n=$(k get endpointslice -l kubernetes.io/service-name=hello \
        -o jsonpath='{range .items[*].endpoints[?(@.conditions.ready==true)]}{.addresses[0]}{"\n"}{end}' | grep -c . || true)
  [[ $n == 2 ]] && break
  sleep 2
done
[[ $n == 2 ]] || die "Service のエンドポイントが揃いません ($n/2)"

NODES=$(k get nodes -o jsonpath='{.items[*].metadata.name}')
POD_IPS=$(k get pods -l app=hello -o jsonpath='{.items[*].status.podIP}')

log "クラスタ内 DNS + Service 経由で接続する (両方のノードから)"
for node in $NODES; do
  probe "svc-$node" hello.default.svc.cluster.local:8080 "$node"
done

log "各ノードから全 Pod に直接接続する (ノードをまたぐ Pod 間通信)"
i=0
for node in $NODES; do
  for ip in $POD_IPS; do
    probe "pod-$i-$node" "$ip:8080" "$node"
    i=$((i + 1))
  done
done

log "niwakubed が入れるアドオン (LoadBalancer の IP プール、ストレージ) の適用を待つ"
for _ in $(seq 1 90); do
  addons=$(curl -s "$API/clusters/$NAME" | jq -r '.addons // ""')
  [[ $addons == applied ]] && break
  sleep 5
done
[[ $addons == applied ]] || die "アドオンが適用されません: $addons"
curl -s "$API/clusters/$NAME" | jq -c '{storageClasses, loadBalancerPool}'

if [[ $CNI == cilium ]]; then
  log "LoadBalancer (Cilium の LB IPAM + L2 アナウンス)"
  pool=$(curl -s "$API/clusters/$NAME" | jq -r .loadBalancerPool)
  echo "    pool: $pool"
  k expose deployment hello --name hello-lb --type LoadBalancer --port 8080 >/dev/null
  lbip=""
  for _ in $(seq 1 60); do
    lbip=$(k get svc hello-lb -o jsonpath='{.status.loadBalancer.ingress[0].ip}')
    [[ -n $lbip ]] && break
    sleep 3
  done
  [[ -n $lbip ]] || die "LoadBalancer に IP が割り当てられません"
  [[ $lbip == "${pool%.*-*}".1[0-9][0-9] ]] || die "LoadBalancer の IP $lbip がプール $pool の外です"
  echo "    hello-lb: $lbip"

  # ホストは VM と同じ L2 (nkbr0) にいるので、L2 アナウンス (ARP) で直接届く
  ok=""
  for _ in $(seq 1 30); do
    if name=$(curl -fsS --max-time 5 "http://$lbip:8080/hostname"); then ok=1; break; fi
    sleep 2
  done
  [[ -n $ok ]] || die "ホストから LoadBalancer ($lbip) に届きません"
  echo "    host -> $lbip:8080: OK ($name)"

  log "ホストのポートを LoadBalancer に転送する (LAN からの入口)"
  code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$API/clusters/$NAME/forwards" -d "{\"hostPort\":18480,\"ip\":\"$lbip\",\"port\":8080}")
  [[ $code == 201 ]] || die "転送を追加できません: HTTP $code"
  host_ip=$(hostname -I | awk '{print $1}')
  name=$(curl -fsS --max-time 5 "http://$host_ip:18480/hostname") || die "ホストのポート ($host_ip:18480) から届きません"
  echo "    $host_ip:18480 -> $lbip:8080: OK ($name)"
  code=$(curl -s -o /dev/null -w '%{http_code}' -X DELETE "$API/clusters/$NAME/forwards/tcp/18480")
  [[ $code == 204 ]] || die "転送を削除できません: HTTP $code"
  if curl -fsS --max-time 3 "http://$host_ip:18480/hostname" >/dev/null 2>&1; then
    die "転送を削除しても届いてしまいます"
  fi
  echo "    転送を削除すると届かなくなる: OK"
fi

# --- ハンズオン用のクラスタ: ホストのポート → CP の NodePort → Envoy Gateway / Cilium Ingress ---
if [[ $PROFILE == cnd-handson ]]; then
  log "ハンズオン: ホストの 80 番 (Envoy Gateway) と 8080 番 (Cilium Ingress) から届くこと"
  # Envoy Gateway は CP で Cilium のあとに入れるので、クラスタの準備完了より遅れる
  start=$SECONDS
  until k -n gateway get gateway/handson-gateway >/dev/null 2>&1; do
    if (( SECONDS - start > 900 )); then
      ssh_to "$(curl -fs "$API/clusters/$NAME" | jq -r '.machines[] | select(.role == "control-plane") | .ip')" \
        sudo tail -n 40 /var/log/cloud-init-output.log || true
      die "900s 待っても Gateway handson-gateway ができません"
    fi
    sleep 10
  done
  k -n gateway wait gateway/handson-gateway --for=condition=Programmed --timeout=600s
  k get gatewayclass
  k apply -f - <<'YAML'
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: hello
spec:
  parentRefs:
  - name: handson-gateway
    namespace: gateway
  hostnames: [app.example.com]
  rules:
  - backendRefs:
    - name: hello
      port: 8080
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: hello
spec:
  ingressClassName: cilium
  rules:
  - host: app-cilium.example.com
    http:
      paths:
      - path: /
        pathType: Prefix
        backend:
          service:
            name: hello
            port:
              number: 8080
YAML
  host_ip=$(hostname -I | awk '{print $1}')
  for target in "app.example.com:80" "app-cilium.example.com:8080"; do
    host=${target%:*} port=${target#*:} got=""
    for _ in $(seq 1 60); do
      got=$(curl -fsS --max-time 5 -H "Host: $host" "http://$host_ip:$port/hostname" 2>/dev/null) && break
      sleep 5
    done
    [[ $got == hello-* ]] || die "$host_ip:$port ($host) から届きません: $got"
    echo "    $host_ip:$port ($host) -> $got: OK"
  done
  # 127.0.0.1 宛ては転送しない (localhost で待つもの、たとえば SSH トンネルの Web UI を横取りしない)
  if curl -fsS --max-time 3 -H "Host: app-cilium.example.com" "http://127.0.0.1:8080/hostname" >/dev/null 2>&1; then
    die "127.0.0.1:8080 がクラスタに転送されています"
  fi
  echo "    127.0.0.1:8080 は転送しない: OK"

  log "ハンズオン: ターミナルの hosts・コマンド・残るホーム"
  term_cmd='getent hosts app.example.com | sed "s/^/HOSTS:/"; echo "GW:$(curl -fsS --max-time 10 http://app.example.com/hostname)"; for t in helmfile cilium hubble; do command -v $t >/dev/null && echo "T:$t"; done; echo kept > ~/kept; exit'
  if ! "$TERMCHECK" -url "ws://$LISTEN/api/clusters/$NAME/terminal" -send "$term_cmd" \
    -expect "HOSTS:172.30.0.1" -expect "GW:hello-" -expect "T:helmfile" -expect "T:cilium" -expect "T:hubble" \
    -timeout 90s >"$LOG_DIR/terminal-handson.log" 2>&1; then
    cat "$LOG_DIR/terminal-handson.log"
    die "ハンズオンのターミナルが使えません"
  fi
  if ! "$TERMCHECK" -url "ws://$LISTEN/api/clusters/$NAME/terminal" -send 'echo "K:$(cat ~/kept)"; exit' \
    -expect "K:kept" -timeout 60s >"$LOG_DIR/terminal-handson2.log" 2>&1; then
    cat "$LOG_DIR/terminal-handson2.log"
    die "ターミナルを閉じるとホームが消えています"
  fi
  echo "    hosts・helmfile / cilium / hubble・閉じても残るホーム: OK"
  # 資料とターミナルを並べる画面で使う、ハンズオンの資料 (niwakubed が GitHub から取って HTML にする)
  curl -fsS "$API/handson/chapters/chapter_cluster-create" | jq -e '.html | contains("<h1")' >/dev/null ||
    die "ハンズオンの資料を取れません"
  echo "    ハンズオンの資料 (chapter_cluster-create): OK"

  # KubeVirt の章: ノードの VM で KVM が使えるか (使えなければ資料どおり useEmulation)。CI は入れ子が深いので知らせるだけ
  worker_ip=$(curl -fs "$API/clusters/$NAME" | jq -r '.machines[] | select(.role == "worker") | .ip' | head -n 1)
  if ssh_to "$worker_ip" test -e /dev/kvm; then echo "    ワーカーの /dev/kvm: あり"; else echo "    ワーカーの /dev/kvm: なし (KubeVirt は useEmulation)"; fi

  # 進み具合を覚えて、クラスタを消すと一緒に消えること (消すのは最後の削除で確かめる)
  curl -fsS -X PUT "$API/clusters/$NAME/handson/progress/chapter_setup" -d '{"done":true}' | jq -e '.done.chapter_setup' >/dev/null ||
    die "ハンズオンの進み具合を覚えられません"
  echo "    進み具合: OK"
fi

# --- Istio ambient の章の 2 つ目のクラスタ: kube-proxy あり、StorageClass standard、ホストの 28080 → NodePort 32766 ---
if [[ $PROFILE == cnd-handson-ambient ]]; then
  log "ハンズオン (Istio ambient の章): kube-proxy、StorageClass standard、ホストの 28080 番から NodePort 32766 に届くこと"
  k -n kube-system get daemonset kube-proxy >/dev/null || die "kube-proxy がありません (kind の既定と同じく要る)"
  k get daemonset -A -o name | grep -q cilium && die "Cilium が入っています"
  start=$SECONDS
  until k get storageclass standard >/dev/null 2>&1; do
    (( SECONDS - start < 300 )) || die "StorageClass standard がありません"
    sleep 5
  done
  k get storageclass
  # Kiali の代わりに hello を NodePort 32766 で出す
  k expose deployment hello --name=kiali-stand-in --type=NodePort --port=8080 \
    --overrides='{"spec":{"ports":[{"port":8080,"targetPort":8080,"nodePort":32766}]}}'
  host_ip=$(hostname -I | awk '{print $1}')
  got=""
  for _ in $(seq 1 60); do
    got=$(curl -fsS --max-time 5 "http://$host_ip:28080/hostname" 2>/dev/null) && break
    sleep 5
  done
  [[ $got == hello-* ]] || die "$host_ip:28080 から NodePort 32766 に届きません: $got"
  echo "    $host_ip:28080 -> NodePort 32766: OK ($got)"
fi

# pv_pod NAME PVC: PVC をマウントして /data/hello に書き込む Pod を作る
pv_pod() {
  k apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: $1
spec:
  containers:
    - name: writer
      image: $BUSYBOX_IMAGE
      command: ["sh", "-c", "echo hello-from-$1 > /data/hello && sleep 3600"]
      volumeMounts:
        - name: data
          mountPath: /data
  volumes:
    - name: data
      persistentVolumeClaim:
        claimName: $2
EOF
}

log "PV: local-path (ノードのディスク、既定の StorageClass)"
k get storageclass
k apply -f - >/dev/null <<EOF
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: pvc-local
spec:
  accessModes: [ReadWriteOnce]
  resources:
    requests:
      storage: 64Mi
EOF
pv_pod pv-local pvc-local
if ! k wait --for=condition=Ready pod/pv-local --timeout=300s; then
  k describe pvc pvc-local | tail -n 15 || true
  k describe pod pv-local | tail -n 15 || true
  die "local-path の PV を使う Pod が起動しません"
fi
[[ $(k exec pv-local -- cat /data/hello) == hello-from-pv-local ]] || die "local-path の PV に書き込めません"
echo "    local-path: OK ($(k get pvc pvc-local -o jsonpath='{.spec.storageClassName}'))"

log "PV: NFS (ホストの NFS サーバー、StorageClass niwakube-nfs、ReadWriteMany)"
k apply -f - >/dev/null <<EOF
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: pvc-nfs
spec:
  storageClassName: niwakube-nfs
  accessModes: [ReadWriteMany]
  resources:
    requests:
      storage: 64Mi
EOF
pv_pod pv-nfs pvc-nfs
if ! k wait --for=condition=Ready pod/pv-nfs --timeout=300s; then
  k describe pvc pvc-nfs | tail -n 15 || true
  k describe pod pv-nfs | tail -n 15 || true
  k -n kube-system logs deploy/csi-nfs-controller -c nfs --tail=30 || true
  die "NFS の PV を使う Pod が起動しません"
fi
# ホスト側の NFS のディレクトリにファイルができている
host_file=$(find "$NIWAKUBE_DIR/nfs/$NAME" -name hello -type f 2>/dev/null | head -n1)
[[ -n $host_file && $(cat "$host_file") == hello-from-pv-nfs ]] || die "ホストの NFS のディレクトリにファイルがありません"
echo "    NFS: OK (ホストの $host_file)"

if [[ -n $RUNTIMES || $RUNTIME != runc ]]; then
  log "RuntimeClass ごとに Pod を動かす"
  k get runtimeclass
  for rt in runc $RUNTIMES; do
    k run "rt-$rt" --image="$TEST_IMAGE" --restart=Never \
      --overrides="{\"spec\":{\"runtimeClassName\":\"$rt\"}}" --command -- /agnhost pause >/dev/null
  done
  for rt in runc $RUNTIMES; do
    if ! k wait --for=condition=Ready "pod/rt-$rt" --timeout=180s; then
      k describe "pod/rt-$rt" | tail -n 20 || true
      die "RuntimeClass $rt の Pod が起動しません"
    fi
    echo "    $rt: OK"
  done
fi

if [[ $LIFECYCLE == 1 ]]; then
# --- ノードのサイズの変更 (drain → 止めて変える → 起動 → Ready → uncordon) ---
log "ワーカーのサイズを変える (メモリ 3GiB → 4GiB、ディスク 15GiB → 20GiB)"
# 量 (例: 3016908Ki、16Gi、12345) を KiB にする
to_kib() {
  local q=$1
  case $q in
    *Ki) echo "${q%Ki}" ;;
    *Mi) echo $(( ${q%Mi} * 1024 )) ;;
    *Gi) echo $(( ${q%Gi} * 1024 * 1024 )) ;;
    *) echo $(( q / 1024 )) ;;
  esac
}
worker=$NAME-worker-1
mem0=$(to_kib "$(k get node "$worker" -o jsonpath='{.status.capacity.memory}')")
eph0=$(to_kib "$(k get node "$worker" -o jsonpath='{.status.capacity.ephemeral-storage}')")
code=$(curl -s -o "$LOG_DIR/resize.json" -w '%{http_code}' -X POST "$API/clusters/$NAME/resize" \
  -d '{"role":"worker","size":{"memoryMiB":4096,"diskGiB":20}}')
[[ $code == 202 ]] || die "サイズの変更を受け付けません: $code $(cat "$LOG_DIR/resize.json")"
start=$SECONDS
while :; do
  op=$(curl -fs "$API/clusters/$NAME" | jq -r '.operation // ""')
  [[ -z $op ]] && break
  [[ $op == failed:* ]] && die "サイズの変更に失敗しました: $op"
  (( SECONDS - start < 900 )) || die "900s 待ってもサイズの変更が終わりません: $op"
  sleep 10
done
log "サイズの変更が終わりました ($((SECONDS - start))s)"
k wait --for=condition=Ready "node/$worker" --timeout=300s >/dev/null
mem1=$(to_kib "$(k get node "$worker" -o jsonpath='{.status.capacity.memory}')")
eph1=$(to_kib "$(k get node "$worker" -o jsonpath='{.status.capacity.ephemeral-storage}')")
unsched=$(k get node "$worker" -o jsonpath='{.spec.unschedulable}')
if [[ $BACKEND == nspawn ]]; then
  # コンテナの kubelet にはホストのメモリとディスクが見えるので、unit のメモリの上限で確かめる
  memmax=$(systemctl show -p MemoryMax --value "niwakube-vm-$worker")
  echo "    MemoryMax: $memmax, unschedulable: ${unsched:-false}"
  [[ $memmax == $((4096 * 1024 * 1024)) ]] || die "コンテナのメモリの上限が変わっていません: $memmax"
else
  echo "    memory: $((mem0 / 1024))MiB -> $((mem1 / 1024))MiB, ephemeral-storage: $((eph0 / 1024 / 1024))GiB -> $((eph1 / 1024 / 1024))GiB, unschedulable: ${unsched:-false}"
  (( mem1 > mem0 + 800 * 1024 )) || die "ノードのメモリが増えていません"
  (( eph1 > eph0 + 3 * 1024 * 1024 )) || die "ノードのディスク (ephemeral-storage) が広がっていません"
fi
[[ -z $unsched || $unsched == false ]] || die "ノードが cordon されたままです"
[[ $(curl -fs "$API/clusters/$NAME" | jq -r '.worker.memoryMiB') == 4096 ]] || die "クラスタの設定 (worker の大きさ) が更新されていません"

# --- ワーカーの台数の変更 (1 → 2 → 1) ---
# wait_op <説明>: クラスタの operation が空になるまで待つ
wait_op() {
  local what=$1 start=$SECONDS op
  while :; do
    op=$(curl -fs "$API/clusters/$NAME" | jq -r '.operation // ""')
    [[ -z $op ]] && break
    [[ $op == failed:* ]] && die "$what に失敗しました: $op"
    (( SECONDS - start < 900 )) || die "900s 待っても $what が終わりません: $op"
    sleep 5
  done
  log "$what が終わりました ($((SECONDS - start))s)"
}
scale() {
  local code
  code=$(curl -s -o "$LOG_DIR/scale.json" -w '%{http_code}' -X POST "$API/clusters/$NAME/scale" -d "{\"workers\":$1}")
  [[ $code == 202 ]] || die "台数の変更を受け付けません: $code $(cat "$LOG_DIR/scale.json")"
}
log "ワーカーを 2 台に増やす"
scale 2
wait_op "ワーカーの追加"
# kubectl wait は Node がまだ無いとすぐに失敗するので、先に登録 (kubelet の参加) を待つ
start=$SECONDS
until k get node "$NAME-worker-2" >/dev/null 2>&1; do
  if (( SECONDS - start > 900 )); then
    k get nodes -o wide || true
    die "900s 待っても追加したワーカーが参加しません"
  fi
  sleep 5
done
log "追加したワーカーが参加しました ($((SECONDS - start))s)"
if ! k wait --for=condition=Ready "node/$NAME-worker-2" --timeout=600s; then
  k get nodes -o wide || true
  die "追加したワーカーが Ready になりません"
fi
k get nodes -o wide
[[ $(k get nodes --no-headers | wc -l) == 3 ]] || die "ノードが 3 台になっていません"
[[ $(curl -fs "$API/clusters/$NAME" | jq -r '.workers') == 2 ]] || die "クラスタの設定 (workers) が 2 になっていません"
# 追加したワーカーで Pod が動くこと (CNI が使えること)
k run on-new-worker --image="$TEST_IMAGE" --restart=Never \
  --overrides="{\"spec\":{\"nodeName\":\"$NAME-worker-2\"}}" --command -- /agnhost pause
if ! k wait --for=condition=Ready pod/on-new-worker --timeout=300s; then
  k describe pod/on-new-worker | tail -n 20 || true
  die "追加したワーカーで Pod が動きません"
fi
k delete pod/on-new-worker --wait=false >/dev/null

log "ワーカーを 1 台に減らす (番号の大きい $NAME-worker-2 を drain して消す)"
scale 1
wait_op "ワーカーの削除"
k get nodes -o wide
k get node "$NAME-worker-2" >/dev/null 2>&1 && die "消したワーカーの Node が残っています"
[[ ! -e $NIWAKUBE_DIR/vms/$NAME-worker-2 ]] || die "消したワーカーのディレクトリが残っています"
k get node "$NAME-worker-1" >/dev/null || die "$NAME-worker-1 が消えています"
k rollout status deployment/hello --timeout=300s || die "ワーカーを減らしたあと Deployment が戻りません"

# --- スナップショット: 取る → 変える → 戻す ---
log "スナップショット: 取って、変えて、戻すと、取ったときの状態に戻ること"
# wait_ready <説明>: クラスタが ready に戻るまで待つ (止めて起動し直したあと)
wait_ready() {
  local what=$1 start=$SECONDS st
  while :; do
    st=$(curl -s "$API/clusters/$NAME" | jq -r '"\(.status.phase) \(.status.readyNodes)/\(.status.nodes)"')
    [[ $st == ready* ]] && break
    (( SECONDS - start < CLUSTER_TIMEOUT )) || die "$what: ${CLUSTER_TIMEOUT}s 待っても ready に戻りません ($st)"
    sleep 5
  done
  log "$what: ready に戻りました ($((SECONDS - start))s)"
}
k create configmap snap-marker --from-literal=when=before >/dev/null
code=$(curl -s -o "$LOG_DIR/snapshot.json" -w '%{http_code}' -X POST "$API/clusters/$NAME/snapshots" -d '{"name":"e2e"}')
[[ $code == 202 ]] || die "スナップショットを受け付けません: $code $(cat "$LOG_DIR/snapshot.json")"
wait_op "スナップショット"
[[ -f $NIWAKUBE_DIR/snapshots/$NAME/e2e/meta.json ]] || die "スナップショットのファイルがありません"
du -sh --apparent-size "$NIWAKUBE_DIR/snapshots/$NAME/e2e" | sed 's/^/    見かけの大きさ: /'
du -sh "$NIWAKUBE_DIR/snapshots/$NAME/e2e" | sed 's/^/    実際に使っている容量: /'
wait_ready "スナップショットのあと"
k get configmap snap-marker >/dev/null || die "スナップショットのあと、ConfigMap が消えています"

# 変える: マーカーを消し、別の ConfigMap を作る
k delete configmap snap-marker >/dev/null
k create configmap snap-after --from-literal=when=after >/dev/null
code=$(curl -s -o "$LOG_DIR/snapshot.json" -w '%{http_code}' -X POST "$API/clusters/$NAME/snapshots/e2e/restore")
[[ $code == 202 ]] || die "復元を受け付けません: $code $(cat "$LOG_DIR/snapshot.json")"
wait_op "復元"
wait_ready "復元のあと"
[[ $(k get configmap snap-marker -o jsonpath='{.data.when}') == before ]] || die "復元したのに、スナップショットのときの ConfigMap が戻っていません"
k get configmap snap-after >/dev/null 2>&1 && die "復元したのに、スナップショットのあとに作った ConfigMap が残っています"
k get nodes -o wide
code=$(curl -s -o /dev/null -w '%{http_code}' -X DELETE "$API/clusters/$NAME/snapshots/e2e")
[[ $code == 204 ]] || die "スナップショットを削除できません: $code"
[[ ! -e $NIWAKUBE_DIR/snapshots/$NAME/e2e ]] || die "スナップショットのファイルが残っています"

fi # LIFECYCLE

# --- アドオンのカタログ: ADDONS のアドオンを入れて動くことを確かめ、最後に 1 つ外す ---
if [[ -n ${ADDONS:-} ]]; then
  addon() { curl -fs "$API/clusters/$NAME/addons" | jq -c --arg id "$1" '.[] | select(.id == $id)'; }
  code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$API/clusters/$NAME/addons/no-such-addon")
  [[ $code == 404 ]] || die "無いアドオンで 404 になりません: $code"
  for id in $ADDONS; do
    log "アドオン $id を入れる"
    start=$SECONDS
    code=$(curl -s -o "$LOG_DIR/addon.json" -w '%{http_code}' -X POST "$API/clusters/$NAME/addons/$id")
    [[ $code == 202 ]] || die "$id: 入れられません: $code $(cat "$LOG_DIR/addon.json")"
    while :; do
      st=$(addon "$id")
      case $(jq -r .state <<<"$st") in
        installed) break ;;
        failed) die "$id: 失敗しました: $(jq -r .error <<<"$st")" ;;
      esac
      (( SECONDS - start > 1200 )) && die "$id: 1200s のうちに入りません: $st"
      sleep 10
    done
    echo "    $id: chart $(jq -r .version <<<"$st") ($((SECONDS - start))s)"
    url=$(jq -r '.url // ""' <<<"$st")
    case $id in
      metrics-server)
        ok=""
        for _ in $(seq 1 36); do k top nodes >"$LOG_DIR/top.txt" 2>&1 && { ok=1; break; }; sleep 5; done
        [[ -n $ok ]] || { cat "$LOG_DIR/top.txt"; die "metrics-server を入れても kubectl top nodes が使えません"; }
        echo "    kubectl top nodes: OK"
        ;;
      cert-manager)
        k apply -f - >/dev/null <<'YAML'
apiVersion: cert-manager.io/v1
kind: Issuer
metadata:
  name: e2e-selfsigned
  namespace: default
spec:
  selfSigned: {}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: e2e-cert
  namespace: default
spec:
  secretName: e2e-cert-tls
  dnsNames: ["e2e.example.com"]
  issuerRef:
    name: e2e-selfsigned
YAML
        k wait --for=condition=Ready certificate/e2e-cert --timeout=180s >/dev/null || die "cert-manager で証明書が発行されません"
        k get secret e2e-cert-tls -o jsonpath='{.data.tls\.crt}' | base64 -d | openssl x509 -noout -subject >/dev/null || die "証明書の Secret がありません"
        k delete certificate e2e-cert >/dev/null
        k delete issuer e2e-selfsigned >/dev/null
        k delete secret e2e-cert-tls --ignore-not-found >/dev/null
        echo "    自己署名の証明書の発行: OK"
        ;;
      argo-cd)
        if [[ $CNI == cilium || $DISTRO == k3s ]]; then
          [[ -n $url ]] || die "Argo CD の画面の URL がありません: $st"
          curl -fsS --max-time 10 "$url/healthz" | grep -q ok || die "Argo CD の画面 ($url) に届きません"
          echo "    $url/healthz: OK"
        fi
        ;;
      kube-prometheus-stack)
        nodes=$(k get nodes --no-headers | wc -l)
        ready=$(k -n monitoring get daemonset -l app.kubernetes.io/name=prometheus-node-exporter -o jsonpath='{.items[0].status.numberReady}')
        [[ $ready == "$nodes" ]] || die "node-exporter が全ノードで動いていません ($ready / $nodes)"
        if [[ $CNI == cilium || $DISTRO == k3s ]]; then
          [[ -n $url ]] || die "Grafana の画面の URL がありません: $st"
          curl -fsS --max-time 10 "$url/api/health" | grep -q '"database"' || die "Grafana ($url) に届きません"
          echo "    $url/api/health: OK"
        fi
        echo "    node-exporter: $ready / $nodes"
        ;;
      headlamp)
        if [[ $CNI == cilium || $DISTRO == k3s ]]; then
          [[ -n $url ]] || die "Headlamp の画面の URL がありません: $st"
          curl -fsS --max-time 10 -o /dev/null "$url/" || die "Headlamp の画面 ($url) に届きません"
          echo "    $url/: OK"
        fi
        k -n headlamp create token headlamp --duration 10m >/dev/null || die "Headlamp のトークンを作れません"
        echo "    ログインのトークン: OK"
        ;;
      envoy-gateway)
        # GatewayClass、Gateway、HTTPRoute を作り、Envoy を通ってバックエンドに届くことを確かめる
        k apply -f - >/dev/null <<YAML
apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata:
  name: e2e-eg
spec:
  controllerName: gateway.envoyproxy.io/gatewayclass-controller
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: e2e-gw
  namespace: default
spec:
  gatewayClassName: e2e-eg
  listeners:
    - name: http
      protocol: HTTP
      port: 80
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: e2e-backend
  namespace: default
spec:
  selector:
    matchLabels: {app: e2e-backend}
  template:
    metadata:
      labels: {app: e2e-backend}
    spec:
      containers:
        - name: httpd
          image: $BUSYBOX_IMAGE
          command: ["sh", "-c", "mkdir -p /www && echo e2e-envoy-gateway > /www/index.html && exec httpd -f -p 8080 -h /www"]
          ports: [{containerPort: 8080}]
---
apiVersion: v1
kind: Service
metadata:
  name: e2e-backend
  namespace: default
spec:
  selector: {app: e2e-backend}
  ports: [{port: 8080}]
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: e2e-route
  namespace: default
spec:
  parentRefs: [{name: e2e-gw}]
  rules:
    - backendRefs: [{name: e2e-backend, port: 8080}]
YAML
        k wait --for=condition=Accepted gatewayclass/e2e-eg --timeout=180s >/dev/null || die "Envoy Gateway が GatewayClass を受け付けません"
        if [[ $CNI == cilium ]]; then
          k wait --for=condition=Programmed gateway/e2e-gw --timeout=300s >/dev/null || { k get gateway e2e-gw -o yaml; die "Gateway が Programmed になりません"; }
          k rollout status deployment/e2e-backend --timeout=180s >/dev/null || die "バックエンドが動きません"
          gw=$(k get gateway e2e-gw -o jsonpath='{.status.addresses[0].value}')
          ok=""
          for _ in $(seq 1 30); do curl -fsS --max-time 5 "http://$gw/" 2>/dev/null | grep -q e2e-envoy-gateway && { ok=1; break; }; sleep 5; done
          [[ -n $ok ]] || die "Gateway ($gw) を通ってバックエンドに届きません"
          echo "    http://$gw/ → HTTPRoute → バックエンド: OK"
        fi
        k delete httproute e2e-route >/dev/null
        k delete gateway e2e-gw >/dev/null
        k delete gatewayclass e2e-eg >/dev/null
        k delete deployment,service e2e-backend >/dev/null
        echo "    GatewayClass の受け付け: OK"
        ;;
      kyverno)
        # ラベルの無い ConfigMap を拒否するポリシーで、拒否されることと、ラベルがあれば通ることを確かめる
        k apply -f - >/dev/null <<'YAML'
apiVersion: policies.kyverno.io/v1
kind: ValidatingPolicy
metadata:
  name: e2e-require-team
spec:
  validationActions: [Deny]
  matchConstraints:
    resourceRules:
      - apiGroups: [""]
        apiVersions: [v1]
        operations: [CREATE, UPDATE]
        resources: [configmaps]
  matchConditions:
    - name: e2e-only
      expression: "object.metadata.name.startsWith('kyverno-e2e-')"
  validations:
    - expression: "has(object.metadata.labels) && 'team' in object.metadata.labels"
      message: "the label team is required"
YAML
        k wait --for=jsonpath='{.status.conditionStatus.ready}'=true validatingpolicy.policies.kyverno.io/e2e-require-team --timeout=180s >/dev/null ||
          { k get validatingpolicy.policies.kyverno.io/e2e-require-team -o yaml; die "Kyverno のポリシーが Ready になりません"; }
        denied=""
        for _ in $(seq 1 24); do
          if out=$(k -n default create configmap kyverno-e2e-denied 2>&1); then
            k -n default delete configmap kyverno-e2e-denied >/dev/null
          elif grep -q "the label team is required" <<<"$out"; then
            denied=1; break
          fi
          sleep 5
        done
        [[ -n $denied ]] || die "Kyverno のポリシーで拒否されません: $out"
        k -n default create configmap kyverno-e2e-ok --dry-run=client -o yaml | k label --local -f - team=e2e -o yaml | k apply -f - >/dev/null || die "ラベルのある ConfigMap が拒否されます"
        k -n default delete configmap kyverno-e2e-ok >/dev/null
        k delete validatingpolicy.policies.kyverno.io/e2e-require-team >/dev/null
        echo "    ポリシーでの拒否: OK"
        ;;
      loki)
        # Alloy が集めた kube-system の Pod のログを、API サーバー経由で Loki に問い合わせる
        q='/api/v1/namespaces/logging/services/loki:3100/proxy/loki/api/v1/query_range?query=%7Bnamespace%3D%22kube-system%22%7D&limit=5&since=15m'
        n=0
        for _ in $(seq 1 36); do
          n=$(k get --raw "$q" 2>/dev/null | jq '[.data.result[].values | length] | add // 0') || n=0
          (( n > 0 )) && break
          sleep 5
        done
        (( n > 0 )) || { k -n logging logs deploy/alloy --tail=30 || true; die "Loki に kube-system のログが入りません"; }
        echo "    Loki の kube-system のログ: $n 行: OK"
        # kube-prometheus-stack の Grafana に、データソース Loki が足される
        gst=$(addon kube-prometheus-stack)
        gurl=$(jq -r '.url // ""' <<<"$gst")
        if [[ $(jq -r .state <<<"$gst") == installed && -n $gurl ]]; then
          pass=$(k -n monitoring get secret grafana -o jsonpath='{.data.admin-password}' | base64 -d)
          ok=""
          for _ in $(seq 1 24); do
            curl -fsS --max-time 10 -u "admin:$pass" "$gurl/api/datasources/uid/loki" 2>/dev/null | grep -q '"type":"loki"' && { ok=1; break; }
            sleep 5
          done
          [[ -n $ok ]] || die "Grafana ($gurl) にデータソース Loki が足されません"
          echo "    Grafana のデータソース Loki: OK"
        fi
        ;;
      istio-ambient)
        # ambient の Namespace の Pod は ztunnel を通り、mTLS (SPIFFE の ID) で通信する
        k create namespace ambient-e2e >/dev/null
        k label namespace ambient-e2e istio.io/dataplane-mode=ambient >/dev/null
        k -n ambient-e2e apply -f - >/dev/null <<YAML
apiVersion: apps/v1
kind: Deployment
metadata:
  name: server
spec:
  selector:
    matchLabels: {app: server}
  template:
    metadata:
      labels: {app: server}
    spec:
      containers:
        - name: httpd
          image: $BUSYBOX_IMAGE
          command: ["sh", "-c", "mkdir -p /www && echo e2e-ambient > /www/index.html && exec httpd -f -p 8080 -h /www"]
          ports: [{containerPort: 8080}]
---
apiVersion: v1
kind: Service
metadata:
  name: server
spec:
  selector: {app: server}
  ports: [{port: 8080}]
---
apiVersion: v1
kind: Pod
metadata:
  name: client
spec:
  containers:
    - name: client
      image: $BUSYBOX_IMAGE
      command: ["sleep", "3600"]
YAML
        k -n ambient-e2e rollout status deployment/server --timeout=180s >/dev/null || die "ambient の Namespace の Pod が動きません"
        k -n ambient-e2e wait --for=condition=Ready pod/client --timeout=180s >/dev/null || die "ambient の Namespace の Pod が動きません"
        red=$(k -n ambient-e2e get pod client -o jsonpath='{.metadata.annotations.ambient\.istio\.io/redirection}')
        [[ $red == enabled ]] || die "Pod が ambient のメッシュに入っていません (ambient.istio.io/redirection=$red)"
        ok=""
        for _ in $(seq 1 24); do
          k -n ambient-e2e exec client -- wget -qO- -T 5 http://server:8080/ 2>/dev/null | grep -q e2e-ambient && { ok=1; break; }
          sleep 5
        done
        [[ -n $ok ]] || die "ambient の Namespace の Pod どうしで通信できません"
        ok=""
        for _ in $(seq 1 12); do
          # grep -q が先に終わると kubectl が SIGPIPE で失敗し、pipefail でパイプ全体が失敗になるので、ファイルに書いてから探す
          k -n istio-system logs -l app=ztunnel --tail=-1 >"$LOG_DIR/ztunnel.txt" 2>/dev/null || true
          grep -q 'spiffe://cluster.local/ns/ambient-e2e/sa/default' "$LOG_DIR/ztunnel.txt" && { ok=1; break; }
          sleep 5
        done
        [[ -n $ok ]] || { k -n istio-system logs -l app=ztunnel --tail=20 || true; die "ztunnel のログに mTLS の ID がありません"; }
        k delete namespace ambient-e2e --wait=false >/dev/null
        echo "    ztunnel を通った mTLS の通信 (spiffe://cluster.local/ns/ambient-e2e/sa/default): OK"
        ;;
      external-secrets)
        # fake のプロバイダーの値が Secret に同期されることを確かめる (webhook の準備ができるまで apply をくり返す)
        ok=""
        for _ in $(seq 1 24); do
          k apply -f - >/dev/null 2>"$LOG_DIR/eso.txt" <<'YAML' && { ok=1; break; }
apiVersion: external-secrets.io/v1
kind: SecretStore
metadata:
  name: e2e-fake
  namespace: default
spec:
  provider:
    fake:
      data:
        - key: /e2e/password
          value: e2e-s3cr3t
---
apiVersion: external-secrets.io/v1
kind: ExternalSecret
metadata:
  name: e2e
  namespace: default
spec:
  refreshInterval: 1h
  secretStoreRef:
    name: e2e-fake
    kind: SecretStore
  target:
    name: e2e-synced
  data:
    - secretKey: password
      remoteRef:
        key: /e2e/password
YAML
          sleep 5
        done
        [[ -n $ok ]] || { cat "$LOG_DIR/eso.txt"; die "SecretStore / ExternalSecret を作れません"; }
        k wait --for=condition=Ready externalsecret/e2e --timeout=180s >/dev/null || { k get externalsecret e2e -o yaml; die "ExternalSecret が Ready になりません"; }
        [[ $(k get secret e2e-synced -o jsonpath='{.data.password}' | base64 -d) == e2e-s3cr3t ]] || die "同期した Secret の値が違います"
        k delete externalsecret e2e >/dev/null
        k delete secretstore e2e-fake >/dev/null
        k delete secret e2e-synced --ignore-not-found >/dev/null
        echo "    fake のプロバイダーから Secret への同期: OK"
        ;;
    esac
  done
  # 最後のアドオンを外す (Namespace も消える)
  id=${ADDONS##* }
  ns=$(addon "$id" | jq -r .namespace)
  log "アドオン $id を外す"
  code=$(curl -s -o "$LOG_DIR/addon.json" -w '%{http_code}' -X DELETE "$API/clusters/$NAME/addons/$id")
  [[ $code == 202 ]] || die "$id: 外せません: $code $(cat "$LOG_DIR/addon.json")"
  start=$SECONDS
  while :; do
    st=$(addon "$id")
    [[ $(jq -r .state <<<"$st") == "" ]] && break
    [[ $(jq -r .state <<<"$st") == failed ]] && die "$id: 外すのに失敗しました: $(jq -r .error <<<"$st")"
    (( SECONDS - start > 600 )) && die "$id: 600s のうちに外れません: $st"
    sleep 5
  done
  if [[ $ns != kube-system ]]; then
    for _ in $(seq 1 60); do k get namespace "$ns" >/dev/null 2>&1 || break; sleep 5; done
    k get namespace "$ns" >/dev/null 2>&1 && die "$id: Namespace $ns が消えません"
  fi
  if [[ $id == istio-ambient ]]; then
    # istio-cni の設定が CNI の設定から外れていて、新しい Pod が動く
    k run after-istio --image="$BUSYBOX_IMAGE" --restart=Never -- sleep 60 >/dev/null
    k wait --for=condition=Ready pod/after-istio --timeout=180s >/dev/null || { k describe pod after-istio | tail -20; die "Istio を外したあとに Pod が動きません"; }
    k delete pod after-istio --wait=false >/dev/null
    echo "    外したあとに Pod が動く: OK"
  fi
  if [[ $id == kyverno ]]; then
    # webhook が消えていて、API サーバーへの書き込みが止まらない
    k get validatingwebhookconfigurations,mutatingwebhookconfigurations -o name | grep -i kyverno && die "Kyverno の webhook が残っています"
    k -n default create configmap kyverno-e2e-after >/dev/null || die "Kyverno を外したあとに ConfigMap を作れません"
    k -n default delete configmap kyverno-e2e-after >/dev/null
    echo "    webhook が残っていない: OK"
  fi
  echo "    $id: 外れました ($((SECONDS - start))s)"
fi

# --- 可観測性のハンズオン: 資料のコマンドを順にそのまま動かす (kube-prometheus-stack と Loki が入ったクラスタで) ---
if [[ ${O11Y:-} == 1 ]]; then
  for id in kube-prometheus-stack loki; do
    [[ $(curl -fs "$API/clusters/$NAME/addons" | jq -r --arg id "$id" '.[] | select(.id == $id) | .state') == installed ]] ||
      die "可観測性のハンズオンには $id が要ります (ADDONS に入れてください)"
  done
  log "可観測性のハンズオンの資料を通しで動かす"
  start=$SECONDS
  "$(dirname "$0")/o11y-run.sh" "$KUBECONFIG_FILE" 2>&1 | tee "$LOG_DIR/o11y.log" || die "可観測性のハンズオンが資料どおりに進みません ($LOG_DIR/o11y.log)"
  echo "    可観測性のハンズオン: OK ($((SECONDS - start))s)"
fi

log "クラスタを削除"
code=$(curl -s -o /dev/null -w '%{http_code}' -X DELETE "$API/clusters/$NAME")
[[ $code == 204 ]] || die "削除に失敗しました: HTTP $code"
code=$(curl -s -o /dev/null -w '%{http_code}' "$API/clusters/$NAME")
[[ $code == 404 ]] || die "クラスタが残っています: HTTP $code"
for d in "$NIWAKUBE_DIR/vms/$NAME"-*; do
  [[ -e $d ]] && die "VM のディレクトリが残っています: $d"
done
[[ ! -e $NIWAKUBE_DIR/nfs/$NAME ]] || die "NFS のディレクトリが残っています"

log "すべて成功しました"
