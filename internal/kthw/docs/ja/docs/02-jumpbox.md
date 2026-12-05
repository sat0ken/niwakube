# jumpbox のセットアップ

このラボでは、4 台のマシンのうち 1 台を `jumpbox` としてセットアップします。このマシンは、このチュートリアルを通してコマンドを実行するために使います。一貫性を保つために専用のマシンを使っていますが、これらのコマンドは macOS や Linux が動作する個人のワークステーションを含め、ほとんどどのマシンからでも実行できます。

`jumpbox` は、Kubernetes クラスターをゼロからセットアップする際の拠点として使う管理用マシンだと考えてください。始める前に、いくつかのコマンドラインユーティリティをインストールし、Kubernetes The Hard Way の git リポジトリをクローンする必要があります。このリポジトリには、このチュートリアルを通してさまざまな Kubernetes コンポーネントの設定に使う追加の設定ファイルが含まれています。

`jumpbox` にログインします。

```bash
ssh root@jumpbox
```

すべてのコマンドは `root` ユーザーで実行します。これは利便性のためであり、すべてをセットアップするのに必要なコマンドの数を減らすのに役立ちます。

### コマンドラインユーティリティのインストール

`root` ユーザーとして `jumpbox` マシンにログインしたので、チュートリアル全体を通してさまざまな作業を行うために使うコマンドラインユーティリティをインストールします。

```bash
{
  apt-get update
  apt-get -y install wget curl vim openssl git
}
```

### GitHub リポジトリの同期

次に、このチュートリアルのコピーをダウンロードします。このコピーには、Kubernetes クラスターをゼロから構築するために使う設定ファイルとテンプレートが含まれています。`git` コマンドを使って Kubernetes The Hard Way の git リポジトリをクローンします。

```bash
git clone --depth 1 \
  https://github.com/kelseyhightower/kubernetes-the-hard-way.git
```

`kubernetes-the-hard-way` ディレクトリに移動します。

```bash
cd kubernetes-the-hard-way
```

ここが、チュートリアルの残りの部分での作業ディレクトリになります。`jumpbox` でコマンドを実行するときに今どこにいるかわからなくなったら、`pwd` コマンドを実行して正しいディレクトリにいることを確認してください。

```bash
pwd
```

```text
/root/kubernetes-the-hard-way
```

### バイナリのダウンロード

このセクションでは、さまざまな Kubernetes コンポーネントのバイナリをダウンロードします。バイナリは `jumpbox` の `downloads` ディレクトリに保存します。こうすることで、Kubernetes クラスター内のマシンごとに何度もバイナリをダウンロードせずに済むため、このチュートリアルを完了するのに必要なインターネット帯域を減らせます。

ダウンロードするバイナリは、ハードウェアアーキテクチャに応じて `downloads-amd64.txt` または `downloads-arm64.txt` ファイルに記載されています。`cat` コマンドで内容を確認できます。

```bash
cat downloads-$(dpkg --print-architecture).txt
```

`wget` コマンドを使って、`downloads` というディレクトリにバイナリをダウンロードします。

```bash
wget -q --show-progress \
  --https-only \
  --timestamping \
  -P downloads \
  -i downloads-$(dpkg --print-architecture).txt
```

インターネット接続の速度によっては、`500` メガバイトを超えるバイナリのダウンロードにしばらく時間がかかることがあります。ダウンロードが完了したら、`ls` コマンドで一覧を表示できます。

```bash
ls -oh downloads
```

リリースアーカイブからコンポーネントのバイナリを展開し、`downloads` ディレクトリの下に整理します。

```bash
{
  ARCH=$(dpkg --print-architecture)
  mkdir -p downloads/{client,cni-plugins,controller,worker}
  tar -xvf downloads/crictl-v1.32.0-linux-${ARCH}.tar.gz \
    -C downloads/worker/
  tar -xvf downloads/containerd-2.1.0-beta.0-linux-${ARCH}.tar.gz \
    --strip-components 1 \
    -C downloads/worker/
  tar -xvf downloads/cni-plugins-linux-${ARCH}-v1.6.2.tgz \
    -C downloads/cni-plugins/
  tar -xvf downloads/etcd-v3.6.0-rc.3-linux-${ARCH}.tar.gz \
    -C downloads/ \
    --strip-components 1 \
    etcd-v3.6.0-rc.3-linux-${ARCH}/etcdctl \
    etcd-v3.6.0-rc.3-linux-${ARCH}/etcd
  mv downloads/{etcdctl,kubectl} downloads/client/
  mv downloads/{etcd,kube-apiserver,kube-controller-manager,kube-scheduler} \
    downloads/controller/
  mv downloads/{kubelet,kube-proxy} downloads/worker/
  mv downloads/runc.${ARCH} downloads/worker/runc
}
```

```bash
rm -rf downloads/*gz
```

バイナリに実行権限を付けます。

```bash
{
  chmod +x downloads/{client,cni-plugins,controller,worker}/*
}
```

### kubectl のインストール

このセクションでは、Kubernetes 公式のクライアント用コマンドラインツールである `kubectl` を `jumpbox` マシンにインストールします。`kubectl` は、このチュートリアルの後半でクラスターを用意した後、Kubernetes のコントロールプレーンとやり取りするために使います。

`chmod` コマンドを使って `kubectl` バイナリに実行権限を付け、`/usr/local/bin/` ディレクトリに移動します。

```bash
{
  cp downloads/client/kubectl /usr/local/bin/
}
```

これで `kubectl` がインストールされました。`kubectl` コマンドを実行して確認できます。

```bash
kubectl version --client
```

```text
Client Version: v1.32.3
Kustomize Version: v5.5.0
```

これで `jumpbox` には、このチュートリアルのラボを完了するのに必要なすべてのコマンドラインツールとユーティリティがセットアップされました。

次へ: [コンピューティングリソースの用意](03-compute-resources.md)
