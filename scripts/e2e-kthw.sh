#!/usr/bin/env bash
# shellcheck disable=SC2016  # jumpbox に渡すコマンドは jumpbox 側で展開させるため
# Kubernetes The Hard Way の環境の E2E。Debian 13 の 4 台 (jumpbox / server / node-0 / node-1) を作り、
# 資料の 01〜12 のコマンドがそのまま通ることと、章の終わりのスナップショット (保存して戻す) を確かめる。
#
#   make build && sudo ./scripts/e2e-kthw.sh bin/niwakubed
#
# 前提: scripts/host-setup.sh を実行済みで、images/debian-13.raw があること。
# 環境変数: BOOT_TIMEOUT (600), LISTEN (127.0.0.1:18080)
set -euo pipefail

BIN=${1:?usage: $0 path/to/niwakubed}
BOOT_TIMEOUT=${BOOT_TIMEOUT:-600}
LISTEN=${LISTEN:-127.0.0.1:18080}
NIWAKUBE_DIR=${NIWAKUBE_DIR:-/var/lib/niwakube}
LOG_DIR=${LOG_DIR:-$PWD/e2e-logs}
API=http://$LISTEN/api
SSH_KEY=$NIWAKUBE_DIR/ssh/id_ed25519
HOSTS=(jumpbox server node-0 node-1)

log()  { printf '\e[1;34m==>\e[0m %s\n' "$*"; }
die()  { printf '\e[1;31mxx\e[0m %s\n' "$*" >&2; exit 1; }

[[ $EUID -eq 0 ]] || die "root で実行してください"
[[ -x $BIN ]] || die "$BIN がありません (make build)"
mkdir -p "$LOG_DIR"

"$BIN" --listen "$LISTEN" --data-dir "$NIWAKUBE_DIR" >"$LOG_DIR/niwakubed.log" 2>&1 &
DAEMON_PID=$!

