# コンピューティングリソースの用意

Kubernetes には、Kubernetes のコントロールプレーンと、最終的にコンテナが実行されるワーカーノードをホストするための一連のマシンが必要です。このラボでは、Kubernetes クラスターのセットアップに必要なマシンを用意します。

## マシンデータベース

このチュートリアルでは、マシンデータベースとして機能するテキストファイルを使い、Kubernetes のコントロールプレーンとワーカーノードをセットアップする際に使うさまざまなマシンの属性を保存します。次のスキーマは、マシンデータベースのエントリーを表しています。1 行につき 1 エントリーです。

```text
IPV4_ADDRESS FQDN HOSTNAME POD_SUBNET
```

各列はそれぞれ、マシンの IP アドレス `IPV4_ADDRESS`、完全修飾ドメイン名 `FQDN`、ホスト名 `HOSTNAME`、IP サブネット `POD_SUBNET` に対応します。Kubernetes は `pod` ごとに 1 つの IP アドレスを割り当てます。`POD_SUBNET` は、そのためにクラスター内の各マシンに割り当てられる一意の IP アドレス範囲を表します。

以下は、このチュートリアルを作成したときに使ったものと同様のマシンデータベースの例です。IP アドレスは伏せてあることに注意してください。各マシンが互いに、また `jumpbox` から到達可能である限り、マシンにはどの IP アドレスを割り当ててもかまいません。

```bash
cat machines.txt
```

```text
XXX.XXX.XXX.XXX server.kubernetes.local server
XXX.XXX.XXX.XXX node-0.kubernetes.local node-0 10.200.0.0/24
XXX.XXX.XXX.XXX node-1.kubernetes.local node-1 10.200.1.0/24
```

次はあなたの番です。Kubernetes クラスターの作成に使う 3 台のマシンの詳細を記載した `machines.txt` ファイルを作成してください。上記のマシンデータベースの例を参考に、あなたのマシンの詳細を追加します。

## SSH アクセスの設定

クラスター内のマシンの設定には SSH を使います。マシンデータベースに記載した各マシンに `root` で SSH アクセスできることを確認してください。各ノードで sshd_config ファイルを更新して SSH サーバーを再起動し、root の SSH アクセスを有効にする必要があるかもしれません。

### root の SSH アクセスを有効にする

各マシンで `root` の SSH アクセスがすでに有効になっている場合は、このセクションを飛ばしてかまいません。

デフォルトでは、新しくインストールした `debian` では `root` ユーザーの SSH アクセスが無効になっています。これはセキュリティ上の理由によるもので、`root` ユーザーは unix 系システムに対して完全な管理権限を持っているためです。インターネットに接続されたマシンで弱いパスワードを使っていると、まあ、そのマシンが他人のものになるのは時間の問題だとだけ言っておきましょう。前述のとおり、このチュートリアルの手順を簡素化するために、SSH 経由の `root` アクセスを有効にします。セキュリティはトレードオフであり、今回は利便性を優先しています。自分のユーザーアカウントで各マシンに SSH でログオンし、`su` コマンドで `root` ユーザーに切り替えます。

```bash
su - root
```

SSH デーモンの設定ファイル `/etc/ssh/sshd_config` を編集し、`PermitRootLogin` オプションを `yes` に設定します。

```bash
sed -i \
  's/^#*PermitRootLogin.*/PermitRootLogin yes/' \
  /etc/ssh/sshd_config
```

更新した設定ファイルを読み込ませるために、SSH サーバー `sshd` を再起動します。

```bash
systemctl restart sshd
```

### SSH 鍵の生成と配布

このセクションでは、SSH 鍵ペアを生成して `server`、`node-0`、`node-1` の各マシンに配布します。この鍵は、このチュートリアルを通してそれらのマシンでコマンドを実行するために使います。以下のコマンドは `jumpbox` マシンから実行してください。

新しい SSH 鍵を生成します。

```bash
ssh-keygen
```

```text
Generating public/private rsa key pair.
Enter file in which to save the key (/root/.ssh/id_rsa):
Enter passphrase (empty for no passphrase):
Enter same passphrase again:
Your identification has been saved in /root/.ssh/id_rsa
Your public key has been saved in /root/.ssh/id_rsa.pub
```

SSH 公開鍵を各マシンにコピーします。

```bash
while read IP FQDN HOST SUBNET; do
  ssh-copy-id root@${IP}
done < machines.txt
```

各鍵を追加したら、SSH 公開鍵によるアクセスが機能していることを確認します。

```bash
while read IP FQDN HOST SUBNET; do
  ssh -n root@${IP} hostname
done < machines.txt
```

```text
server
node-0
node-1
```

