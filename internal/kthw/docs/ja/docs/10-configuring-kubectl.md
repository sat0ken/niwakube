# リモートアクセス用の kubectl の設定

このラボでは、`admin` ユーザーの認証情報をもとに、`kubectl` コマンドラインツール用の kubeconfig ファイルを生成します。

> このラボのコマンドは `jumpbox` マシンで実行してください。

## admin 用の Kubernetes 設定ファイル

kubeconfig にはそれぞれ、接続先となる Kubernetes API Server が必要です。

以前のラボで設定した `/etc/hosts` の DNS エントリにより、`server.kubernetes.local` に ping できるはずです。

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

`admin` ユーザーとして認証するための kubeconfig ファイルを生成します:

```bash
{
  kubectl config set-cluster kubernetes-the-hard-way \
    --certificate-authority=ca.crt \
    --embed-certs=true \
    --server=https://server.kubernetes.local:6443

  kubectl config set-credentials admin \
    --client-certificate=admin.crt \
    --client-key=admin.key

  kubectl config set-context kubernetes-the-hard-way \
    --cluster=kubernetes-the-hard-way \
    --user=admin

  kubectl config use-context kubernetes-the-hard-way
}
```
上記のコマンドを実行すると、`kubectl` コマンドラインツールが使うデフォルトの場所 `~/.kube/config` に kubeconfig ファイルが作成されます。これにより、設定ファイルを指定しなくても `kubectl` コマンドを実行できるようになります。


## 動作確認

リモートの Kubernetes クラスターのバージョンを確認します:

```bash
kubectl version
```

```text
Client Version: v1.32.3
Kustomize Version: v5.5.0
Server Version: v1.32.3
```

リモートの Kubernetes クラスターのノードを一覧表示します:

```bash
kubectl get nodes
```

```
NAME     STATUS   ROLES    AGE    VERSION
node-0   Ready    <none>   10m   v1.32.3
node-1   Ready    <none>   10m   v1.32.3
```

次へ: [Pod のネットワークルートの設定](11-pod-network-routes.md)
