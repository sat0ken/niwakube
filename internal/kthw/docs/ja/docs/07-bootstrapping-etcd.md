# etcd クラスターのブートストラップ

Kubernetes のコンポーネントはステートレスで、クラスターの状態は [etcd](https://github.com/etcd-io/etcd) に保存します。このラボでは、単一ノードの etcd クラスターをブートストラップします。

## 前提条件

`etcd` のバイナリと systemd のユニットファイルを `server` マシンにコピーします。

```bash
scp \
  downloads/controller/etcd \
  downloads/client/etcdctl \
  units/etcd.service \
  root@server:~/
```

このラボのコマンドは `server` マシン上で実行する必要があります。`ssh` コマンドで `server` マシンにログインします。例:

```bash
ssh root@server
```

## etcd クラスターのブートストラップ

### etcd バイナリのインストール

`etcd` サーバーと `etcdctl` コマンドラインユーティリティを展開してインストールします。

```bash
{
  mv etcd etcdctl /usr/local/bin/
}
```

### etcd サーバーの設定

```bash
{
  mkdir -p /etc/etcd /var/lib/etcd
  chmod 700 /var/lib/etcd
  cp ca.crt kube-api-server.key kube-api-server.crt \
    /etc/etcd/
}
```

etcd の各メンバーは、etcd クラスター内で一意の名前を持つ必要があります。etcd の名前を、現在のコンピュートインスタンスのホスト名と一致するように設定します。

systemd のユニットファイル `etcd.service` を作成します。

```bash
mv etcd.service /etc/systemd/system/
```

### etcd サーバーの起動

```bash
{
  systemctl daemon-reload
  systemctl enable etcd
  systemctl start etcd
}
```

## 確認

etcd クラスターのメンバーを一覧表示します。

```bash
etcdctl member list
```

```text
6702b0a34e2cfd39, started, controller, http://127.0.0.1:2380, http://127.0.0.1:2379, false
```

次へ: [Kubernetes コントロールプレーンのブートストラップ](08-bootstrapping-kubernetes-controllers.md)
