# CA の用意と TLS 証明書の発行

このラボでは、openssl を使って [PKI 基盤](https://en.wikipedia.org/wiki/Public_key_infrastructure) を用意して認証局 (CA) をブートストラップし、kube-apiserver、kube-controller-manager、kube-scheduler、kubelet、kube-proxy の各コンポーネント用の TLS 証明書を発行します。このセクションのコマンドは `jumpbox` から実行してください。

## 認証局

このセクションでは、他の Kubernetes コンポーネント用の追加の TLS 証明書を発行するために使える認証局を用意します。`openssl` を使って CA をセットアップし証明書を発行するのは、特に初めての場合は時間がかかることがあります。このラボを効率よく進められるように、各 Kubernetes コンポーネントの証明書を発行するのに必要な詳細をすべて定義した openssl の設定ファイル `ca.conf` を用意しました。

少し時間を取って、設定ファイル `ca.conf` の内容を確認してください。

```bash
cat ca.conf
```

このチュートリアルを完了するために `ca.conf` ファイルの内容をすべて理解する必要はありませんが、`openssl` や、証明書の管理に必要な設定を大まかに学ぶための出発点と考えてください。

すべての認証局は、秘密鍵とルート証明書から始まります。このセクションでは自己署名の認証局を作成します。このチュートリアルにはそれで十分ですが、実際の本番環境で行うべきこととは考えないでください。

CA の設定ファイル、証明書、秘密鍵を生成します。

```bash
{
  openssl genrsa -out ca.key 4096
  openssl req -x509 -new -sha512 -noenc \
    -key ca.key -days 3653 \
    -config ca.conf \
    -out ca.crt
}
```

結果:

```txt
ca.crt ca.key
```

## クライアント証明書とサーバー証明書の作成

このセクションでは、各 Kubernetes コンポーネント用のクライアント証明書とサーバー証明書、および Kubernetes の `admin` ユーザー用のクライアント証明書を発行します。

証明書と秘密鍵を生成します。

```bash
certs=(
  "admin" "node-0" "node-1"
  "kube-proxy" "kube-scheduler"
  "kube-controller-manager"
  "kube-api-server"
  "service-accounts"
)
```

```bash
for i in ${certs[*]}; do
  openssl genrsa -out "${i}.key" 4096

  openssl req -new -key "${i}.key" -sha256 \
    -config "ca.conf" -section ${i} \
    -out "${i}.csr"

  openssl x509 -req -days 3653 -in "${i}.csr" \
    -copy_extensions copyall \
    -sha256 -CA "ca.crt" \
    -CAkey "ca.key" \
    -CAcreateserial \
    -out "${i}.crt"
done
```

上記のコマンドを実行すると、各 Kubernetes コンポーネントについて、秘密鍵、証明書署名要求、署名済みの SSL 証明書が生成されます。生成されたファイルは次のコマンドで一覧表示できます。

```bash
ls -1 *.crt *.key *.csr
```

## クライアント証明書とサーバー証明書の配布

このセクションでは、さまざまな証明書を各マシンの、各 Kubernetes コンポーネントが自分の証明書ペアを探すパスにコピーします。実際の環境では、これらの証明書は Kubernetes コンポーネントが互いに認証するための認証情報として使われるため、機密性の高いシークレットとして扱う必要があります。

適切な証明書と秘密鍵を `node-0` と `node-1` のマシンにコピーします。

```bash
for host in node-0 node-1; do
  ssh root@${host} mkdir /var/lib/kubelet/

  scp ca.crt root@${host}:/var/lib/kubelet/

  scp ${host}.crt \
    root@${host}:/var/lib/kubelet/kubelet.crt

  scp ${host}.key \
    root@${host}:/var/lib/kubelet/kubelet.key
done
```

適切な証明書と秘密鍵を `server` マシンにコピーします。

```bash
scp \
  ca.key ca.crt \
  kube-api-server.key kube-api-server.crt \
  service-accounts.key service-accounts.crt \
  root@server:~/
```

> `kube-proxy`、`kube-controller-manager`、`kube-scheduler`、`kubelet` のクライアント証明書は、次のラボでクライアント認証用の設定ファイルを生成するために使います。

次へ: [認証のための Kubernetes 設定ファイルの生成](05-kubernetes-configuration-files.md)
