# アプリのメトリクスを集める

サンプルのアプリ (podinfo) を動かし、アプリが出すメトリクスを Prometheus に集めます。

## アプリを動かす

Namespace `o11y` に、podinfo を 2 つと、podinfo にアクセスを送り続ける `loadgen` を作ります。
podinfo は `/metrics` でメトリクスを出し、`--level=debug` でリクエストごとにログを書きます。
`loadgen` は podinfo のイメージに入っている `curl` で、0.5 秒ごとに `/` にアクセスします
(環境変数 `ERROR=1` にすると `/status/500` にもアクセスします。あとの章で使います)。

```bash
kubectl create namespace o11y
kubectl apply -n o11y -f - <<'YAML'
apiVersion: apps/v1
kind: Deployment
metadata:
  name: podinfo
spec:
  replicas: 2
  selector:
    matchLabels: {app: podinfo}
  template:
    metadata:
      labels: {app: podinfo}
    spec:
      securityContext: {runAsNonRoot: true, runAsUser: 65534, seccompProfile: {type: RuntimeDefault}}
      containers:
        - name: podinfo
          image: ghcr.io/stefanprodan/podinfo:6.16.0
          command: ["./podinfo", "--port=9898", "--level=debug"]
          ports:
            - {name: http, containerPort: 9898}
          resources:
            requests: {cpu: 10m, memory: 32Mi}
            limits: {memory: 128Mi}
          securityContext: {allowPrivilegeEscalation: false, capabilities: {drop: [ALL]}}
---
apiVersion: v1
kind: Service
metadata:
  name: podinfo
  labels: {app: podinfo}
spec:
  selector: {app: podinfo}
  ports:
    - {name: http, port: 9898}
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: loadgen
spec:
  replicas: 1
  selector:
    matchLabels: {app: loadgen}
  template:
    metadata:
      labels: {app: loadgen}
    spec:
      securityContext: {runAsNonRoot: true, runAsUser: 65534, seccompProfile: {type: RuntimeDefault}}
      containers:
        - name: loadgen
          image: ghcr.io/stefanprodan/podinfo:6.16.0
          command:
            - sh
            - -c
            - |
              while true; do
                curl -s -o /dev/null http://podinfo:9898/
                if [ "${ERROR:-0}" = 1 ]; then curl -s -o /dev/null http://podinfo:9898/status/500; fi
                sleep 0.5
              done
          resources:
            requests: {cpu: 10m, memory: 16Mi}
            limits: {memory: 64Mi}
          securityContext: {allowPrivilegeEscalation: false, capabilities: {drop: [ALL]}}
YAML
kubectl -n o11y rollout status deployment/podinfo --timeout=300s
kubectl -n o11y rollout status deployment/loadgen --timeout=300s
```

`securityContext` は、root 以外のユーザーで動かし、余計な権限を持たせないための設定です
(Talos のように Pod Security の restricted の警告を出すクラスタでも、警告が出ないようにしています)。

podinfo が出しているメトリクスを、そのまま見てみます (Service プロキシで `/metrics` を開きます)。
リクエストの数のメトリクスは、podinfo が最初のリクエストを受けてから出てくるので、起動した直後は出るまで少し待ちます。

```bash
until kubectl get --raw /api/v1/namespaces/o11y/services/http:podinfo:9898/proxy/metrics | grep '^http_requests_total'; do echo "まだです…"; sleep 5; done
```

`http_requests_total{status="200"} 123` のように、ステータスコードごとのリクエストの数が出ます。

## ServiceMonitor で集める

Prometheus に「この Service の `/metrics` を集めて」と伝えるのが **ServiceMonitor** (Prometheus Operator のカスタムリソース) です。
ラベル `app: podinfo` の Service の、`http` という名前のポートを 15 秒ごとに集めます。

```bash
kubectl apply -n o11y -f - <<'YAML'
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata:
  name: podinfo
spec:
  selector:
    matchLabels: {app: podinfo}
  endpoints:
    - port: http
      interval: 15s
YAML
```

Prometheus が設定を読み込み直して集め始めるまで、1〜2 分かかります。2 つの podinfo が `up` (= 1) になるまで待ちます。

```bash
until [ "$(promql 'sum(up{namespace="o11y", job="podinfo"})' | sed 's/.*=> //')" = 2 ]; do echo "まだです…"; sleep 10; done
promql 'up{namespace="o11y", job="podinfo"}'
```

Prometheus は、集めたメトリクスに `namespace`・`pod`・`job` (Service の名前) などのラベルを足します。

## アプリのメトリクスを調べる

1 秒あたりのリクエストの数を、ステータスコードごとに出します。`loadgen` が 0.5 秒ごとに送っているので、合わせて 2 前後になります
(集め始めてすぐは、`rate` に必要な点が足りず何も出ないことがあります。そのときは 1 分ほど待ってもう一度)。

```bash
promql 'sum by (status) (rate(http_requests_total{namespace="o11y"}[2m]))'
```

所要時間はヒストグラム (`http_request_duration_seconds_bucket`) で出ています。`histogram_quantile` で、95% のリクエストが何秒以内に終わったか (p95) を出します。

```bash
promql 'histogram_quantile(0.95, sum by (le) (rate(http_request_duration_seconds_bucket{namespace="o11y"}[2m])))'
```

リクエストの数 (Rate)、エラー (Errors)、所要時間 (Duration) の 3 つは、アプリを見るときの基本で、まとめて RED と呼ばれます。
Grafana の Explore でこの 2 つの式を開くと、グラフで見られます。
