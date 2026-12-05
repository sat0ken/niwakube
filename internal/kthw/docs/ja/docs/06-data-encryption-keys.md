# データ暗号化の設定と鍵の生成

Kubernetes は、クラスターの状態、アプリケーションの設定、Secret など、さまざまなデータを保存します。Kubernetes には、保存されているクラスターのデータを[暗号化](https://kubernetes.io/docs/tasks/administer-cluster/encrypt-data)する機能があります。

このラボでは、Kubernetes の Secret を暗号化するのに適した暗号化キーと[暗号化設定](https://kubernetes.io/docs/tasks/administer-cluster/encrypt-data/#understanding-the-encryption-at-rest-configuration)を生成します。

## 暗号化キー

暗号化キーを生成します。

```bash
export ENCRYPTION_KEY=$(head -c 32 /dev/urandom | base64)
```

## 暗号化設定ファイル

暗号化設定ファイル `encryption-config.yaml` を作成します。

```bash
envsubst < configs/encryption-config.yaml \
  > encryption-config.yaml
```

暗号化設定ファイル `encryption-config.yaml` を各コントローラーインスタンスにコピーします。

```bash
scp encryption-config.yaml root@server:~/
```

次へ: [etcd クラスターのブートストラップ](07-bootstrapping-etcd.md)
