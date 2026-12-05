# Kubernetes The Hard Way を niwakube で進める

[Kubernetes The Hard Way](https://github.com/kelseyhightower/kubernetes-the-hard-way) (Kelsey Hightower) は、
kubeadm などの自動化を使わず、証明書・etcd・コントロールプレーン・ワーカーを 1 つずつ手で組み立てる資料です。
niwakube は、資料が求める 4 台を Debian 13 の VM で用意します。

## 4 台

| 名前 | 役割 | niwakube の VM | 大きさ (資料) | 大きさ (niwakube) |
|---|---|---|---|---|
| jumpbox | 作業用 | `kthw-jumpbox` | 1 CPU · 512MB · 10GB | 1 vCPU · 1 GiB · 10 GiB |
| server | コントロールプレーン | `kthw-server` | 1 CPU · 2GB · 20GB | 2 vCPU · 2 GiB · 20 GiB |
| node-0 | ワーカー (Pod: `10.200.0.0/24`) | `kthw-node-0` | 1 CPU · 2GB · 20GB | 2 vCPU · 2 GiB · 20 GiB |
| node-1 | ワーカー (Pod: `10.200.1.0/24`) | `kthw-node-1` | 1 CPU · 2GB · 20GB | 2 vCPU · 2 GiB · 20 GiB |

- OS は、資料の Debian 12 (bookworm) ではなく、最新の Debian 13 (trixie) です。
  イメージは `scripts/host-setup.sh` が Debian の genericcloud イメージを取ってきて `/var/lib/niwakube/images/debian-13.raw` に置きます
  (cloud-hypervisor のときだけ。`DEBIAN_IMAGES=` で取りません)。
  host-setup.sh をこの機能より前に実行していれば、もう一度実行すると取ってきます (ほかのものは済んでいれば飛ばします)
- IP は単体の VM と同じ範囲 (既定 `172.30.0.10`〜) から払い出します。4 台は VM の一覧にも出ます
- nspawn のバックエンド (コンテナ) では作れません。ノードが自分のカーネルを持たないと、資料の手順 (カーネルモジュールや sysctl) が通らないためです

## 作る

Web UI の上のメニューの「Hard Way」で「作成する」を押します。API なら:

```bash
curl -s -X POST localhost:8080/api/kthw
```

```bash
curl -s localhost:8080/api/kthw
```

起動して SSH できるまで 1〜2 分かかります。止める・起動する・消すも同じ画面 (API は `POST /api/kthw/stop`、`POST /api/kthw/start`、`DELETE /api/kthw`) でできます。

## niwakube が済ませること

| 資料の章 | niwakube がすること | 資料で飛ばせるところ |
|---|---|---|
| 01 Prerequisites | 4 台を Debian 13 で作る | 全部 |
| 02 Set Up The Jumpbox | なし | なし (資料どおりに進める) |
| 03 Provisioning Compute Resources | 4 台の root に niwakube の鍵と jumpbox の root の鍵を入れる。jumpbox に `/root/.ssh/id_ed25519` と `/root/machines.txt` を置く。ホスト名を `server` (FQDN は `server.kubernetes.local`) などにする | 「Enable root SSH Access」「Generate and Distribute SSH Keys」 |

- jumpbox にはミニPC から root で入ります (資料の `ssh root@jumpbox`):

  ```bash
  sudo ssh -i /var/lib/niwakube/ssh/id_ed25519 root@<jumpbox の IP>
  ```

- 02 で `git clone` して `cd kubernetes-the-hard-way` したら、niwakube が作った machines.txt を作業ディレクトリに置きます:

  ```bash
  cp ~/machines.txt .
  ```

- jumpbox から 3 台へは、初めて入るときのホストの鍵の確認を省いています (`/root/.ssh/config` の `StrictHostKeyChecking accept-new`)。
  資料の `while read ... ssh -n root@${IP} ...` のループが確認で止まらないようにするためです
- 03 の「Hostnames」はもう済んでいますが、そのまま実行しても同じ結果になります
- `/etc/hosts` は cloud-init に管理させていません。03 の「Host Lookup Table」で足した行は、再起動しても消えません

## 資料 (日本語訳) とターミナルを並べる

「Hard Way」の画面の「資料とターミナルを並べて開く」で、左に資料、右に jumpbox のターミナルを並べます (`#/kthw/docs/<章>`)。

- 資料は、原典の最新版 (commit [52eb26d](https://github.com/kelseyhightower/kubernetes-the-hard-way/tree/52eb26dad1a3e9e8083a899bc854421eb4842a73)、
  Kubernetes v1.32、containerd v2.1、etcd v3.6) を niwakube が日本語に訳したものです (`internal/kthw/docs/ja`。niwakubed に組み込むので、ミニPC から GitHub に届かなくても読めます)。
  コマンドと出力の例は原文のままで、訳文には niwakube の読み替えを入れていません。「原文 (英語) を開く」で GitHub の原文を開けます
- 訳文のライセンスは原文と同じ CC BY-NC-SA 4.0 です (`internal/kthw/docs/ja/NOTICE.md`)。niwakube のほかの部分 (MIT License) とはライセンスが異なります
- 以前の日本語訳 ([inductor/kubernetes-the-hard-way](https://github.com/inductor/kubernetes-the-hard-way)) は Kubernetes 1.21・GCP の旧版なので使っていません
- 右のターミナルは、ミニPC の権限の無い一時ユーザーから jumpbox に root で入った状態で始まります。jumpbox から抜けたら `ssh jumpbox` で戻れます
  (`ssh server` などでほかの 3 台にも入れます)。コマンドの「ターミナルに貼る」で右に貼り、Enter で実行します
- 章ごとに、資料の上に niwakube と Debian 13 での読み替えを出します (下の表と同じもの)

## 章の終わりを保存して戻す

資料の画面の「章の終わりを保存」で、章を終えたところの 4 台を丸ごと保存し、あとからその状態に戻せます。
途中で設定を壊しても、前の章の終わりからやり直せます。

- 1 つの章に 1 つ保存できます (01〜12。保存し直すと置き換わり、保存し直しに失敗するとその章の分は無くなります)
- 「この章の始めに戻す」は、いま開いている章より前にある、一番近い章の終わりに戻します
- 保存するときと戻すときは、4 台を止めて (ゲストに正常終了を依頼して) 複製し、動いていればまた起動します。
  XFS なら reflink で一瞬で複製でき、容量もほとんど使いません。そのあいだターミナルは切れるので、終わったら「再接続」を押します
- 再起動するので、11 章で足したルートは消えます。11 章より後の状態を保存・復元したあとは、11 章のコマンドをもう一度実行します
- 置き場所は `/var/lib/niwakube/kthw/snapshots/<章>/`。4 台を消すと、保存したものも消えます (作り直した 4 台は鍵が違うので使えないため)
- 4 台のどれかを VM の画面から消していても、戻すと作り直します (保存できるのは 4 台が揃っているときだけ)

API:

| メソッド | パス | 内容 |
|---|---|---|
| GET | `/api/kthw/snapshots` | 保存した章の終わりの一覧 (章の順) |
| POST | `/api/kthw/snapshots` | `{"chapter":"07"}` 章の終わりを保存し始める (202)。進み具合は `GET /api/kthw` の `env.operation`、失敗は `env.operationError` |
| POST | `/api/kthw/snapshots/{chapter}/restore` | 章の終わりに戻し始める (202) |
| DELETE | `/api/kthw/snapshots/{chapter}` | 消す |

保存・復元が進んでいる間は、ほかの操作 (起動・停止・削除・別の保存や復元) は 409 になります。

## 章ごとの読み替え

| 章 | 読み替え |
|---|---|
| 01 前提条件 | 4 台は用意済み。`/etc/os-release` は Debian 13 (trixie) と出る |
| 02 jumpbox のセットアップ | ターミナルは jumpbox に root で入った状態から始まる |
| 03 コンピューティングリソースの用意 | `cp ~/machines.txt .`。「root の SSH アクセスを有効にする」「SSH 鍵の生成と配布」は飛ばす (`ssh-copy-id` はパスワードが無いので通らない)。「ホスト名」は済んでいる (実行しても同じ) |
| 07 etcd | server で作業したら `exit` で jumpbox に戻る |
| 08 コントロールプレーン | `systemctl status` と `journalctl` はページャーで止まるので `q` で抜ける |
| 09 ワーカーノード | `cni-plugins` を送る `scp` の前に `for HOST in node-0 node-1; do ssh root@${HOST} mkdir -p cni-plugins; done` (送り先のディレクトリが無いと失敗する) |
| 11 Pod のネットワークルート | `ip route add` は再起動で消える。4 台を止めて起動し直したとき (章の終わりの保存・復元を含む) はこの章をやり直す |
| 12 スモークテスト | `kubectl port-forward` は止まらないので、末尾に `&` を付けて裏で動かし、`curl` のあとで `kill %1` |
| 13 後片付け | 4 台は「Hard Way」の画面の「削除」で消す |

## E2E

`scripts/e2e-kthw.sh` (`make e2e-kthw`) が 4 台を作り、資料の 01 (`/etc/os-release`)、02 の `apt-get install`、
03 の確認のループ・ホスト名の設定・hosts の追記をそのまま動かして、止めて起動し直したあとも残ることまで確かめます。
そのあと `scripts/kthw-run.sh` で、02〜12 のコマンドを資料のとおりの順に jumpbox で動かし、スモークテスト (Secret の暗号化、nginx の Deployment、
ポートフォワード、ログ、exec、NodePort) まで通ることを確かめます。資料から変えたところには `niwakube:` の印を付けています。
最後に、12 の終わりを保存し、12 で作った Secret と nginx を消してから戻すと、それらと etcd の暗号化された Secret が元に戻ることを確かめます。
GitHub Actions の `E2E (KVM)` の `Kubernetes The Hard Way` のジョブで動きます。