## ホスト名

このセクションでは、`server`、`node-0`、`node-1` の各マシンにホスト名を割り当てます。ホスト名は、`jumpbox` から各マシンに対してコマンドを実行するときに使います。ホスト名はクラスター内でも重要な役割を果たします。Kubernetes クライアントは、Kubernetes API サーバーにコマンドを発行する際に IP アドレスではなく `server` というホスト名を使います。また、ホスト名は各ワーカーマシン `node-0` と `node-1` が Kubernetes クラスターに登録する際にも使われます。

各マシンのホスト名を設定するには、`jumpbox` で以下のコマンドを実行します。

`machines.txt` ファイルに記載した各マシンにホスト名を設定します。

```bash
while read IP FQDN HOST SUBNET; do
    CMD="sed -i 's/^127.0.1.1.*/127.0.1.1\t${FQDN} ${HOST}/' /etc/hosts"
    ssh -n root@${IP} "$CMD"
    ssh -n root@${IP} hostnamectl set-hostname ${HOST}
    ssh -n root@${IP} systemctl restart systemd-hostnamed
done < machines.txt
```

各マシンにホスト名が設定されていることを確認します。

```bash
while read IP FQDN HOST SUBNET; do
  ssh -n root@${IP} hostname --fqdn
done < machines.txt
```

```text
server.kubernetes.local
node-0.kubernetes.local
node-1.kubernetes.local
```

## ホストの名前解決テーブル

このセクションでは `hosts` ファイルを生成し、`jumpbox` の `/etc/hosts` ファイルと、このチュートリアルで使う 3 台のクラスターメンバーすべての `/etc/hosts` ファイルに追記します。これにより、各マシンに `server`、`node-0`、`node-1` といったホスト名で到達できるようになります。

新しい `hosts` ファイルを作成し、追加するマシンを識別するためのヘッダーを追加します。

```bash
echo "" > hosts
echo "# Kubernetes The Hard Way" >> hosts
```

`machines.txt` ファイル内の各マシンについてホストエントリーを生成し、`hosts` ファイルに追記します。

```bash
while read IP FQDN HOST SUBNET; do
    ENTRY="${IP} ${FQDN} ${HOST}"
    echo $ENTRY >> hosts
done < machines.txt
```

`hosts` ファイル内のホストエントリーを確認します。

```bash
cat hosts
```

```text

# Kubernetes The Hard Way
XXX.XXX.XXX.XXX server.kubernetes.local server
XXX.XXX.XXX.XXX node-0.kubernetes.local node-0
XXX.XXX.XXX.XXX node-1.kubernetes.local node-1
```

## ローカルマシンへの `/etc/hosts` エントリーの追加

このセクションでは、`hosts` ファイルの DNS エントリーを `jumpbox` マシンのローカルの `/etc/hosts` ファイルに追記します。

`hosts` の DNS エントリーを `/etc/hosts` に追記します。

```bash
cat hosts >> /etc/hosts
```

`/etc/hosts` ファイルが更新されたことを確認します。

```bash
cat /etc/hosts
```

```text
127.0.0.1       localhost
127.0.1.1       jumpbox

# The following lines are desirable for IPv6 capable hosts
::1     localhost ip6-localhost ip6-loopback
ff02::1 ip6-allnodes
ff02::2 ip6-allrouters

# Kubernetes The Hard Way
XXX.XXX.XXX.XXX server.kubernetes.local server
XXX.XXX.XXX.XXX node-0.kubernetes.local node-0
XXX.XXX.XXX.XXX node-1.kubernetes.local node-1
```

これで、`machines.txt` ファイルに記載した各マシンにホスト名で SSH 接続できるようになっているはずです。

```bash
for host in server node-0 node-1
   do ssh root@${host} hostname
done
```

```text
server
node-0
node-1
```

## リモートマシンへの `/etc/hosts` エントリーの追加

このセクションでは、`hosts` のホストエントリーを、`machines.txt` テキストファイルに記載した各マシンの `/etc/hosts` に追記します。

`hosts` ファイルを各マシンにコピーし、その内容を `/etc/hosts` に追記します。

```bash
while read IP FQDN HOST SUBNET; do
  scp hosts root@${HOST}:~/
  ssh -n \
    root@${HOST} "cat hosts >> /etc/hosts"
done < machines.txt
```

これで、`jumpbox` マシンや Kubernetes クラスター内の 3 台のマシンのいずれからでも、マシンに接続する際にホスト名を使えるようになりました。IP アドレスを使う代わりに、`server`、`node-0`、`node-1` といったホスト名でマシンに接続できます。

次へ: [CA の用意と TLS 証明書の発行](04-certificate-authority.md)
