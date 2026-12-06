# アラートを作る

Prometheus は、PromQL の式が条件を満たし続けたらアラートを出し、Alertmanager に送ります。
アラートの式は **PrometheusRule** (Prometheus Operator のカスタムリソース) で足します。

## アラートの状態

アラートには 3 つの状態があります。

- **inactive**: 式が条件を満たしていない
- **pending**: 式が条件を満たしたが、まだ `for` の時間がたっていない
- **firing**: `for` の時間のあいだ条件を満たし続けた。Alertmanager に送られる

`for` があるので、一瞬だけの値の跳ね上がりではアラートになりません。

kube-prometheus-stack は、よく使うアラート (ノードのディスクが足りない、Pod が再起動を繰り返す、など) を最初から入れています。
いま出ているアラートを見てみます。

```bash
alerts
```

`Watchdog` は「アラートの仕組みが動いている」ことを示すために、いつも firing になっているアラートです。

## podinfo のアラートを足す

2 つのアラートを足します。

- **PodinfoHighErrorRate**: podinfo の 5xx のレスポンスの割合が、1 分のあいだ 10% を超えている
- **PodinfoRestarted**: o11y の Pod のコンテナが、直近 5 分に再起動した (kube-state-metrics のメトリクスを使います)

アラートには、式の結果のラベルがそのまま付きます。`sum(...)` はラベルをすべて落とすので、`sum by (namespace) (...)` にして
`namespace` のラベルを残しています (どの Namespace のアラートかが分かり、あとで Namespace ごとに通知先を分けることもできます)。

```bash
kubectl apply -n o11y -f - <<'YAML'
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: podinfo
spec:
  groups:
    - name: podinfo
      rules:
        - alert: PodinfoHighErrorRate
          expr: |
            sum by (namespace) (rate(http_requests_total{namespace="o11y", job="podinfo", status=~"5.."}[1m]))
              / sum by (namespace) (rate(http_requests_total{namespace="o11y", job="podinfo"}[1m])) > 0.1
          for: 1m
          labels:
            severity: warning
          annotations:
            summary: podinfo の 5xx のレスポンスが 10% を超えています
        - alert: PodinfoRestarted
          expr: increase(kube_pod_container_status_restarts_total{namespace="o11y"}[5m]) > 0
          labels:
            severity: warning
          annotations:
            summary: "{{ $labels.pod }} のコンテナ {{ $labels.container }} が再起動しました"
YAML
```

Prometheus が読み込むまで少しかかります。ルールの一覧に `podinfo` のグループが出るまで待ちます。

```bash
until kubectl get --raw /api/v1/namespaces/monitoring/services/http:kps-prometheus:9090/proxy/api/v1/rules |
    jq -e '.data.groups[] | select(.name == "podinfo")' >/dev/null; do echo "まだです…"; sleep 10; done
kubectl get --raw /api/v1/namespaces/monitoring/services/http:kps-prometheus:9090/proxy/api/v1/rules |
  jq -r '.data.groups[] | select(.name == "podinfo") | .rules[] | "\(.name)\t\(.state)\t\(.query)"'
```

どちらも `inactive` (まだ条件を満たしていない) です。アラートの式の値は、そのまま PromQL で確かめられます。
いまは 5xx が 0 なので、割合は 0 になります。

```bash
promql 'sum by (namespace) (rate(http_requests_total{namespace="o11y", job="podinfo", status=~"5.."}[1m])) / sum by (namespace) (rate(http_requests_total{namespace="o11y", job="podinfo"}[1m]))'
```

(5xx の時系列がまだ無いので、何も出なくても正しい状態です。)

## Alertmanager

firing になったアラートは Alertmanager に届きます。Alertmanager は、同じようなアラートをまとめたり、決まった時間は黙らせたり (silence) して、
メールや Slack などに通知します (このハンズオンでは通知先は設定しません)。いま Alertmanager が受け取っているアラートを見ます。

```bash
kubectl get --raw /api/v1/namespaces/monitoring/services/http:kps-alertmanager:9093/proxy/api/v2/alerts |
  jq -r '.[] | "\(.status.state)\t\(.labels.alertname)\t\(.labels.namespace // "-")"'
```

Grafana の **Alerting** → **Alert rules** でも、Prometheus のアラートの一覧と状態が見られます。
