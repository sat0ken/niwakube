# 後片付け

Namespace `o11y` を消すと、podinfo・loadgen と、ServiceMonitor・PrometheusRule も一緒に消えます。

```bash
kubectl delete namespace o11y --wait=true
```

ターミナルに作ったスクリプトも、要らなければ消します。

```bash
rm -f ~/bin/promql ~/bin/logql ~/bin/alerts
```

kube-prometheus-stack と Loki + Alloy は、クラスタの画面のアドオンの欄の「外す」で外せます。
入れたままにしておくと、ほかの練習やハンズオンでもクラスタの様子を見るのに使えます (合わせて約 2.8 GiB のメモリを使います)。

## 次の一歩

- Grafana で、podinfo の RED (リクエストの数・エラーの割合・p95) を並べたダッシュボードを作ってみる
- Alertmanager の設定で、アラートを Slack などに通知してみる
- `rate` や `histogram_quantile` などの PromQL の関数を、[Prometheus のドキュメント](https://prometheus.io/docs/prometheus/latest/querying/basics/) で調べる
- LogQL の `| logfmt`・`| line_format` などを、[Loki のドキュメント](https://grafana.com/docs/loki/latest/query/) で調べる
