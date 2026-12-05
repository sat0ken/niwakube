# Kubernetes ワーカーノードのブートストラップ

このラボでは、2 台の Kubernetes ワーカーノードをブートストラップします。インストールするコンポーネントは次のとおりです: [runc](https://github.com/opencontainers/runc)、[コンテナネットワーキングプラグイン](https://github.com/containernetworking/cni)、[containerd](https://github.com/containerd/containerd)、[kubelet](https://kubernetes.io/docs/reference/command-line-tools-reference/kubelet)、[kube-proxy](https://kubernetes.io/docs/concepts/cluster-administration/proxies)。

## 前提条件

このセクションのコマンドは `jumpbox` で実行してください。

Kubernetes のバイナリと systemd のユニットファイルを各ワーカーインスタンスにコピーします:

```bash
for HOST in node-0 node-1; do
  SUBNET=$(grep ${HOST} machines.txt | cut -d " " -f 4)
  sed "s|SUBNET|$SUBNET|g" \
    configs/10-bridge.conf > 10-bridge.conf

  sed "s|SUBNET|$SUBNET|g" \
    configs/kubelet-config.yaml > kubelet-config.yaml

  scp 10-bridge.conf kubelet-config.yaml \
  root@${HOST}:~/
done
```

```bash
for HOST in node-0 node-1; do
  scp \
    downloads/worker/* \
    downloads/client/kubectl \
    configs/99-loopback.conf \
    configs/containerd-config.toml \
    configs/kube-proxy-config.yaml \
    units/containerd.service \
    units/kubelet.service \
    units/kube-proxy.service \
    root@${HOST}:~/
done
```

```bash
for HOST in node-0 node-1; do
  scp \
    downloads/cni-plugins/* \
    root@${HOST}:~/cni-plugins/
done
```

次のセクションのコマンドは、各ワーカーインスタンス (`node-0`、`node-1`) で実行する必要があります。`ssh` コマンドでワーカーインスタンスにログインしてください。例:

```bash
ssh root@node-0
```

## Kubernetes ワーカーノードの用意

OS の依存パッケージをインストールします:

```bash
{
  apt-get update
  apt-get -y install socat conntrack ipset kmod
}
```

> socat バイナリは `kubectl port-forward` コマンドのサポートに必要です。

スワップの無効化

Kubernetes ではスワップメモリの利用は限定的にしかサポートされていません。スワップが絡むと、Pod のメモリ使用量を保証したり正確に把握したりすることが難しくなるためです。

スワップが無効になっているかを確認します:

```bash
swapon --show
```

出力が空であれば、スワップは無効になっています。スワップが有効な場合は、次のコマンドを実行してすぐに無効化します:

```bash
swapoff -a
```

> 再起動後もスワップが無効のままになるようにするには、お使いの Linux ディストリビューションのドキュメントを参照してください。

インストール用のディレクトリを作成します:

```bash
mkdir -p \
  /etc/cni/net.d \
  /opt/cni/bin \
  /var/lib/kubelet \
  /var/lib/kube-proxy \
  /var/lib/kubernetes \
  /var/run/kubernetes
```

ワーカー用のバイナリをインストールします:

```bash
{
  mv crictl kube-proxy kubelet runc \
    /usr/local/bin/
  mv containerd containerd-shim-runc-v2 containerd-stress /bin/
  mv cni-plugins/* /opt/cni/bin/
}
```

### CNI ネットワークの設定

`bridge` ネットワークの設定ファイルを配置します:

```bash
mv 10-bridge.conf 99-loopback.conf /etc/cni/net.d/
```

CNI の `bridge` ネットワークを通過するトラフィックが `iptables` で処理されるように、`br-netfilter` カーネルモジュールを読み込んで設定します:

```bash
{
  modprobe br-netfilter
  echo "br-netfilter" >> /etc/modules-load.d/modules.conf
}
```

```bash
{
  echo "net.bridge.bridge-nf-call-iptables = 1" \
    >> /etc/sysctl.d/kubernetes.conf
  echo "net.bridge.bridge-nf-call-ip6tables = 1" \
    >> /etc/sysctl.d/kubernetes.conf
  sysctl -p /etc/sysctl.d/kubernetes.conf
}
```

### containerd の設定

`containerd` の設定ファイルをインストールします:

```bash
{
  mkdir -p /etc/containerd/
  mv containerd-config.toml /etc/containerd/config.toml
  mv containerd.service /etc/systemd/system/
}
```

### kubelet の設定

`kubelet-config.yaml` 設定ファイルを配置します:

```bash
{
  mv kubelet-config.yaml /var/lib/kubelet/
  mv kubelet.service /etc/systemd/system/
}
```

### Kubernetes Proxy の設定

```bash
{
  mv kube-proxy-config.yaml /var/lib/kube-proxy/
  mv kube-proxy.service /etc/systemd/system/
}
```

### ワーカーのサービスの起動

```bash
{
  systemctl daemon-reload
  systemctl enable containerd kubelet kube-proxy
  systemctl start containerd kubelet kube-proxy
}
```

kubelet サービスが動作しているかを確認します:

```bash
systemctl is-active kubelet
```

```text
active
```

次のセクションに進む前に、このセクションの手順を各ワーカーノード (`node-0` と `node-1`) で必ず完了させてください。

## 動作確認

以下のコマンドは `jumpbox` マシンで実行します。

登録されている Kubernetes ノードを一覧表示します:

```bash
ssh root@server \
  "kubectl get nodes \
  --kubeconfig admin.kubeconfig"
```

```
NAME     STATUS   ROLES    AGE    VERSION
node-0   Ready    <none>   1m     v1.32.3
node-1   Ready    <none>   10s    v1.32.3
```

次へ: [リモートアクセス用の kubectl の設定](10-configuring-kubectl.md)
