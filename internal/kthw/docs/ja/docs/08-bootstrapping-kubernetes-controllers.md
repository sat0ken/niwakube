# Kubernetes コントロールプレーンのブートストラップ

このラボでは、Kubernetes のコントロールプレーンをブートストラップします。`server` マシンには、Kubernetes API Server、Scheduler、Controller Manager の各コンポーネントをインストールします。

## 前提条件

`jumpbox` に接続し、Kubernetes のバイナリと systemd のユニットファイルを `server` マシンにコピーします。

```bash
scp \
  downloads/controller/kube-apiserver \
  downloads/controller/kube-controller-manager \
  downloads/controller/kube-scheduler \
  downloads/client/kubectl \
  units/kube-apiserver.service \
  units/kube-controller-manager.service \
  units/kube-scheduler.service \
  configs/kube-scheduler.yaml \
  configs/kube-apiserver-to-kubelet.yaml \
  root@server:~/
```

このラボのコマンドは `server` マシン上で実行する必要があります。`ssh` コマンドで `server` マシンにログインします。例:

```bash
ssh root@server
```

## Kubernetes コントロールプレーンの構築

Kubernetes の設定ディレクトリを作成します。

```bash
mkdir -p /etc/kubernetes/config
```

### Kubernetes コントローラーのバイナリのインストール

Kubernetes のバイナリをインストールします。

```bash
{
  mv kube-apiserver \
    kube-controller-manager \
    kube-scheduler kubectl \
    /usr/local/bin/
}
```

### Kubernetes API Server の設定

```bash
{
  mkdir -p /var/lib/kubernetes/

  mv ca.crt ca.key \
    kube-api-server.key kube-api-server.crt \
    service-accounts.key service-accounts.crt \
    encryption-config.yaml \
    /var/lib/kubernetes/
}
```

systemd のユニットファイル `kube-apiserver.service` を作成します。

```bash
mv kube-apiserver.service \
  /etc/systemd/system/kube-apiserver.service
```

### Kubernetes Controller Manager の設定

`kube-controller-manager` の kubeconfig を所定の場所に移動します。

```bash
mv kube-controller-manager.kubeconfig /var/lib/kubernetes/
```

systemd のユニットファイル `kube-controller-manager.service` を作成します。

```bash
mv kube-controller-manager.service /etc/systemd/system/
```

### Kubernetes Scheduler の設定

`kube-scheduler` の kubeconfig を所定の場所に移動します。

```bash
mv kube-scheduler.kubeconfig /var/lib/kubernetes/
```

設定ファイル `kube-scheduler.yaml` を作成します。

```bash
mv kube-scheduler.yaml /etc/kubernetes/config/
```

systemd のユニットファイル `kube-scheduler.service` を作成します。

```bash
mv kube-scheduler.service /etc/systemd/system/
```

### コントローラーサービスの起動

```bash
{
  systemctl daemon-reload

  systemctl enable kube-apiserver \
    kube-controller-manager kube-scheduler

  systemctl start kube-apiserver \
    kube-controller-manager kube-scheduler
}
```

> Kubernetes API Server の初期化が完了するまで、最大 10 秒ほど待ってください。

コントロールプレーンの各コンポーネントが動作しているかどうかは、`systemctl` コマンドで確認できます。たとえば、`kube-apiserver` の初期化が完了して動作しているかを確認するには、次のコマンドを実行します。

```bash
systemctl is-active kube-apiserver
```

プロセスの追加情報やログメッセージを含む、より詳しい状態を確認するには、`systemctl status` コマンドを使います。

```bash
systemctl status kube-apiserver
```

エラーが発生した場合や、コントロールプレーンのいずれかのコンポーネントのログを見たい場合は、`journalctl` コマンドを使います。たとえば、`kube-apiserver` のログを表示するには、次のコマンドを実行します。

```bash
journalctl -u kube-apiserver
```

### 確認

この時点で、Kubernetes コントロールプレーンの各コンポーネントが起動して動作しているはずです。`kubectl` コマンドラインツールで確認します。

```bash
kubectl cluster-info \
  --kubeconfig admin.kubeconfig
```

```text
Kubernetes control plane is running at https://127.0.0.1:6443
```

## Kubelet の認可のための RBAC

このセクションでは、Kubernetes API Server が各ワーカーノード上の Kubelet API にアクセスできるように、RBAC の権限を設定します。Kubelet API へのアクセスは、メトリクスやログの取得、Pod 内でのコマンド実行に必要です。

> このチュートリアルでは、Kubelet の `--authorization-mode` フラグを `Webhook` に設定します。Webhook モードでは、認可の判定に [SubjectAccessReview](https://kubernetes.io/docs/reference/access-authn-authz/authorization/#checking-api-access) API を使います。

このセクションのコマンドはクラスター全体に影響するため、`server` マシン上で一度だけ実行すれば十分です。

```bash
ssh root@server
```

Kubelet API にアクセスし、Pod の管理に関わる一般的なタスクの大部分を実行する権限を持つ `system:kube-apiserver-to-kubelet` [ClusterRole](https://kubernetes.io/docs/reference/access-authn-authz/rbac/#role-and-clusterrole) を作成します。

```bash
kubectl apply -f kube-apiserver-to-kubelet.yaml \
  --kubeconfig admin.kubeconfig
```

### 確認

この時点で、Kubernetes コントロールプレーンは起動して動作しています。`jumpbox` マシンから次のコマンドを実行して、正しく動作していることを確認します。

Kubernetes のバージョン情報を取得する HTTP リクエストを送信します。

```bash
curl --cacert ca.crt \
  https://server.kubernetes.local:6443/version
```

```text
{
  "major": "1",
  "minor": "32",
  "gitVersion": "v1.32.3",
  "gitCommit": "32cc146f75aad04beaaa245a7157eb35063a9f99",
  "gitTreeState": "clean",
  "buildDate": "2025-03-11T19:52:21Z",
  "goVersion": "go1.23.6",
  "compiler": "gc",
  "platform": "linux/arm64"
}
```

次へ: [Kubernetes ワーカーノードのブートストラップ](09-bootstrapping-kubernetes-workers.md)
