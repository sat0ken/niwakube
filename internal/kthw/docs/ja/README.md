# Kubernetes The Hard Way

このチュートリアルでは、Kubernetes を手間のかかる方法 (the hard way) でセットアップする手順を一つずつ説明します。このガイドは、Kubernetes クラスターを立ち上げるための完全に自動化されたツールを探している人向けではありません。Kubernetes The Hard Way は学習のために最適化されています。つまり、Kubernetes クラスターのブートストラップに必要な各タスクを確実に理解できるよう、あえて遠回りをします。

> このチュートリアルの成果物は本番環境で使える状態とは見なさないでください。また、コミュニティからのサポートも限られる場合がありますが、それで学ぶことをやめないでください!

## 著作権

<a rel="license" href="http://creativecommons.org/licenses/by-nc-sa/4.0/"><img alt="Creative Commons License" style="border-width:0" src="https://i.creativecommons.org/l/by-nc-sa/4.0/88x31.png" /></a><br />この作品は <a rel="license" href="http://creativecommons.org/licenses/by-nc-sa/4.0/">クリエイティブ・コモンズ 表示 - 非営利 - 継承 4.0 国際 ライセンス</a> の下に提供されています。


## 対象読者

このチュートリアルの対象読者は、Kubernetes の基礎と、コアコンポーネントがどのように組み合わさって動作しているかを理解したい人です。

## クラスターの詳細

Kubernetes The Hard Way では、すべてのコントロールプレーンコンポーネントを 1 台のノードで動かし、それに 2 台のワーカーノードを加えた基本的な Kubernetes クラスターをブートストラップする手順を案内します。コアとなる概念を学ぶにはこれで十分です。

コンポーネントのバージョン:

* [kubernetes](https://github.com/kubernetes/kubernetes) v1.32.x
* [containerd](https://github.com/containerd/containerd) v2.1.x
* [cni](https://github.com/containernetworking/cni) v1.6.x
* [etcd](https://github.com/etcd-io/etcd) v3.6.x

## ラボ

このチュートリアルには、同じネットワークに接続された ARM64 または AMD64 ベースの仮想マシンまたは物理マシンが 4 台必要です。

* [前提条件](docs/01-prerequisites.md)
* [jumpbox のセットアップ](docs/02-jumpbox.md)
* [コンピューティングリソースの用意](docs/03-compute-resources.md)
* [CA の用意と TLS 証明書の発行](docs/04-certificate-authority.md)
* [認証のための Kubernetes 設定ファイルの生成](docs/05-kubernetes-configuration-files.md)
* [データ暗号化の設定と鍵の生成](docs/06-data-encryption-keys.md)
* [etcd クラスターのブートストラップ](docs/07-bootstrapping-etcd.md)
* [Kubernetes コントロールプレーンのブートストラップ](docs/08-bootstrapping-kubernetes-controllers.md)
* [Kubernetes ワーカーノードのブートストラップ](docs/09-bootstrapping-kubernetes-workers.md)
* [リモートアクセス用の kubectl の設定](docs/10-configuring-kubectl.md)
* [Pod のネットワークルートの設定](docs/11-pod-network-routes.md)
* [スモークテスト](docs/12-smoke-test.md)
* [後片付け](docs/13-cleanup.md)
