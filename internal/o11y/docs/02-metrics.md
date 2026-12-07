# クラスタのメトリクスを見る

Prometheus には、入れた時点でクラスタのメトリクスが集まっています。PromQL (Prometheus のクエリ言語) で調べてみます。

## メトリクスとラベル

メトリクスは「名前」と「ラベル」で 1 本の時系列が決まり、時刻ごとの値を持ちます。
例えば `node_memory_MemAvailable_bytes{instance="..."}` は、ノードごとの空きメモリ (バイト) です。

```bash
promql 'node_memory_MemAvailable_bytes'
```

式で計算もできます。ノードごとの空きメモリの割合 (0〜1) を出してみます。

```bash
promql 'node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes'
```

## Kubernetes のオブジェクトの状態 (kube-state-metrics)

kube-state-metrics は、Pod や Deployment の状態をメトリクスにします。Namespace ごとに、動いている Pod の数を数えます。

```bash
promql 'sum by (namespace) (kube_pod_status_phase{phase="Running"})'
```

`sum by (namespace)` は「namespace のラベルごとに足し合わせる」という意味です。`by` を付けなければ全部の合計になります。

## 増え続ける値は rate で見る (カウンター)

`container_cpu_usage_seconds_total` はコンテナが使った CPU の秒数で、ずっと増え続けます (カウンター)。
カウンターはそのままでは意味が分かりにくいので、`rate(...[5m])` で「直近 5 分の 1 秒あたりの増え方」にします。
CPU の秒数の増え方は、使っているコア数になります。

```bash
promql 'sum by (namespace) (rate(container_cpu_usage_seconds_total{container!=""}[5m]))'
```

メモリ (working set) を多く使っている Pod の上位 5 つも出してみます。

```bash
promql 'topk(5, sum by (namespace, pod) (container_memory_working_set_bytes{container!=""}))'
```

## Grafana のダッシュボード

kube-prometheus-stack は、よく使うダッシュボードも一緒に入れます。Grafana の **Dashboards** から、例えば次を開いてみてください。

- **Kubernetes / Compute Resources / Cluster**: Namespace ごとの CPU とメモリ
- **Kubernetes / Compute Resources / Namespace (Pods)**: Pod ごとの CPU とメモリ
- **Node Exporter / Nodes**: ノードの CPU・メモリ・ディスク・ネットワーク

パネルの右上のメニューから **Explore** を選ぶと、そのパネルの PromQL が見られます。
