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

## 資料と日本語訳

- 資料 (英語) は原典の最新版 (Kubernetes v1.32、containerd v2.1、etcd v3.6) に合わせて進めます
- 日本語訳 ([inductor/kubernetes-the-hard-way](https://github.com/inductor/kubernetes-the-hard-way)) は Kubernetes 1.21・GCP で VM を作る旧版です。
  証明書・etcd・コントロールプレーン・ワーカーの章は考え方が同じなので参考になりますが、コマンドやバージョンは原典に合わせてください
- 資料と日本語訳の文章は CC BY-NC-SA 4.0 です。niwakube には取り込まず、リンクだけにしています

## E2E

`scripts/e2e-kthw.sh` (`make e2e-kthw`) が 4 台を作り、資料の 01 (`/etc/os-release`)、02 の `apt-get install`、
03 の確認のループ・ホスト名の設定・hosts の追記をそのまま動かして、止めて起動し直したあとも残ることまで確かめます。
GitHub Actions の `E2E (KVM)` の `Kubernetes The Hard Way` のジョブで動きます。
