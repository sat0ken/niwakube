# ログを見る

クラスタの全 Pod のログは、Alloy が集めて Loki に送っています。LogQL (Loki のクエリ言語) で検索します。

## ラベルでログを選ぶ

LogQL は、まず `{...}` の中のラベルで「どの Pod のログか」を選びます。Alloy は `namespace`・`pod`・`container`・`node` のラベルを付けています。
podinfo のログを新しい順に 5 行出します。

```bash
logql '{namespace="o11y", container="podinfo"}' 5
```

podinfo は `--level=debug` なので、リクエストごとに JSON の 1 行を書きます (`"uri":"/"` などが入っています)。

## 文字列で絞り込む

`|=` で、その文字列を含む行だけにします (`!=` は含まない行、`|~` は正規表現)。リクエストのログ (`request started`) だけを出します。

```bash
logql '{namespace="o11y", container="podinfo"} |= "request started"' 3
```

起動したときのログなど、リクエスト以外のログは、`request started` を含まない行を選ぶと見られます。

```bash
logql '{namespace="o11y", container="podinfo"} != "request started"' 5
```

## JSON を分解して絞り込む

`| json` を付けると、JSON の行の項目がラベルとして使えるようになります。`uri` が `/` の行だけを出します。

```bash
logql '{namespace="o11y", container="podinfo"} | json | uri="/"' 3
```

## ログから数を数える

`count_over_time(...[5m])` は、直近 5 分のログの行数です。Pod ごとに数えると、2 つの podinfo にアクセスが分かれているのが分かります。

```bash
logql 'sum by (pod) (count_over_time({namespace="o11y", container="podinfo"} | json | uri="/" [5m]))'
```

ログの数をメトリクスのように扱えるので、「エラーのログが 1 分に何回出たか」なども調べられます。

## Grafana で見る

Grafana の **Explore** でデータソース **Loki** を選び、上と同じ式を貼ると、ログの一覧と件数のグラフが出ます。
**Label browser** から `namespace` や `pod` を選んで式を組み立てることもできます。
