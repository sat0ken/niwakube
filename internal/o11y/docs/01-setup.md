# 準備

## アドオンを入れる

右のターミナルの上の「使うアドオン」から、**kube-prometheus-stack** と **Loki + Alloy** を入れます (クラスタの画面のアドオンの欄からでも同じです)。
入るまで数分かかります。kube-prometheus-stack を先に入れてから Loki + Alloy を入れると、Grafana に Loki のデータソースが自動で足されます。

入ったら、Pod が動いていることを確かめます。

```bash
kubectl -n monitoring get pods
kubectl -n logging get pods
```

`monitoring` には Prometheus (`prometheus-kps-prometheus-0`)、Alertmanager、Grafana、node-exporter、kube-state-metrics、
`logging` には Loki (`loki-0`) と Alloy が並びます。Prometheus と Loki の準備ができるまで待ちます。

```bash
kubectl -n monitoring rollout status statefulset/prometheus-kps-prometheus --timeout=600s
kubectl -n logging rollout status statefulset/loki --timeout=600s
kubectl -n logging rollout status deployment/alloy --timeout=600s
```

## ターミナルから問い合わせる道具を作る

Prometheus・Loki・Alertmanager には HTTP の API があります。このハンズオンでは、API サーバーの **Service プロキシ**
(`kubectl get --raw /api/v1/namespaces/<NS>/services/<Service>:<ポート>/proxy/...`) を通して問い合わせます。
ポートフォワードをしなくても、`kubectl` が使えればクラスタの中の Service に届きます。

毎回長い URL を打たなくて済むように、小さなスクリプトを 3 つ `~/bin` に作ります。

```bash
mkdir -p ~/bin

# promql: PromQL で Prometheus に問い合わせ、「ラベル => 値」を 1 行ずつ出す
cat > ~/bin/promql <<'SCRIPT'
#!/bin/bash
q=$(jq -rn --arg q "$1" '$q | @uri')
kubectl get --raw "/api/v1/namespaces/monitoring/services/http:kps-prometheus:9090/proxy/api/v1/query?query=$q" |
  jq -r '.data.result[] | "\(.metric | to_entries | map("\(.key)=\(.value)") | join(" ")) => \(.value[1])"'
SCRIPT

# logql: LogQL で Loki に問い合わせる。ログなら直近 10 分を新しい順に (2 つ目の引数で件数。既定 20)、数を数える式なら最新の値を出す
cat > ~/bin/logql <<'SCRIPT'
#!/bin/bash
q=$(jq -rn --arg q "$1" '$q | @uri')
kubectl get --raw "/api/v1/namespaces/logging/services/http:loki:3100/proxy/loki/api/v1/query_range?query=$q&limit=${2:-20}&since=10m" |
  jq -r 'if .data.resultType == "streams" then
      [.data.result[] | .stream as $s | .values[] | {t: .[0], line: "\($s.pod // "-") \(.[1])"}] | sort_by(.t) | reverse | .[].line
    else
      .data.result[] | "\(.metric | to_entries | map("\(.key)=\(.value)") | join(" ")) => \(.values[-1][1])"
    end'
SCRIPT

# alerts: Prometheus のアラート (pending / firing) を出す。引数を付けると、その Namespace のものだけ
cat > ~/bin/alerts <<'SCRIPT'
#!/bin/bash
kubectl get --raw /api/v1/namespaces/monitoring/services/http:kps-prometheus:9090/proxy/api/v1/alerts |
  jq -r --arg ns "${1:-}" '.data.alerts[] | select($ns == "" or .labels.namespace == $ns) |
    "\(.state)\t\(.labels.alertname)\t\(.labels.namespace // "-")\t\(.labels.pod // "-")"'
SCRIPT

chmod +x ~/bin/promql ~/bin/logql ~/bin/alerts
```

動くか試します。`up` は、Prometheus が集めに行っている先 (ターゲット) ごとに、集められれば 1、集められなければ 0 になるメトリクスです。

```bash
promql 'count by (job) (up)'
logql '{namespace="kube-system"}' 3
```

`job=kube-state-metrics => 1` や `job=node-exporter => 3` のような行と、kube-system の Pod のログが 3 行出れば準備はできています。

## Grafana を開く

Grafana は画面で同じことができる道具です。クラスタの画面のアドオンの欄に Grafana の URL (LoadBalancer の IP) が出ます。
ユーザーは `admin`、パスワードは次のコマンドで取れます。

```bash
kubectl -n monitoring get secret grafana -o jsonpath='{.data.admin-password}' | base64 -d; echo
```

このハンズオンのクエリは、Grafana の左のメニューの **Explore** でデータソース (Prometheus か Loki) を選んで貼っても、同じ結果になります。
グラフで見たいときは Grafana を使ってください。
