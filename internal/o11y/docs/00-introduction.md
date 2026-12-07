# はじめに

このハンズオンでは、niwakube のクラスタに **メトリクス (Prometheus)**、**ログ (Loki)**、**アラート (Alertmanager)** を入れ、
サンプルのアプリを監視して、わざと起こした障害を 3 つの道具で追いかけます。教材は niwakube のオリジナルです。

## できるようになること

- PromQL でクラスタとアプリのメトリクスを調べる
- ServiceMonitor でアプリのメトリクスを Prometheus に集める
- LogQL で Pod のログを検索し、ログから数を数える
- PrometheusRule でアラートを作り、Alertmanager に届くのを確かめる
- エラーの増加・プロセスの異常終了・メモリ不足 (OOMKilled) を、メトリクス・ログ・アラートで見つける

## 全体の構成

```text
                 ┌──────────── クラスタ ────────────┐
 ターミナル ──→  │  Namespace o11y                   │
 (kubectl)       │    podinfo (アプリ) ── /metrics ──┼──→ Prometheus ──→ Alertmanager
                 │    loadgen (アクセスを送る)       │        │
                 │                                   │        └──→ Grafana (画面)
                 │  全 Pod のログ ── Alloy ──────────┼──→ Loki ───┘
                 └───────────────────────────────────┘
```

- **Prometheus** はメトリクス (数値の時系列) を集めてためます。node-exporter (ノード) と kube-state-metrics (Kubernetes のオブジェクト) も一緒に入ります
- **Alertmanager** は Prometheus が出したアラートを受け取り、まとめて通知します
- **Alloy** は全 Pod のログを集めて **Loki** に送り、Loki はログをためて検索できるようにします
- **Grafana** は Prometheus と Loki のデータを画面で見るための道具です

サンプルのアプリには [podinfo](https://github.com/stefanprodan/podinfo) (Apache-2.0) を使います。
リクエストの数と所要時間をメトリクスで出し、`/status/500` でエラーを返したり、`/panic` でプロセスを終了したりできるので、障害の練習に向いています。

## 必要なもの

- niwakube のクラスタ 1 つ (k3s・kubeadm・Talos のどれでも)。ワーカーには 4 GiB 以上のメモリがあると安心です
- アドオンの **kube-prometheus-stack** (約 2 GiB) と **Loki + Alloy** (約 768 MiB)。次の章で入れます

コマンドは右のターミナルで実行します。コマンドの「ターミナルに貼る」で右に貼り、Enter で実行します。
ターミナルの `kubectl` は、このクラスタにつながっています。
