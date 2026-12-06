# 障害を起こして追いかける

わざと 3 つの障害を起こし、アラート・メトリクス・ログで原因まで追いかけます。
実際の障害でも、「アラートで気づく → メトリクスで範囲と時刻を絞る → ログで原因を見る」の順に調べるのが基本です。

## 障害 1: エラーが増える

`loadgen` を `ERROR=1` にして、podinfo の `/status/500` (いつも 500 を返す) にもアクセスさせます。
これでリクエストの半分がエラーになります。

```bash
kubectl -n o11y set env deployment/loadgen ERROR=1
kubectl -n o11y rollout status deployment/loadgen --timeout=300s
```

**アラートで気づく**: 1〜2 分で PodinfoHighErrorRate が pending になり、さらに 1 分 (`for`) たつと firing になります。

```bash
until alerts o11y | grep -P '^firing\tPodinfoHighErrorRate' >/dev/null; do alerts o11y; echo "まだです…"; sleep 15; done
alerts o11y
```

**メトリクスで絞る**: ステータスコードごとのリクエストの数を見ると、500 が増えているのが分かります。

```bash
promql 'sum by (status) (rate(http_requests_total{namespace="o11y"}[2m]))'
```

どこで 500 が返っているかは、ヒストグラムの `path` のラベルで分かります (podinfo は URL ではなく、ルートの名前を入れます。`/status/500` なら `status` です)。

```bash
promql 'sum by (path, status) (rate(http_request_duration_seconds_count{namespace="o11y", status=~"5.."}[2m]))'
```

**ログで原因を見る**: そのパスへのリクエストのログを出すと、どこから (`remote`)、何で (`user-agent`) アクセスされているかが分かります。

```bash
logql '{namespace="o11y", container="podinfo"} | json | uri="/status/500"' 3
logql 'sum(count_over_time({namespace="o11y", container="podinfo"} | json | uri="/status/500" [1m]))'
```

`user-agent` が `curl/...` で、`remote` に出る IP が `loadgen` の Pod の IP (`kubectl -n o11y get pods -o wide` で分かります) なので、`loadgen` が原因だと分かりました。元に戻します。

```bash
kubectl -n o11y set env deployment/loadgen ERROR=0
kubectl -n o11y rollout status deployment/loadgen --timeout=300s
```

エラーの割合が下がると、数分でアラートは消えます (`alerts o11y` で確かめられます)。

## 障害 2: プロセスが落ちる

podinfo の `/panic` は、プロセスを終了コード 255 で終わらせます。`loadgen` から 1 回アクセスして、podinfo を 1 つ落とします
(接続が切れるので `curl` はエラーになりますが、それで正しい動きです)。

```bash
kubectl -n o11y exec deployment/loadgen -- curl -s http://podinfo:9898/panic || true
```

Kubernetes がコンテナを起動し直すので、Pod は動き続けます。`RESTARTS` が 1 になった Pod があるはずです。

```bash
kubectl -n o11y get pods -l app=podinfo
```

**アラートで気づく**: kube-state-metrics の再起動の回数が増えたので、PodinfoRestarted が firing になります (`for` が無いので、1〜2 分で出ます)。

```bash
until alerts o11y | grep -P '^firing\tPodinfoRestarted' >/dev/null; do echo "まだです…"; sleep 15; done
alerts o11y
```

**メトリクスで絞る**: どの Pod のどのコンテナが、何回再起動したかを見ます。

```bash
promql 'kube_pod_container_status_restarts_total{namespace="o11y"} > 0'
```

**ログで原因を見る**: コンテナが起動し直すと、`kubectl logs` で見えるのは新しいコンテナのログだけです (前のものは `--previous` で 1 つ前まで)。
Loki には落ちる前のログも残っているので、落ちる直前のログを探せます。

```bash
logql '{namespace="o11y", container="podinfo"} |= "Panic command received"' 3
```

`Panic command received` のログがあり、`/panic` へのアクセスで落ちたことが分かります。

## 障害 3: メモリが足りなくなる (OOMKilled)

メモリの上限 (`limits.memory`) を超えたコンテナは、カーネルに止められます (OOMKilled)。
podinfo の `--stress-memory=256` (起動時に 256 MB を読み込む) を、上限 64Mi で動かしてみます。

```bash
kubectl apply -n o11y -f - <<'YAML'
apiVersion: apps/v1
kind: Deployment
metadata:
  name: hungry
spec:
  replicas: 1
  selector:
    matchLabels: {app: hungry}
  template:
    metadata:
      labels: {app: hungry}
    spec:
      securityContext: {runAsNonRoot: true, runAsUser: 65534, seccompProfile: {type: RuntimeDefault}}
      containers:
        - name: hungry
          image: ghcr.io/stefanprodan/podinfo:6.16.0
          command: ["./podinfo", "--port=9898", "--stress-memory=256"]
          resources:
            requests: {cpu: 10m, memory: 32Mi}
            limits: {memory: 64Mi}
          securityContext: {allowPrivilegeEscalation: false, capabilities: {drop: [ALL]}}
YAML
```

起動するたびに止められるので、Pod は `CrashLoopBackOff` になります。前のコンテナが止まった理由が `OOMKilled` になるまで待ちます。

```bash
until [ "$(kubectl -n o11y get pods -l app=hungry -o jsonpath='{.items[0].status.containerStatuses[0].lastState.terminated.reason}')" = OOMKilled ]; do echo "まだです…"; sleep 5; done
kubectl -n o11y get pods -l app=hungry
```

**メトリクスで確かめる**: kube-state-metrics は、コンテナが前に止まった理由もメトリクスにしています。
PodinfoRestarted も、`hungry` の Pod について firing になります。

```bash
until promql 'kube_pod_container_status_last_terminated_reason{namespace="o11y", reason="OOMKilled"}' | grep hungry >/dev/null; do echo "まだです…"; sleep 15; done
promql 'kube_pod_container_status_last_terminated_reason{namespace="o11y", reason="OOMKilled"}'
```

`kubectl describe` でも、`Last State: Terminated` の `Reason: OOMKilled` と、`Limits` の `memory: 64Mi` が見られます。

```bash
kubectl -n o11y describe pods -l app=hungry | grep -A3 -E 'Last State|Limits'
```

上限を上げるか、使うメモリを減らすと直ります。ここでは消しておきます。

```bash
kubectl -n o11y delete deployment hungry
```
