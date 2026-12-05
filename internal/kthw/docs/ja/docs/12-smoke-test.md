# スモークテスト

このラボでは、Kubernetes クラスターが正しく動作していることを確認するための一連の作業を行います。

## データの暗号化

このセクションでは、[保存されている Secret のデータを暗号化](https://kubernetes.io/docs/tasks/administer-cluster/encrypt-data/#verifying-that-data-is-encrypted)できることを確認します。

generic タイプの Secret を作成します:

```bash
kubectl create secret generic kubernetes-the-hard-way \
  --from-literal="mykey=mydata"
```

etcd に保存されている `kubernetes-the-hard-way` Secret の hexdump を表示します:

```bash
ssh root@server \
    'etcdctl get /registry/secrets/default/kubernetes-the-hard-way | hexdump -C'
```

```text
00000000  2f 72 65 67 69 73 74 72  79 2f 73 65 63 72 65 74  |/registry/secret|
00000010  73 2f 64 65 66 61 75 6c  74 2f 6b 75 62 65 72 6e  |s/default/kubern|
00000020  65 74 65 73 2d 74 68 65  2d 68 61 72 64 2d 77 61  |etes-the-hard-wa|
00000030  79 0a 6b 38 73 3a 65 6e  63 3a 61 65 73 63 62 63  |y.k8s:enc:aescbc|
00000040  3a 76 31 3a 6b 65 79 31  3a 4f 1b 80 d8 89 72 f4  |:v1:key1:O....r.|
00000050  60 8a 2c a0 76 1a e1 dc  98 d6 00 7a a4 2f f3 92  |`.,.v......z./..|
00000060  87 63 c9 22 f4 58 c8 27  b9 ff 2c 2e 1a b6 55 be  |.c.".X.'..,...U.|
00000070  d5 5c 4d 69 82 2f b7 e4  b3 b0 12 e1 58 c4 9c 77  |.\Mi./......X..w|
00000080  78 0c 1a 90 c9 c1 23 6c  73 8e 6e fd 8e 9c 3d 84  |x.....#ls.n...=.|
00000090  7d bf 69 81 ce c9 aa 38  be 3b dd 66 aa a3 33 27  |}.i....8.;.f..3'|
000000a0  df be 6d ac 1c 6d 8a 82  df b3 19 da 0f 93 94 1e  |..m..m..........|
000000b0  e0 7d 46 8d b5 14 d0 c5  97 e2 94 76 26 a8 cb 33  |.}F........v&..3|
000000c0  57 2a d0 27 a6 5a e1 76  a7 3f f0 b7 0a 7b ff 53  |W*.'.Z.v.?...{.S|
000000d0  cf c9 1a 18 5b 45 f8 b1  06 3b a9 45 02 76 23 61  |....[E...;.E.v#a|
000000e0  5e dc 86 cf 8e a4 d3 c9  5c 6a 6f e6 33 7b 5b 8f  |^.......\jo.3{[.|
000000f0  fb 8a 14 74 58 f9 49 2f  97 98 cc 5c d4 4a 10 1a  |...tX.I/...\.J..|
00000100  64 0a 79 21 68 a0 9e 7a  03 b7 19 e6 20 e4 1b ce  |d.y!h..z.... ...|
00000110  91 64 ce 90 d9 4f 86 ca  fb 45 2f d6 56 93 68 e1  |.d...O...E/.V.h.|
00000120  0b aa 8c a0 20 a6 97 fa  a1 de 07 6d 5b 4c 02 96  |.... ......m[L..|
00000130  31 70 20 83 16 f9 0a 22  5c 63 ad f1 ea 41 a7 1e  |1p ...."\c...A..|
00000140  29 1a d4 a4 e9 d7 0c 04  74 66 04 6d 73 d8 2e 3f  |).......tf.ms..?|
00000150  f0 b9 2f 77 bd 07 d7 7c  42 0a                    |../w...|B.|
0000015a
```

etcd のキーには `k8s:enc:aescbc:v1:key1` というプレフィックスが付いているはずです。これは、`aescbc` プロバイダーと暗号鍵 `key1` を使ってデータが暗号化されたことを示しています。

## Deployment

このセクションでは、[Deployment](https://kubernetes.io/docs/concepts/workloads/controllers/deployment/) を作成・管理できることを確認します。

[nginx](https://nginx.org/en/) Web サーバーの Deployment を作成します:

```bash
kubectl create deployment nginx \
  --image=nginx:latest
```

`nginx` Deployment によって作成された Pod を一覧表示します:

```bash
kubectl get pods -l app=nginx
```

```bash
NAME                     READY   STATUS    RESTARTS   AGE
nginx-56fcf95486-c8dnx   1/1     Running   0          8s
```

### ポートフォワード

このセクションでは、[ポートフォワード](https://kubernetes.io/docs/tasks/access-application-cluster/port-forward-access-application-cluster/)を使ってアプリケーションにリモートからアクセスできることを確認します。

`nginx` Pod のフルネームを取得します:

```bash
POD_NAME=$(kubectl get pods -l app=nginx \
  -o jsonpath="{.items[0].metadata.name}")
```

ローカルマシンのポート `8080` を `nginx` Pod のポート `80` に転送します:

```bash
kubectl port-forward $POD_NAME 8080:80
```

```text
Forwarding from 127.0.0.1:8080 -> 80
Forwarding from [::1]:8080 -> 80
```

新しいターミナルを開き、転送先のアドレスに HTTP リクエストを送ります:

```bash
curl --head http://127.0.0.1:8080
```

```text
HTTP/1.1 200 OK
Server: nginx/1.27.4
Date: Sun, 06 Apr 2025 17:17:12 GMT
Content-Type: text/html
Content-Length: 615
Last-Modified: Wed, 05 Feb 2025 11:06:32 GMT
Connection: keep-alive
ETag: "67a34638-267"
Accept-Ranges: bytes
```

元のターミナルに戻り、`nginx` Pod へのポートフォワードを停止します:

```text
Forwarding from 127.0.0.1:8080 -> 80
Forwarding from [::1]:8080 -> 80
Handling connection for 8080
^C
```

### ログ

このセクションでは、[コンテナのログを取得](https://kubernetes.io/docs/concepts/cluster-administration/logging/)できることを確認します。

`nginx` Pod のログを表示します:

```bash
kubectl logs $POD_NAME
```

```text
...
127.0.0.1 - - [06/Apr/2025:17:17:12 +0000] "HEAD / HTTP/1.1" 200 0 "-" "curl/7.88.1" "-"
```

### Exec

このセクションでは、[コンテナ内でコマンドを実行](https://kubernetes.io/docs/tasks/debug-application-cluster/get-shell-running-container/#running-individual-commands-in-a-container)できることを確認します。

`nginx` コンテナで `nginx -v` コマンドを実行して、nginx のバージョンを表示します:

```bash
kubectl exec -ti $POD_NAME -- nginx -v
```

```text
nginx version: nginx/1.27.4
```

## Service

このセクションでは、[Service](https://kubernetes.io/docs/concepts/services-networking/service/) を使ってアプリケーションを公開できることを確認します。

[NodePort](https://kubernetes.io/docs/concepts/services-networking/service/#type-nodeport) タイプの Service を使って `nginx` Deployment を公開します:

```bash
kubectl expose deployment nginx \
  --port 80 --type NodePort
```

> このクラスターには[クラウドプロバイダーとの連携](https://kubernetes.io/docs/getting-started-guides/scratch/#cloud-provider)が設定されていないため、LoadBalancer タイプの Service は使えません。クラウドプロバイダーとの連携の設定は、このチュートリアルの範囲外です。

`nginx` Service に割り当てられたノードポートを取得します:

```bash
NODE_PORT=$(kubectl get svc nginx \
  --output=jsonpath='{range .spec.ports[0]}{.nodePort}')
```

`nginx` Pod が動いているノードのホスト名を取得します:

```bash
NODE_NAME=$(kubectl get pods \
  -l app=nginx \
  -o jsonpath="{.items[0].spec.nodeName}")
```

IP アドレスと `nginx` のノードポートを使って HTTP リクエストを送ります:

```bash
curl -I http://${NODE_NAME}:${NODE_PORT}
```

```text
Server: nginx/1.27.4
Date: Sun, 06 Apr 2025 17:18:36 GMT
Content-Type: text/html
Content-Length: 615
Last-Modified: Wed, 05 Feb 2025 11:06:32 GMT
Connection: keep-alive
ETag: "67a34638-267"
Accept-Ranges: bytes
```

次へ: [後片付け](13-cleanup.md)
