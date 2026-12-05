# 認証のための Kubernetes 設定ファイルの生成

このラボでは、[Kubernetes クライアント設定ファイル](https://kubernetes.io/docs/concepts/configuration/organize-cluster-access-kubeconfig/)を生成します。これは一般に kubeconfig と呼ばれ、Kubernetes クライアントが Kubernetes API Server に接続して認証を行うための設定を記述したファイルです。

## クライアント認証の設定

このセクションでは、`kubelet` と `admin` ユーザー用の kubeconfig ファイルを生成します。

### kubelet の Kubernetes 設定ファイル

Kubelet 用の kubeconfig ファイルを生成するときは、Kubelet のノード名と一致するクライアント証明書を使う必要があります。これにより、Kubelet が Kubernetes の [Node Authorizer](https://kubernetes.io/docs/reference/access-authn-authz/node/) によって正しく認可されるようになります。

> 以下のコマンドは、[CA の用意と TLS 証明書の発行](04-certificate-authority.md)のラボで SSL 証明書を生成したときと同じディレクトリで実行する必要があります。

ワーカーノード `node-0` と `node-1` 用の kubeconfig ファイルを生成します。

```bash
for host in node-0 node-1; do
  kubectl config set-cluster kubernetes-the-hard-way \
    --certificate-authority=ca.crt \
    --embed-certs=true \
    --server=https://server.kubernetes.local:6443 \
    --kubeconfig=${host}.kubeconfig

  kubectl config set-credentials system:node:${host} \
    --client-certificate=${host}.crt \
    --client-key=${host}.key \
    --embed-certs=true \
    --kubeconfig=${host}.kubeconfig

  kubectl config set-context default \
    --cluster=kubernetes-the-hard-way \
    --user=system:node:${host} \
    --kubeconfig=${host}.kubeconfig

  kubectl config use-context default \
    --kubeconfig=${host}.kubeconfig
done
```

結果:

```text
node-0.kubeconfig
node-1.kubeconfig
```

### kube-proxy の Kubernetes 設定ファイル

`kube-proxy` サービス用の kubeconfig ファイルを生成します。

```bash
{
  kubectl config set-cluster kubernetes-the-hard-way \
    --certificate-authority=ca.crt \
    --embed-certs=true \
    --server=https://server.kubernetes.local:6443 \
    --kubeconfig=kube-proxy.kubeconfig

  kubectl config set-credentials system:kube-proxy \
    --client-certificate=kube-proxy.crt \
    --client-key=kube-proxy.key \
    --embed-certs=true \
    --kubeconfig=kube-proxy.kubeconfig

  kubectl config set-context default \
    --cluster=kubernetes-the-hard-way \
    --user=system:kube-proxy \
    --kubeconfig=kube-proxy.kubeconfig

  kubectl config use-context default \
    --kubeconfig=kube-proxy.kubeconfig
}
```

結果:

```text
kube-proxy.kubeconfig
```

### kube-controller-manager の Kubernetes 設定ファイル

`kube-controller-manager` サービス用の kubeconfig ファイルを生成します。

```bash
{
  kubectl config set-cluster kubernetes-the-hard-way \
    --certificate-authority=ca.crt \
    --embed-certs=true \
    --server=https://server.kubernetes.local:6443 \
    --kubeconfig=kube-controller-manager.kubeconfig

  kubectl config set-credentials system:kube-controller-manager \
    --client-certificate=kube-controller-manager.crt \
    --client-key=kube-controller-manager.key \
    --embed-certs=true \
    --kubeconfig=kube-controller-manager.kubeconfig

  kubectl config set-context default \
    --cluster=kubernetes-the-hard-way \
    --user=system:kube-controller-manager \
    --kubeconfig=kube-controller-manager.kubeconfig

  kubectl config use-context default \
    --kubeconfig=kube-controller-manager.kubeconfig
}
```

結果:

```text
kube-controller-manager.kubeconfig
```


### kube-scheduler の Kubernetes 設定ファイル

`kube-scheduler` サービス用の kubeconfig ファイルを生成します。

```bash
{
  kubectl config set-cluster kubernetes-the-hard-way \
    --certificate-authority=ca.crt \
    --embed-certs=true \
    --server=https://server.kubernetes.local:6443 \
    --kubeconfig=kube-scheduler.kubeconfig

  kubectl config set-credentials system:kube-scheduler \
    --client-certificate=kube-scheduler.crt \
    --client-key=kube-scheduler.key \
    --embed-certs=true \
    --kubeconfig=kube-scheduler.kubeconfig

  kubectl config set-context default \
    --cluster=kubernetes-the-hard-way \
    --user=system:kube-scheduler \
    --kubeconfig=kube-scheduler.kubeconfig

  kubectl config use-context default \
    --kubeconfig=kube-scheduler.kubeconfig
}
```

結果:

```text
kube-scheduler.kubeconfig
```

### admin の Kubernetes 設定ファイル

`admin` ユーザー用の kubeconfig ファイルを生成します。

```bash
{
  kubectl config set-cluster kubernetes-the-hard-way \
    --certificate-authority=ca.crt \
    --embed-certs=true \
    --server=https://127.0.0.1:6443 \
    --kubeconfig=admin.kubeconfig

  kubectl config set-credentials admin \
    --client-certificate=admin.crt \
    --client-key=admin.key \
    --embed-certs=true \
    --kubeconfig=admin.kubeconfig

  kubectl config set-context default \
    --cluster=kubernetes-the-hard-way \
    --user=admin \
    --kubeconfig=admin.kubeconfig

  kubectl config use-context default \
    --kubeconfig=admin.kubeconfig
}
```

結果:

```text
admin.kubeconfig
```

## Kubernetes 設定ファイルの配布

`kubelet` と `kube-proxy` の kubeconfig ファイルを `node-0` と `node-1` のマシンにコピーします。

```bash
for host in node-0 node-1; do
  ssh root@${host} "mkdir -p /var/lib/{kube-proxy,kubelet}"

  scp kube-proxy.kubeconfig \
    root@${host}:/var/lib/kube-proxy/kubeconfig \

  scp ${host}.kubeconfig \
    root@${host}:/var/lib/kubelet/kubeconfig
done
```

`kube-controller-manager` と `kube-scheduler` の kubeconfig ファイルを `server` マシンにコピーします。

```bash
scp admin.kubeconfig \
  kube-controller-manager.kubeconfig \
  kube-scheduler.kubeconfig \
  root@server:~/
```

次へ: [データ暗号化の設定と鍵の生成](06-data-encryption-keys.md)
