#!/usr/bin/env bash
# 可観測性のハンズオン (internal/o11y/docs) の ```bash のコマンドを、資料の順にそのまま動かす (E2E 用)。
# kube-prometheus-stack と Loki + Alloy を入れたクラスタで、01〜06 を通したあと、資料どおりの結果になったかを確かめ、07 で片付ける。
# 資料の until のループ (ターゲットが集まる、アラートが firing になる、OOMKilled になる、など) がそのまま確かめになる。
#
#   scripts/o11y-run.sh <kubeconfig>
#
# ターミナルと同じく、~/bin を PATH に入れて動かす (ホームは一時ディレクトリにする)。
set -euo pipefail

[[ $# == 1 ]] || { echo "usage: $0 <kubeconfig>" >&2; exit 2; }
DOCS=$(cd "$(dirname "$0")/../internal/o11y/docs" && pwd)
KUBECONFIG=$(realpath "$1")
HOME=$(mktemp -d)
PATH="$HOME/bin:$PATH"
export KUBECONFIG HOME PATH
trap 'rm -rf "$HOME"' EXIT
STEP_TIMEOUT=${STEP_TIMEOUT:-900}

chapter() { printf '\n\e[1;35m=== %s\e[0m\n' "$*"; }
die() { printf '\e[1;31mFAIL: %s\e[0m\n' "$*" >&2; exit 1; }

# diag は失敗したときの手がかり (Namespace で絞らないアラートと、o11y の Pod) を出す
diag() {
  echo "----- alerts (すべて)"
  alerts 2>&1 || true
  echo "----- pods (o11y)"
  kubectl -n o11y get pods -o wide 2>&1 || true
}

# run_chapter は章のファイルの ```bash のコードブロックを 1 つずつ、上から順に bash で動かす。
# until のループが終わらないときに止まらないよう、1 つのブロックは STEP_TIMEOUT 秒まで
run_chapter() {
  local file=$DOCS/$1 n=0 block
  chapter "$(head -1 "$file" | sed 's/^# //') ($1)"
  while IFS= read -r -d '' block; do
    n=$((n + 1))
    printf '\e[1;36m--- %s #%d\e[0m\n%s' "$1" "$n" "$block"
    start=$SECONDS
    timeout "$STEP_TIMEOUT" bash -euo pipefail -c "$block" || { rc=$?; diag; die "$1 のコマンド #$n が失敗しました (終了コード $rc)"; }
    printf '\e[2m(%ds)\e[0m\n' $((SECONDS - start))
  done < <(awk '
    !inb && $0 == "```bash" { inb = 1; buf = ""; next }
    inb && $0 == "```" { inb = 0; printf "%s%c", buf, 0; next }
    inb { buf = buf $0 "\n" }
  ' "$file")
  (( n > 0 )) || die "$1 にコマンドがありません"
}

# loki_count は LogQL の数える式の、直近 1 時間の最新の値 (資料の logql は直近 10 分なので、終わってから確かめる用)
loki_count() {
  local q
  q=$(jq -rn --arg q "$1" '$q | @uri')
  kubectl get --raw "/api/v1/namespaces/logging/services/http:loki:3100/proxy/loki/api/v1/query_range?query=$q&since=1h&step=60" |
    jq -r '[.data.result[] | .values[-1][1] | tonumber] | add // 0'
}

for f in 01-setup.md 02-metrics.md 03-app-metrics.md 04-logs.md 05-alerts.md 06-incidents.md; do
  run_chapter "$f"
done

chapter "資料どおりの結果になったか"
[[ $(promql 'sum(up{namespace="o11y", job="podinfo"})' | sed 's/.*=> //') == 2 ]] || die "podinfo の 2 つのターゲットが集まっていません"
echo "podinfo のターゲット: 2"
[[ -n $(logql '{namespace="o11y", container="podinfo"} | json | uri="/"' 1) ]] || die "podinfo のリクエストのログが Loki にありません"
echo "podinfo のリクエストのログ: あり"
n=$(loki_count 'sum(count_over_time({namespace="o11y", container="podinfo"} | json | uri="/status/500" [1h]))')
(( ${n%.*} > 0 )) || die "/status/500 へのリクエストのログがありません"
echo "/status/500 のログ: $n 行"
n=$(loki_count 'sum(count_over_time({namespace="o11y", container="podinfo"} |= "Panic command received" [1h]))')
(( ${n%.*} > 0 )) || die "落ちる前のログ (Panic command received) が Loki にありません"
echo "Panic command received のログ: $n 行"
[[ -n $(promql 'kube_pod_container_status_restarts_total{namespace="o11y", container="podinfo"} > 0') ]] || die "podinfo の再起動がメトリクスに出ていません"
echo "podinfo の再起動: メトリクスにあり"
kubectl get --raw /api/v1/namespaces/monitoring/services/http:kps-alertmanager:9093/proxy/api/v2/alerts |
  jq -e 'any(.[]; .labels.alertname == "Watchdog")' >/dev/null || die "Alertmanager に Watchdog が届いていません"
echo "Alertmanager: Watchdog が届いている"

run_chapter 07-cleanup.md
kubectl get namespace o11y >/dev/null 2>&1 && die "Namespace o11y が消えていません"
[[ ! -e $HOME/bin/promql ]] || die "ホームの bin/promql が消えていません"
chapter "可観測性のハンズオン: OK"