cleanup() {
  local rc=$? h
  if [[ $rc -ne 0 ]]; then
    log "失敗したのでログを集めます ($LOG_DIR)"
    curl -s "$API/kthw" >"$LOG_DIR/kthw.json" 2>/dev/null || true
    for h in "${HOSTS[@]}"; do
      curl -s "$API/vms/kthw-$h/serial?bytes=1048576" >"$LOG_DIR/kthw-$h-serial.log" 2>/dev/null || true
    done
    tail -50 "$LOG_DIR/niwakubed.log" || true
    tail -30 "$LOG_DIR/kthw-jumpbox-serial.log" || true
  fi
  curl -s -o /dev/null -X DELETE "$API/kthw" || true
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

api() {
  local out
  out=$(curl -s -w '\n%{http_code}' -X "$1" "$API$2" ${3:+-d "$3"})
  CODE=${out##*$'\n'}
  BODY=${out%$'\n'*}
}

expect() {
  [[ $CODE == "$1" ]] || die "HTTP $CODE (期待値 $1): $BODY"
}

phase() {
  api GET /kthw
  expect 200
  jq -r '.env.phase // "none"' <<<"$BODY"
}

wait_phase() {
  local want=$1 timeout=$2 p
  for _ in $(seq 1 "$timeout"); do
    p=$(phase)
    [[ $p == "$want" ]] && return 0
    sleep 1
  done
  die "環境が $want になりませんでした (現在: $p)"
}

# jumpbox に root で入る (ミニPC の niwakube の鍵)
jumpbox() {
  ssh -i "$SSH_KEY" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
      -o LogLevel=ERROR -o ConnectTimeout=5 "root@$JUMPBOX" "$@"
}

# wait_ready は jumpbox から 3 台に root で入れて、4 台とも cloud-init が終わるのを待つ
wait_ready() {
  local start=$SECONDS
  until jumpbox true 2>/dev/null; do
    (( SECONDS - start < BOOT_TIMEOUT )) || die "${BOOT_TIMEOUT}s 待っても jumpbox に SSH がつながりません"
    sleep 3
  done
  # 終了コード: 0 = 成功, 1 = エラー, 2 = 警告つきで完了 (degraded)。1 だけを失敗にする
  jumpbox 'cloud-init status --wait >/dev/null; rc=$?; [ $rc -ne 1 ]' || die "jumpbox の cloud-init が失敗しました"
  until jumpbox 'while read IP FQDN HOST SUBNET; do ssh -n -o ConnectTimeout=5 -o BatchMode=yes root@${IP} "cloud-init status --wait >/dev/null; [ \$? -ne 1 ]" || exit 1; done < machines.txt' 2>/dev/null; do
    (( SECONDS - start < BOOT_TIMEOUT )) || die "${BOOT_TIMEOUT}s 待っても jumpbox から 3 台に入れません"
    sleep 5
  done
  log "4 台の準備ができました ($((SECONDS - start))s)"
}

log "作れること (Debian 13 のイメージがある)"
api GET /kthw
expect 200
[[ $(jq -r .available <<<"$BODY") == true ]] || die "作れません: $(jq -r .reason <<<"$BODY")"
[[ $(jq -r .env <<<"$BODY") == null ]] || die "環境がすでにあります"

log "4 台を作る"
api POST /kthw
expect 201
jq -r '.hosts[] | "    \(.name) \(.ip) \(.fqdn) \(.podSubnet // "")"' <<<"$BODY"
JUMPBOX=$(jq -r '.hosts[] | select(.name == "jumpbox") | .ip' <<<"$BODY")
MACHINES_TXT=$(jq -r .machinesTxt <<<"$BODY")
api POST /kthw
expect 409
wait_phase running 60
wait_ready

log "01: 4 台とも Debian 13"
# この時点では jumpbox の /etc/hosts に 3 台はまだ無い (資料の 03 で足す) ので、machines.txt の IP で入る
got=$(jumpbox '. /etc/os-release; echo "jumpbox $VERSION_ID $VERSION_CODENAME"
while read IP FQDN HOST SUBNET; do echo "$HOST $(ssh -n root@${IP} ". /etc/os-release; echo \$VERSION_ID \$VERSION_CODENAME")"; done < machines.txt')
printf '    %s\n' "$got"
[[ $got == $'jumpbox 13 trixie\nserver 13 trixie\nnode-0 13 trixie\nnode-1 13 trixie' ]] || die "Debian 13 ではないものがあります"

log "02: jumpbox で apt-get install (資料のコマンド)"
jumpbox 'apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get -y -qq install wget curl vim openssl git >/dev/null && git --version' | sed 's/^/    /'

log "03: machines.txt が jumpbox にある"
got=$(jumpbox cat machines.txt)
[[ $got == "$MACHINES_TXT" ]] || die "machines.txt が違います:
$got"
printf '    %s\n' "$got"

log "03: jumpbox から root で入れて、ホスト名が資料のとおり (資料のループをそのまま動かす)"
got=$(jumpbox 'while read IP FQDN HOST SUBNET; do ssh -n root@${IP} hostname; done < machines.txt')
[[ $got == $'server\nnode-0\nnode-1' ]] || die "hostname が違います: $got"
got=$(jumpbox 'while read IP FQDN HOST SUBNET; do ssh -n root@${IP} hostname --fqdn; done < machines.txt')
[[ $got == $'server.kubernetes.local\nnode-0.kubernetes.local\nnode-1.kubernetes.local' ]] || die "FQDN が違います: $got"
[[ $(jumpbox hostname --fqdn) == jumpbox.kubernetes.local ]] || die "jumpbox の FQDN が違います"

log "03: 資料のホスト名の設定と hosts の追記がそのまま通る"
jumpbox 'set -e
while read IP FQDN HOST SUBNET; do
  CMD="sed -i '"'"'s/^127.0.1.1.*/127.0.1.1\t${FQDN} ${HOST}/'"'"' /etc/hosts"
  ssh -n root@${IP} "$CMD"
  ssh -n root@${IP} hostnamectl set-hostname ${HOST}
  ssh -n root@${IP} systemctl restart systemd-hostnamed
done < machines.txt
echo "" > hosts
echo "# Kubernetes The Hard Way" >> hosts
while read IP FQDN HOST SUBNET; do
  echo "${IP} ${FQDN} ${HOST}" >> hosts
done < machines.txt
cat hosts >> /etc/hosts
while read IP FQDN HOST SUBNET; do
  scp hosts root@${HOST}:~/
  ssh -n root@${HOST} "cat hosts >> /etc/hosts"
done < machines.txt
for host in server node-0 node-1; do ssh -n root@${host} hostname; done'

log "止めて起動し直しても、追記した /etc/hosts とホスト名が残る"
api POST /kthw/stop
expect 200
wait_phase stopped 180
api POST /kthw/start
expect 200
wait_phase running 60
wait_ready
got=$(jumpbox 'grep -c "Kubernetes The Hard Way" /etc/hosts; ssh -n root@node-1 "grep -c \"Kubernetes The Hard Way\" /etc/hosts; hostname --fqdn"')
[[ $got == $'1\n1\nnode-1.kubernetes.local' ]] || die "再起動のあとの /etc/hosts かホスト名が違います: $got"

log "02〜12: 資料のコマンドを通しで動かす (scripts/kthw-run.sh)"
scp -i "$SSH_KEY" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR \
  "$(dirname "$0")/kthw-run.sh" "root@$JUMPBOX:kthw-run.sh"
if ! jumpbox bash kthw-run.sh 2>&1 | tee "$LOG_DIR/kthw-run.log"; then
  for h in server node-0 node-1; do
    jumpbox "ssh -n root@$h 'journalctl --no-pager -n 200 -u etcd -u kube-apiserver -u kube-controller-manager -u kube-scheduler -u containerd -u kubelet -u kube-proxy'" \
      >"$LOG_DIR/kthw-$h-journal.txt" 2>&1 || true
  done
  die "資料のコマンドが途中で失敗しました (e2e-logs/kthw-run.log)"
fi

# wait_op は章のスナップショットを取る・戻す操作が終わるのを待つ
wait_op() {
  local op
  for _ in $(seq 1 600); do
    api GET /kthw
    expect 200
    op=$(jq -r '.env.operation // ""' <<<"$BODY")
    if [[ -z $op ]]; then
      [[ $(jq -r '.env.operationError // ""' <<<"$BODY") == "" ]] || die "失敗しました: $(jq -r .env.operationError <<<"$BODY")"
      return 0
    fi
    sleep 1
  done
  die "600s 待っても終わりません ($op)"
}

# wait_kube は jumpbox の kubectl (資料の 10 で設定したもの) で、2 台が Ready になるのを待つ
wait_kube() {
  local start=$SECONDS
  until [[ $(jumpbox 'kubectl get nodes --no-headers 2>/dev/null' | grep -c ' Ready ') == 2 ]]; do
    (( SECONDS - start < 300 )) || die "300s 待っても 2 台が Ready になりません"
    sleep 5
  done
  log "2 台が Ready ($((SECONDS - start))s)"
}

log "章の終わりのスナップショット: 12 の終わりを保存する"
start=$SECONDS
api POST /kthw/snapshots '{"chapter":"12"}'
expect 202
api POST /kthw/snapshots '{"chapter":"11"}'
expect 409
wait_op
log "保存しました ($((SECONDS - start))s)"
api GET /kthw/snapshots
expect 200
[[ $(jq -r '[.[].chapter] | join(",")' <<<"$BODY") == 12 ]] || die "スナップショットの一覧が違います: $BODY"
[[ $(phase) == running ]] || die "保存したあとに動いていません"
wait_ready
wait_kube

log "12 で作ったもの (Secret と nginx) を消してから、12 の終わりに戻すと元に戻る"
jumpbox 'kubectl delete secret kubernetes-the-hard-way && kubectl delete deployment nginx && kubectl delete svc nginx' | sed 's/^/    /'
start=$SECONDS
api POST /kthw/snapshots/12/restore
expect 202
wait_op
log "戻しました ($((SECONDS - start))s)"
[[ $(phase) == running ]] || die "戻したあとに動いていません"
wait_ready
wait_kube
jumpbox 'kubectl get secret kubernetes-the-hard-way && kubectl get deployment nginx && kubectl get svc nginx' | sed 's/^/    /' \
  || die "戻したのに 12 で作ったものがありません"
# etcd の中身も 12 のとき (暗号化された Secret) に戻っている
jumpbox "ssh root@server 'etcdctl get /registry/secrets/default/kubernetes-the-hard-way | hexdump -C'" | grep aescbc >/dev/null \
  || die "戻した etcd に暗号化された Secret がありません"

api DELETE /kthw/snapshots/12
expect 204
api GET /kthw/snapshots
expect 200
[[ $(jq length <<<"$BODY") == 0 ]] || die "スナップショットが消えていません: $BODY"
api POST /kthw/snapshots '{"chapter":"05"}'
expect 202
wait_op

log "VM の一覧に 4 台が出る"
api GET /vms
expect 200
[[ $(jq '[.[] | select(.role == "kthw")] | length' <<<"$BODY") == 4 ]] || die "VM の一覧に 4 台がありません"

log "削除"
api DELETE /kthw
expect 204
api GET /kthw
expect 200
[[ $(jq -r .env <<<"$BODY") == null ]] || die "消えていません"
for h in "${HOSTS[@]}"; do
  [[ ! -e $NIWAKUBE_DIR/vms/kthw-$h ]] || die "kthw-$h のディレクトリが残っています"
done
[[ ! -e $NIWAKUBE_DIR/kthw/id_ed25519 ]] || die "鍵が残っています"
[[ ! -e $NIWAKUBE_DIR/kthw/snapshots ]] || die "章のスナップショットが残っています"

log "すべて成功しました"
