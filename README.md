<p align="center"><img src="docs/images/niwakube.png" alt="niwakube" width="200"></p>

# niwakube

[![CI](https://github.com/sat0ken/niwakube/actions/workflows/ci.yml/badge.svg)](https://github.com/sat0ken/niwakube/actions/workflows/ci.yml)
[![E2E (KVM)](https://github.com/sat0ken/niwakube/actions/workflows/e2e.yml/badge.svg)](https://github.com/sat0ken/niwakube/actions/workflows/e2e.yml)

niwa = 日本語の「庭」。自宅の庭で Kubernetes クラスタを育てる。

Cloud Hypervisor などの仮想化／コンテナ基盤の上に Kubernetes クラスタ (kubeadm / k3s / Talos) を払い出す自宅ラボ用の仕組み。
設計は [docs/design.md](docs/design.md)、バックエンド差し替えの検討は [docs/backends.md](docs/backends.md) を参照。

## フェーズ0: ホストのセットアップ

1. Ubuntu Server 26.04 LTS をインストールする。BIOS の設定や `/var/lib/niwakube` を XFS にする方法も含めて、
   手順は [docs/install.md](docs/install.md) を参照。
   `installer/config.yaml` を書いて PR を出すと、**全自動でインストールする ISO** を CI が作る ([docs/installer.md](docs/installer.md))
2. このリポジトリを clone して、以下を実行する

```bash
sudo ./scripts/host-setup.sh
```

```bash
sudo ./scripts/test-vm.sh up test
```

```bash
sudo ./scripts/test-vm.sh down test
```

`up` が「OK!」で終われば、Cloud Hypervisor・UEFI ファームウェア・cloud-init・ブリッジ・NAT がすべて動いている。

## フェーズ1: niwakubed (VM の REST API)

ビルドには Go 1.26.5 以上が必要 (Talos の machinery ライブラリの要件)。`CGO_ENABLED=0` の静的バイナリなので、別のマシンでビルドしてコピーしてもよい。

```bash
make build
```

```bash
sudo make install
```

```bash
sudo systemctl enable --now niwakubed
```

既定では `127.0.0.1:8080` で待ち受ける。LAN の PC からは SSH のポート転送で使う (下記)。
Google / GitHub でのログインも入れられる (「ログイン」を参照)。

### Web UI

niwakubed は `127.0.0.1:8080` で Web UI も配信する。クラスタの作成・削除・起動・停止、kubeconfig のダウンロード、
ポートの転送、シリアルログの確認、単体 VM の作成ができる。

LAN の PC からは SSH のポート転送で開く (既定では LAN に公開しない):

```bash
ssh -L 18080:localhost:8080 niwa
```

そのまま PC のブラウザで `http://localhost:18080/` を開く (PC 側のポートは 18080。ほかのアプリの 8080 とぶつからないように)。

### ログイン (Google / GitHub)

`/etc/niwakube/auth.json` を置くと、Web UI と API にログインが要るようになる (無ければ今までどおりログインなし)。
許可リストに載せたアカウントだけが入れ、入った人はみな同じ権限 (すべてのクラスタを操作できる)。

1. OAuth のクライアントを作る。戻り先 (redirect / callback URL) は、ブラウザで開く URL (SSH のポート転送なら `http://localhost:18080`) に `/auth/callback/<google|github>` を付けたもの
   - Google: Google Cloud コンソールの「API とサービス」→「認証情報」→「OAuth クライアント ID を作成」(種類は「ウェブ アプリケーション」)。
     「承認済みのリダイレクト URI」に `http://localhost:18080/auth/callback/google`。OAuth 同意画面がテスト中なら、ログインする人をテストユーザーに足す
   - GitHub: Settings →「Developer settings」→「OAuth Apps」→「New OAuth App」。
     Homepage URL は `http://localhost:18080`、Authorization callback URL は `http://localhost:18080/auth/callback/github`
2. 設定を書いて、niwakubed を再起動する (クライアントシークレットが入るので 0600。ほかのユーザーが読めると niwakubed は起動しない)

```bash
sudo install -m 600 /dev/stdin /etc/niwakube/auth.json <<'EOF'
{
  "allow": ["alice@example.com", "github:alice"],
  "google": {"clientID": "xxxx.apps.googleusercontent.com", "clientSecret": "GOCSPX-..."},
  "github": {"clientID": "Ov23li...", "clientSecret": "..."},
  "apiToken": "openssl rand -hex 32 で作った値"
}
EOF
```

```bash
sudo systemctl restart niwakubed
```

- `allow` (必須): `alice@example.com` (確認済みのメールアドレス)、`@example.com` (そのドメイン)、`github:alice` (GitHub のユーザー名)、
  `github-org:myorg` (GitHub の Organization のメンバー。ログインのときに `read:org` の権限を求める)
- `google` と `github` はどちらか片方でもよい
- `apiToken`: curl やスクリプトから API を使うときのトークン (16 文字以上)。`Authorization: Bearer <トークン>` で渡す
- `baseURL`: 戻り先の URL の前半 (例: `http://localhost:18080`)。省略するとブラウザが開いている URL から作る。
  Google は登録した URI と完全に一致しないと断るので、別のポートで開くことがあるなら指定する
- ログインは署名した Cookie で 7 日間覚える (鍵は `/var/lib/niwakube/auth/session.key`)。許可リストから外した人は、再起動のあと Cookie が残っていても入れない

```bash
curl -s -H "Authorization: Bearer $(sudo jq -r .apiToken /etc/niwakube/auth.json)" localhost:8080/api/clusters | jq .
```

ログインは、Web UI と API を使う人を絞るためのもの。ミニPC に SSH で入れる人は、設定ファイルやデータディレクトリを直接読めるので、
ミニPC のアカウントの管理はこれまでどおり必要。

KVM の無い PC で UI だけを触るときは、VM を実際には作らない fake バックエンドで起動できる:

```bash
go run ./cmd/niwakubed --dev-fake-backend --data-dir /tmp/niwakube-dev --run-dir /tmp/niwakube-dev/run
```

### API

| メソッド | パス | 説明 |
|---|---|---|
| GET | `/api/host` | ホストの CPU・メモリ・ディスクと、VM に割り当てた量 (`usage` に最後に読んだ CPU の使用率・PSI など) |
| GET | `/api/update` | niwakubed の今のバージョン、最新のリリース、更新の進み具合 (下記「niwakubed の更新」) |
| POST | `/api/update` / `/api/update/rollback` | 最新のリリースに更新する / 前のバージョンに戻す。どちらも置き換えて再起動する (202) |
| POST | `/api/update/check` | GitHub で最新のリリースを調べ直す |
| GET | `/api/metrics` | ホストとノードの使用量の履歴 (`?range=1h\|6h\|24h\|7d`、`&cluster=<名前>` でそのクラスタだけ。下記) |
| GET | `/api/backends` | 使えるバックエンドの一覧 |
| GET | `/auth/providers` / `/auth/me` | ログインに使えるプロバイダー / ログインしている人 (ログインを使うときだけ。下記) |
| GET | `/auth/login/{provider}` | Google / GitHub のログインへ (`?next=/#/...` で戻り先) |
| POST | `/auth/logout` | ログアウト |
| GET | `/api/vms` | VM 一覧 (望ましい状態と現在の状態) |
| POST | `/api/vms` | VM を作成して起動する |
| GET | `/api/vms/{name}` | VM の詳細 |
| DELETE | `/api/vms/{name}` | VM を停止して削除する |
| POST | `/api/vms/{name}/start` | 起動 |
| POST | `/api/vms/{name}/stop` | 停止 (`?force=true` で強制停止) |
| GET | `/api/vms/{name}/serial` | シリアルコンソールのログ (`?bytes=N` で末尾 N バイト) |
| POST | `/api/vms/{name}/resize` | vCPU・メモリ・ディスクを変える (`{"cpus":4,"memoryMiB":8192,"diskGiB":50}`)。動いていれば止めて変えて起動し直す。ディスクは広げるだけ |
| GET | `/api/kthw` | Kubernetes The Hard Way の環境を作れるか (`available`、`reason`) と、作った 4 台 (`env`。無ければ `null`) |
| POST / DELETE | `/api/kthw` | 4 台 (jumpbox / server / node-0 / node-1) を Debian 13 で作る / 消す (下記「Kubernetes The Hard Way」) |
| POST | `/api/kthw/start` / `/api/kthw/stop` | 4 台を起動する / 止める |
| GET | `/api/kthw/chapters` / `/api/kthw/chapters/{id}` | 資料の章の一覧 (読み替えつき) / 章 (00〜13) の日本語訳を HTML にしたもの |
| GET | `/api/kthw/terminal` | WebSocket。jumpbox に root で入ったシェル |
| GET / POST | `/api/kthw/snapshots` | 章の終わりのスナップショットの一覧 / `{"chapter":"07"}` で保存する (202。4 台を止めて取り、また起動する) |
| POST / DELETE | `/api/kthw/snapshots/{chapter}/restore` / `/api/kthw/snapshots/{chapter}` | 章の終わりに戻す (202) / 消す |

```bash
curl -s -X POST localhost:8080/api/vms -d '{"name":"vm1","cpus":2,"memoryMiB":4096,"diskGiB":20}'
```

```bash
curl -s localhost:8080/api/vms/vm1
```

```bash
curl -s localhost:8080/api/vms/vm1/serial
```

```bash
sudo ssh -i /var/lib/niwakube/ssh/id_ed25519 ubuntu@172.30.0.10
```

```bash
curl -s -X DELETE localhost:8080/api/vms/vm1
```

`POST /api/vms` の項目 (省略時の既定値): `name` (必須)、`backend` (cloud-hypervisor)、`image` (ubuntu-26.04)、
`cpus` (2)、`memoryMiB` (4096)、`diskGiB` (20)、`sshAuthorizedKeys` (なし。`/var/lib/niwakube/ssh/id_ed25519.pub` は常に入る)。

### 仕組み

- VM ごとに `cloud-hypervisor --api-socket` を systemd の transient unit `niwakube-vm-<name>` として起動し、
  API socket (`/run/niwakube/<name>.sock`) に `vm.create` → `vm.boot` を送る
- niwakubed を止めたり再起動したりしても VM は動き続ける。ホストの再起動後は、niwakubed が起動時に
  「起動しているはずの VM」を起動し直す
- 状態は `/var/lib/niwakube/niwakube.db` (SQLite)、VM のファイルは `/var/lib/niwakube/vms/<name>/` にある
- 動きを見るには `journalctl -u niwakubed -f`、VM のプロセスは `systemctl status niwakube-vm-<name>`

## フェーズ2: クラスタの払い出し

**k3s**、**kubeadm**、**Talos** に対応 (コントロールプレーン 1 台 + ワーカー N 台)。

```bash
curl -s -X POST localhost:8080/api/clusters -d '{"name":"demo","distro":"k3s","workers":2}'
```

```bash
curl -s localhost:8080/api/clusters/demo | jq .status
```

`status.phase` が `ready` になったら kubeconfig を取得して使う (ホストから。LAN からの接続は今後対応):

```bash
curl -s localhost:8080/api/clusters/demo/kubeconfig > demo.kubeconfig
```

```bash
kubectl --kubeconfig demo.kubeconfig get nodes
```

```bash
curl -s -X DELETE localhost:8080/api/clusters/demo
```

| ディストリ | ノードの OS | 構築のしかた |
|---|---|---|
| k3s | Ubuntu 26.04 | `get.k3s.io` で server / agent をインストール |
| kubeadm | Ubuntu 26.04 | containerd と `pkgs.k8s.io` の kubeadm を入れて `kubeadm init` / `join` |
| talos | Talos Linux (nocloud イメージ) | niwakubed が machine config を生成して渡し、Talos API で etcd を bootstrap する |

Talos はシェルも SSH も無く、`talosctl` で操作する。talosconfig は `GET /api/clusters/{name}/talosconfig` で取得できる。
コンテナランタイムは runc のみ。イメージは `host-setup.sh` が Image Factory から取得する
(`TALOS_VERSIONS` で変更できる。niwakubed に組み込んだ Talos のバージョンと合わせること)。

```bash
curl -s -X POST localhost:8080/api/clusters -d '{"name":"tal","distro":"talos","workers":2}'
```

```bash
curl -s localhost:8080/api/clusters/tal/talosconfig > tal.talosconfig
```

```bash
talosctl --talosconfig tal.talosconfig dashboard
```

**CNI** は既定で **Cilium** (kube-proxy を eBPF で置き換え、Hubble の relay と UI も入れる)。`"cni":"flannel"` も選べる。

**コンテナランタイム** は既定で **runc**。crun と youki を追加で入れて既定にしたり、Pod ごとに `runtimeClassName` で選んだりできる
(入れたランタイムと同じ名前の RuntimeClass を作る)。

```bash
curl -s -X POST localhost:8080/api/clusters -d '{"name":"demo","runtime":{"default":"crun","install":["youki"]}}'
```

クラスタを作るときに省略した場合の既定値は、niwakubed の起動オプションで変えられる
(`deploy/niwakubed.service` の `ExecStart` に足す)。今の既定値は `GET /api/cluster-defaults` で確認できる。

| オプション | 既定値 | 説明 |
|---|---|---|
| `--default-cni` | `cilium` | `cilium` / `flannel` |
| `--default-runtime` | `runc` | `runc` / `crun` / `youki` |
| `--default-runtimes` | (なし) | 既定で追加するランタイム (カンマ区切り。例: `crun,youki`) |

```bash
niwakubed --listen 127.0.0.1:8080 --default-runtime crun --default-runtimes youki
```

Hubble UI はクラスタの中にあるので、ホストで port-forward して見る (LAN の PC からは SSH のポート転送を使う):

```bash
kubectl --kubeconfig demo.kubeconfig -n kube-system port-forward svc/hubble-ui 12000:80
```

| メソッド | パス | 説明 |
|---|---|---|
| GET | `/api/distros` | 使えるディストリビューションの一覧 |
| GET | `/api/cluster-defaults` | 省略したときの CNI とランタイム |
| GET | `/api/clusters` | クラスタ一覧 |
| POST | `/api/clusters` | クラスタを作成する (ノードを作って起動し、構築は VM の中で非同期に進む) |
| GET | `/api/clusters/{name}` | 詳細 (`status.phase`: provisioning / ready / degraded / stopping / stopped) |
| DELETE | `/api/clusters/{name}` | ノードをすべて削除する |
| POST | `/api/clusters/{name}/start` | すべてのノードを起動 (CP から) |
| POST | `/api/clusters/{name}/stop` | すべてのノードを正常停止 (ワーカーから) |
| POST | `/api/clusters/{name}/resize` | ロールのノードのサイズを変える (下記、202) |
| POST | `/api/clusters/{name}/scale` | ワーカーの台数を変える (`{"workers":3}`、下記、202) |
| GET / DELETE | `/api/cache` | コンテナイメージのキャッシュの大きさと使われ方 / 空にする (下記) |
| POST | `/api/cache/prune` | キャッシュの自動の削除を今すぐ行う (下記) |
| GET / POST | `/api/clusters/{name}/snapshots` | スナップショットの一覧 / 取る (`{"name":"..."}`、下記、202) |
| POST / DELETE | `/api/clusters/{name}/snapshots/{snap}[/restore]` | スナップショットに戻す (202) / 消す |
| GET | `/api/clusters/{name}/kubeconfig` | admin の kubeconfig |
| GET | `/api/clusters/{name}/talosconfig` | Talos の talosconfig (Talos のみ) |
| GET / POST / DELETE | `/api/clusters/{name}/forwards` | ホストのポートからクラスタへの転送 (下記) |
| GET | `/api/practice/problems` | 練習問題の一覧 (下記) |
| GET | `/api/handson/chapters` | CloudNative Days のハンズオンの章の一覧 (niwakube での読み替えつき、下記) |
| GET | `/api/handson/chapters/{id}` | 章の資料を HTML にしたもの (`?doc=README_CI.md` で章の中のほかのファイル) |
| GET | `/api/clusters/{name}/handson/progress` | ハンズオンの進み具合 (終えた章と時刻) |
| PUT | `/api/clusters/{name}/handson/progress/{chapter}` | `{"done":true}` 章を終えた / `{"done":false}` 取り消す |
| GET | `/api/o11y/chapters` / `/api/o11y/chapters/{id}` | 可観測性のハンズオンの章の一覧と使うアドオン / 章 (00〜07) の教材を HTML にしたもの (下記) |
| POST | `/api/practice/problems/{id}/setup` / `check` / `solve` | `{"cluster":"demo"}` 出題する / 採点する / 模範解答を当てる |

`POST /api/clusters` の項目 (省略時の既定値): `name` (必須、20 文字以内)、`distro` (k3s)、
`version` (既定は `stable`。k3s は `latest` や `v1.37.2+k3s1`、kubeadm は `v1.37` (その minor の最新) や `v1.37.2` も可)、`controlPlanes` (1。いまは 1 のみ)、`workers` (2)、
`controlPlane` / `worker` (`{"cpus":2,"memoryMiB":4096,"diskGiB":30}`)、`sshAuthorizedKeys`、
`cni` (`cilium` / `flannel`)、`hubble` (Cilium なら `true`)、`runtime.default` (`runc` / `crun` / `youki`)、
`runtime.install` (追加で入れるランタイム。既定にしたものは自動で入る)。

### systemd-nspawn のバックエンド (VM ではなくコンテナでノードを作る)

Intel VT-x / AMD-V の無い PC などでは、ノードを VM ではなく systemd-nspawn のコンテナで作れる。Docker は使わない。
ホスト 1 台につきバックエンドは 1 つ (VM とコンテナは混ぜない)。

```bash
sudo BACKEND=nspawn ./scripts/host-setup.sh
```

```bash
sudo systemctl restart niwakubed
```

host-setup.sh が `/etc/default/niwakubed` に `NIWAKUBED_OPTS="--backend=nspawn"` を書く。使い方 (API・Web UI) は VM と同じ。

- 使えるディストリは k3s・kubeadm・Talos。CNI は flannel のみ (既定でそうなる)
- Talos は公式のコンテナイメージ (`ghcr.io/siderolabs/talos:<バージョン>`) を初めて使うときにレジストリから取得する
  (Docker は使わない。niwakubed が自分で取得して展開する)
- vCPU とメモリは systemd の上限 (`CPUQuota` / `MemoryMax`)。kubelet にはホスト全体の CPU・メモリが見える。ディスクはホストと共有
- ノードは `machinectl list` で見える。`machinectl shell <ノード>` で中に入れる
- 仕組みは [docs/backends.md](docs/backends.md#実装-internalbackendnspawn)

### ノードのサイズを変える

クラスタの画面の「ノードのサイズを変える」(API では `POST /api/clusters/{name}/resize`) で、
ロール (コントロールプレーン / ワーカー) ごとに vCPU・メモリ・ディスクを変えられる。

```bash
curl -s -X POST localhost:8080/api/clusters/demo/resize -d '{"role":"worker","size":{"memoryMiB":8192,"diskGiB":50}}'
```

- ノードを 1 台ずつ、cordon → drain (DaemonSet 以外の Pod を eviction で移す) → 止めてサイズを変えて起動 →
  Ready に戻るのを待つ → uncordon の順に変える。進み具合はクラスタの `operation` に出る (`failed: ...` は失敗)
- ワーカーが 2 台以上ならサービスは止まらない。コントロールプレーンは 1 台なので、再起動中は API が使えない
- ディスクは広げるだけ。パーティションとファイルシステムは起動時に広がる (Ubuntu は cloud-init、Talos は自動)
- クラスタの構成も更新するので、これから足すノードも新しいサイズになる
- クラスタのノードは単体の VM の API (`/api/vms/{name}/resize`) では変えられない (drain しないため)

### ワーカーの台数を変える

クラスタの画面の「ワーカーの台数を変える」(API では `POST /api/clusters/{name}/scale`) で、作ったあとにワーカーを増やしたり減らしたりできる (0〜50 台)。

```bash
curl -s -X POST localhost:8080/api/clusters/demo/scale -d '{"workers":3}'
```

- 増やす: 空いている番号 (`<クラスタ>-worker-N`、IP は `172.30.<n>.20+N`) のワーカーを、クラスタを作ったときと同じ参加の設定
  (k3s のトークン、kubeadm の期限なしのブートストラップトークン、Talos の worker の設定) で作る。サイズは今のワーカーのサイズ
- 減らす: 番号の大きいワーカーから 1 台ずつ、cordon → drain → Node を消す → マシンを消す。
  Kubernetes の API に届かないときは、Node を残さないようにマシンを消さずに止まる (`failed: ...`)
- 消したワーカーのディスクのデータ (hostPath や local-path の PV) は残らない。NFS の PV は残る
- 進み具合はクラスタの `operation` に出る。クラスタが動いているときだけ変えられる

### コンテナイメージのキャッシュ

niwakubed はコンテナイメージのプルスルーキャッシュ (レジストリのミラー) を `172.30.0.1:5000` (ブリッジのアドレス。LAN には出ない) で動かす。
クラスタのノードの containerd は、docker.io・registry.k8s.io・ghcr.io・quay.io・gcr.io をこのキャッシュを通して取るので、
2 つ目からのクラスタの作成が速くなり、Docker Hub の取得回数の制限にもかかりにくい。

- レイヤーとマニフェストは中身のダイジェストで `/var/lib/niwakube/registry-cache/` に保存し、一度取ったものは上流に聞かない
- タグ (`latest` など) は 10 分使い回し、過ぎたら HEAD で確かめる (Docker Hub は HEAD を回数の制限に数えない)。
  上流に届かなければ、保存してあるものを返す (インターネットが切れても、取ったことのあるイメージでクラスタを作れる)
- 同じレイヤーを複数のノードが同時に取りにきても、上流からは 1 回だけ取る
- キャッシュが止まっていても、ノードは元のレジストリから取る。この機能より前に作ったクラスタは使わない
- 大きさと使われ方は `GET /api/cache`、空にするのは `DELETE /api/cache`。止めるときは `--registry-cache=false`
- 古いものは 1 時間ごとに自動で消す。使った時刻 (キャッシュから返した時刻) を覚えておき、
  - `--registry-cache-max-age` (既定 720h = 30 日) のあいだ使われていないレイヤーとマニフェストを消す
  - 合計が `--registry-cache-max-gib` (既定 30 GiB、0 で上限なし) を超えたら、使われていない順にその 9 割まで消す
  - キャッシュを置いたファイルシステムの空きが 1 割を切ったら、空きが 1 割に戻るまで使われていない順に消す (VM のディスクを優先する)
- 今すぐ整理するのは `POST /api/cache/prune`。消してしまったものは、次に使うときに上流から取り直す

```bash
curl -s localhost:8080/api/cache | jq .
```

### スナップショット

クラスタの画面の「スナップショット」(API では `POST /api/clusters/{name}/snapshots`) で、クラスタをまるごと保存し、
あとでその状態に戻せる。壊してみる練習 (etcd、kubelet、アップグレード) や、検証の前の保存に使う。

```bash
curl -s -X POST localhost:8080/api/clusters/demo/snapshots -d '{"name":"before-upgrade"}'
```

```bash
curl -s -X POST localhost:8080/api/clusters/demo/snapshots/before-upgrade/restore
```

- 取るときはクラスタをいったん止め (ワーカーから)、全ノードのデータと NFS の PV のディレクトリを複製して、また起動する。
  止めてから取るので、etcd を含めて整合した状態になる。止めている間 (1〜2 分) はクラスタを使えない
- 保存先は `/var/lib/niwakube/snapshots/<クラスタ>/<名前>/`。VM はディスク、コンテナは rootfs の差分とボリュームを複製する。
  XFS なら reflink で一瞬で終わり、容量はその後に変わった分しか使わない
- 戻すと、Kubernetes の中身・ノードの台数とサイズ・NFS のデータがその時点に戻る (あとで足したノードは消え、消したノードは戻る)
- 進み具合はクラスタの `operation` に出る。クラスタを消すと、そのスナップショットも消える
- 別の名前のクラスタとして複製することはできない (ノードの IP やホスト名が証明書と etcd に入っているため)

### リソースの使用量

上のバーの「リソース」で、ミニPC の CPU・メモリと、クラスタごとの使用量をグラフで見られる (1 時間 / 6 時間 / 24 時間 / 7 日)。
クラスタの画面にも、ノードごとのグラフと表が出る。

- ホストは `/proc/stat` (CPU)、`/proc/meminfo` (メモリ、スワップ)、`/proc/pressure/{cpu,memory}` (PSI: CPU やメモリを待たされていた時間の割合) を読む
- ノードは、どのバックエンドでも systemd-run の unit (`niwakube-vm-<名前>.service`) で動くので、その cgroup (v2) の
  `cpu.stat` の `usage_usec` と、`memory.current` から `inactive_file` を引いた量 (すぐに捨てられるページキャッシュを除いた working set) を読む。
  ゲストの中のエージェントは要らない
- 10 秒ごとに読み、1 時間までは 10 秒刻み、24 時間までは 1 分刻み、7 日までは 10 分刻み (それぞれの平均) で持つ。
  5 分ごとと niwakubed を止めるときに `<データディレクトリ>/metrics/metrics.json.gz` へ書き出し、起動したときに読み込むので、再起動しても 7 日分が残る
- 消したクラスタも、7 日のあいだはグラフに「削除済み」で残る
- VM (cloud-hypervisor) は、ゲストが一度使ったメモリをホストに返さない。ゲストの中で空いてもノードのメモリは減らないので、
  ここに出るのは「ホストからどれだけ取られているか」(ゲストの中の使用量とは違う)

| メソッド | パス | 説明 |
|---|---|---|
| GET | `/api/metrics` | `host` (ホストの点: `cpu` %、`mem` / `swap` MiB、`psiCpu` / `psiMem` / `psiMemFull` %)、`nodes` (ノードごとの点: `cpu` コア、`mem` MiB と、割り当て)、`current` (最後に読んだ値)。`step` は点の間隔 (秒) |

### niwakubed の更新

ダッシュボードの「niwakubed のバージョン」から、GitHub の最新のリリースに更新できる。新しいリリースがあると、上のバーに「更新があります」が出る。

- niwakubed は 6 時間ごとに (と「今すぐ調べる」で) GitHub の API で最新のリリースを調べる (`--update-check=false` で調べない)
- 更新すると、リリースからこのミニPC 用のバイナリ (`niwakubed-linux-<arch>`) と `SHA256SUMS` を取ってきてハッシュを確かめ、
  `--version` がリリースのタグを返すことも確かめてから、動いているバイナリ (`/usr/local/bin/niwakubed`) と置き換え、
  `systemctl restart niwakubed` で再起動する。VM / コンテナは別の unit なので止まらない (開いているターミナルは切れる)
- 前のバイナリは `/usr/local/bin/niwakubed.prev` に残り、「<前のバージョン> に戻す」でいつでも戻せる (もう一度戻すと、また新しい方になる)
- クラスタの操作中 (構築、サイズ・台数の変更、スナップショット) やアドオンを入れている間は、再起動で止まってしまうので更新できない
- systemd の unit (`deploy/niwakubed.service`) で動かしているときだけ使える。ソースからビルドしたもの (`v0.6.1-4-g1f66bdd`) は、
  そのタグより新しいリリースが出たときだけ更新を勧める

### アドオンのカタログ

クラスタの画面の「アドオン」から、よく使うものをボタン 1 つで入れられる。niwakubed がミニPC の helm を
クラスタの admin の kubeconfig で動かし、上流の Helm chart のそのときの最新を入れる (`helm upgrade --install --wait`)。
もう一度押すと最新の chart に上げ、「外す」で `helm uninstall` して、Namespace と、その Namespace の Service を呼ぶ
webhook の設定 (helm の外でアドオンが作り、残ったもの) も消す。

| アドオン | Namespace | メモリの目安 | niwakube での設定 |
|---|---|---|---|
| metrics-server | kube-system | 100 MiB | kubelet の自己署名の証明書を確かめない (`--kubelet-insecure-tls`)。k3s は組み込みなので出さない |
| cert-manager | cert-manager | 200 MiB | CRD も入れる |
| Argo CD | argocd | 1 GiB | 画面を http で出し、LoadBalancer の IP を付ける (Cilium / k3s) |
| kube-prometheus-stack | monitoring | 2 GiB | Grafana に LoadBalancer の IP を付ける。ほかの Namespace の ServiceMonitor も集める。Namespace を privileged にする (node-exporter) |
| Headlamp | headlamp | 128 MiB | 画面に LoadBalancer の IP を付ける。ログインのトークンは `kubectl -n headlamp create token headlamp` |
| Envoy Gateway | envoy-gateway-system | 512 MiB | Gateway API (experimental) と Envoy Gateway の CRD は、大きくて helm のリリースに入らないので、`gateway-crds-helm` を template して server-side apply で入れる |
| Kyverno | kyverno | 512 MiB | 外すときに Kyverno を止めて webhook を消させる (`webhooksCleanup`)。cleanup-controller の webhook の設定は残るので niwakube が消す |
| External Secrets Operator | external-secrets | 256 MiB | CRD も入れる |
| Loki + Alloy | logging | 768 MiB | Loki は 1 つの Pod (Monolithic) で、ログは emptyDir に 3 日分。Alloy (Promtail の後継) が全 Pod のログを API サーバーから読んで送る。kube-prometheus-stack の Grafana にデータソース Loki を足す |
| Istio (ambient) | istio-system | 768 MiB | base、istiod、istio-cni、ztunnel の 4 つの chart を入れる。CNI が flannel の kubeadm・k3s のクラスタだけ (Cilium は設定の変更が要る)。k3s では `global.platform=k3s` |

- ホストに helm が要る (`scripts/host-setup.sh` で入る)。helm のキャッシュは `<データディレクトリ>/helm`
- 画面のあるもの (Argo CD、Grafana、Headlamp) は、LoadBalancer の IP の URL をカードに出す。ミニPC から開け、LAN からは「ポートの転送」で届く。
  初期パスワードの取り方はカードの「使い方」にある。k3s では Traefik が 80・443 番を使っているので、Argo CD は 8080、Grafana は 3000、
  Headlamp は 4466 番で出す
- ハンズオン用のクラスタ (`cnd-handson`) では使えない (ハンズオンの手順で入れるため)
- 外しても CRD は残る (cert-manager、Argo CD、Prometheus Operator、Gateway API と Envoy Gateway の CRD)
- chart が複数あるもの (Loki + Alloy、Istio) は順に入れ、逆の順に外す。どれかが欠けているとカードに出す
- Grafana の sidecar はほかの Namespace のデータソースの ConfigMap も読む。kube-prometheus-stack を前に入れたクラスタで
  Loki のデータソースを出すには、kube-prometheus-stack の「最新に上げる」を押す

| メソッド | パス | 説明 |
|---|---|---|
| GET | `/api/clusters/{name}/addons` | カタログと、クラスタでの状態 (`state`: 空 / installing / uninstalling / installed / failed、chart のバージョン、画面の URL) |
| POST | `/api/clusters/{name}/addons/{id}` | 入れる (入っていれば最新に上げる)。裏で動かすので 202 |
| DELETE | `/api/clusters/{name}/addons/{id}` | 外す。202 |

### 練習問題 (CKA / CKAD / CKS / トラブルシューティング)

Web UI の「練習」で、本物のクラスタを使って CKA / CKAD / CKS の練習ができる。問題を開くと左に問題文、右にクラスタのターミナルが出る。
「出題する」で問題の Namespace を作り直し、kubectl で解いたら「採点」を押すと、項目ごとの合否と点数が出る。

**トラブルシューティングの課題** (6 問) では、niwakube がクラスタをわざと壊し、原因を探して直す。VM のノードを丸ごと持っている niwakube ならではの題材。

| 課題 | 壊すもの | クラスタ |
|---|---|---|
| コンテナランタイムが止まったワーカー | ワーカーの containerd を mask して止める | kubeadm |
| Service の名前が引けない | CoreDNS の設定のクラスタのドメインを書き間違える | kubeadm |
| Pod が Pending のまま動かない | kube-scheduler の static Pod のマニフェストを書き間違える | kubeadm |
| ディスクが足りなくなったワーカー | ワーカーのディスクを空き 7% まで埋める (DiskPressure) | kubeadm |
| API サーバーに届かなくなったワーカー | ワーカーの nftables で 6443 への通信を捨てる | kubeadm / k3s |
| Service からアプリに届かない | Service の selector と targetPort を間違える | どれでも |

壊したものは、ほかの問題を出すとき (全問の `cleanup`) に元に戻る。

**CKS の問題** (11 問) では、クラスタとノードの守りを固める。

| 問題 | 分野 | クラスタ |
|---|---|---|
| 既定で全部拒否し、必要な通信だけ許す (NetworkPolicy) | クラスタのセットアップ | どれでも (守らせる CNI) |
| ワーカーの kubelet を CIS Benchmark に合わせる | クラスタのセットアップ | kubeadm |
| ServiceAccount の権限を最小にする | クラスタの堅牢化 | kubeadm / k3s |
| kubelet がほかのノードを書き換えられないようにする (NodeRestriction) | クラスタの堅牢化 | kubeadm |
| AppArmor のプロファイルで書き込みを禁じる | システムの堅牢化 | kubeadm |
| Pod Security Admission の restricted を守らせる | マイクロサービスの脆弱性の最小化 | どれでも |
| etcd の Secret を暗号化する | マイクロサービスの脆弱性の最小化 | kubeadm |
| RuntimeClass で gVisor のサンドボックスを使う | マイクロサービスの脆弱性の最小化 | kubeadm |
| 決めたレジストリのイメージしか使わせない (ValidatingAdmissionPolicy) | サプライチェーンのセキュリティ | kubeadm / k3s |
| API サーバーの監査ログを有効にする | 監視、ログ、ランタイムセキュリティ | kubeadm |
| コンテナのファイルシステムを読み取り専用にする | 監視、ログ、ランタイムセキュリティ | どれでも |

- kube-apiserver の static Pod のマニフェストを書き換える問題 (監査ログ、暗号化、NodeRestriction) がある。
  出題のときに前回の解答を外す (暗号化はスナップショットで出題前に戻す) ので、練習用のクラスタで解く
- gVisor の問題は、出題のときにワーカーへ runsc を入れ、containerd に登録する (nested KVM は要らない)

- 問題は公開されている出題範囲に沿ったオリジナル (本物の試験問題ではない)。今は CKA の 8 問、CKAD の 12 問、CKS の 11 問、トラブルシューティングの 6 問
- CKA の問題の多くはノードに入って解く (etcd のバックアップと復元、kubelet の故障、static Pod、taint、drain、アップグレード)。kubeadm のクラスタで、
  ターミナルから `ssh cp` / `ssh worker` で入れる。ノードの鍵はクラスタを作るときに作るので、この機能より前に作ったクラスタでは使えない
- kubeadm のアップグレードの問題は、最新より 1 つ古いマイナーバージョン (`"version":"v1.36"` など) で作ったクラスタで出せる。
  最初の出題でスナップショットを取り、やり直すときはそれに戻す
- Helm の問題は、ターミナルの helm で `helm create` した chart を使う (外部の chart のリポジトリは使わない)。
  模範解答はノードで helm を動かすので、ノードに SSH できるクラスタ (k3s / kubeadm) で出せる
- 練習用のクラスタを 1 つ作っておくとよい (試験と同じ kubeadm、ワーカー 1 台以上がおすすめ)
- 問題の書き方と仕組みは [docs/practice.md](docs/practice.md)

### CloudNative Days のハンズオン

[cloudnativedaysjp/cnd-handson](https://github.com/cloudnativedaysjp/cnd-handson) (『一日で学ぶクラウドネイティブ技術実践ハンズオン』) を、
niwakube のクラスタで進められる。Web UI の上のメニューの「ハンズオン」から、クラスタを作り、資料とターミナルを並べた画面を開き、進み具合を見られる
(「クラスタを作る」で「CloudNative Days のハンズオン用にする」にチェックを入れてもよい。API は `"profile":"cnd-handson"`)。

- chapter_cluster-create で kind に入れるものを、クラスタの作成と一緒に入れる: kubeadm の Kubernetes v1.36 (CP 1 台 + ワーカー 2 台)、
  Gateway API の CRD、ハンズオンと同じ設定の Cilium 1.20、Envoy Gateway と Gateway `handson-gateway`
- kind のポートの割り当ての代わりに、ミニPC の 80・8080・8443・18080・18443 番を CP の NodePort に転送する (同時に 1 クラスタまで)
- クラスタの画面の「資料とターミナルを並べて開く」で、左にハンズオンの資料 (GitHub の README をミニPC が取ってきて表示)、右にターミナルを並べる。
  章ごとに niwakube での読み替えを資料の上に出し、コマンドは「ターミナルに貼る」で右に貼れる
- ターミナルのホームは閉じても残り、`*.example.com` はミニPC に向いている。helmfile・cilium・hubble は `scripts/host-setup.sh` が入れる (`HANDSON_TOOLS=` で入れない)
- 進み具合 (終えた章) をクラスタごとにミニPC に覚え、章のメニューとクラスタの画面に出す
- chapter_istio-ambient-mode の 2 つ目のクラスタ (Cilium 無し、kube-proxy あり、StorageClass `standard`、ホストの 28080 → Kiali) も、
  クラスタの画面のボタンで作れる (`"profile":"cnd-handson-ambient"`)。ハンズオン用のクラスタのターミナルでは、資料と同じ
  `kind-kind` / `kind-istio-ambient` のコンテキストで両方を使える
- 章ごとの読み替え (`helmfile sync -f helm/helmfile.yaml` は実行しない、`docker exec kind-worker` は `ssh worker` など) は [docs/cnd-handson.md](docs/cnd-handson.md)

### Kubernetes The Hard Way

[Kubernetes The Hard Way](https://github.com/kelseyhightower/kubernetes-the-hard-way) (Kelsey Hightower) を、niwakube の VM で進められる。
Web UI の上のメニューの「Hard Way」から、資料が求める 4 台 (jumpbox / server / node-0 / node-1) を作る (API は `POST /api/kthw`)。

- OS は資料の Debian 12 ではなく、最新の Debian 13 (trixie)。`scripts/host-setup.sh` が `images/debian-13.raw` を取ってくる
  (cloud-hypervisor のときだけ。`DEBIAN_IMAGES=` で取らない)。nspawn のバックエンドでは作れない
- 01 (4 台の用意) と、03 の下ごしらえ (4 台への root の SSH、jumpbox の root の鍵の配布、ホスト名、jumpbox の `/root/machines.txt`) は niwakube が済ませる。
  ミニPC から `sudo ssh -i /var/lib/niwakube/ssh/id_ed25519 root@<jumpbox の IP>` で入り、02 から進める
- 「資料とターミナルを並べて開く」で、左に資料の日本語訳 (原典の最新版を niwakube が訳したもの。コマンドは原文のまま)、右に jumpbox に root で入ったターミナルを並べる。
  章ごとに niwakube と Debian 13 での読み替えを資料の上に出す。訳文のライセンスは原文と同じ CC BY-NC-SA 4.0 (`internal/kthw/docs/ja/NOTICE.md`)
- 章を終えたところで「章の終わりを保存」すると 4 台を丸ごと保存し、あとからその章の終わりに戻せる (途中で壊してもやり直せる)
- 詳しくは [docs/kthw.md](docs/kthw.md)

### 可観測性のハンズオン

niwakube オリジナルのハンズオン。アドオンの kube-prometheus-stack と Loki + Alloy で、サンプルのアプリ (podinfo) を監視し、
わざと起こした障害 (エラーの増加・プロセスの異常終了・OOMKilled) をメトリクス・ログ・アラートで追いかける。

- Web UI の上のメニューの「ハンズオン」→「可観測性のハンズオン」で、左に教材 (00〜07)、右に選んだクラスタのターミナルを並べる。
  ターミナルの上に、使う 2 つのアドオンの状態が出て、そこから入れられる。どのディストリビューションのクラスタでも進められる (ワーカーのメモリは 4 GiB 以上がおすすめ)
- Prometheus・Loki・Alertmanager には、ターミナルから API サーバーの Service のプロキシで問い合わせる (ポートの転送は要らない)
- 教材のコマンドは E2E (`scripts/o11y-run.sh`) が実際のクラスタで通しで動かしている
- 詳しくは [docs/o11y.md](docs/o11y.md)

### Web UI のターミナル

クラスタの画面の「ターミナル」を押すと、ブラウザの中でそのクラスタの kubeconfig を設定したシェルが開く
(Talos のクラスタは talosconfig も)。`kubectl` (`k`)、`talosctl`、`helm` と Tab 補完が使え、`kubectl exec -it` や `edit` も動く。

- シェルは root では動かさない。`systemd-run` の一時ユーザー (DynamicUser) とサンドボックスで動き、
  OS は読み取り専用、`/var/lib/niwakube` (VM のディスクや秘密鍵) と `/run/niwakube`、`/home` は見えない
- kubeconfig は systemd の credential として渡し、ホーム (`/run/niwakube-term-*`) はセッションごとで、閉じると消える
  (ハンズオン用のクラスタは `/var/lib/niwakube-term/<クラスタ>-<作成時刻>` に残し、クラスタを消すと一緒に消す)
- WebSocket は Origin が Web UI と同じでなければ拒否する。同時に開けるのは 8 つまで
- kubectl / talosctl / helm は `scripts/host-setup.sh` が入れる (`KUBECTL_VERSION`、`TALOS_VERSIONS`、`HELM_VERSION` (既定は最新) で決め、SHA256 を確かめる)

### SSH でつないでいる PC から kubectl を使う

クラスタはミニPC の中の NAT (`172.30.0.0/16`) にあるので、PC からは SSH の SOCKS プロキシを通して使う。
Web UI のクラスタの画面の「SSH 経由用の kubeconfig」(API では `GET /api/clusters/{name}/kubeconfig?proxy=socks5://localhost:1080`)
は、`server` はそのままで `proxy-url: socks5://localhost:1080` を入れた kubeconfig を返す。

```bash
ssh -N -D 1080 -L 18080:localhost:8080 niwadmin@192.168.0.50
```

```bash
kubectl --kubeconfig k3s-1-ssh.kubeconfig get nodes
```

クラスタがいくつあっても SSH は 1 本でよい (どのクラスタも同じ SOCKS プロキシで届く)。
ダッシュボードでクラスタを選んで「選んだクラスタの kubeconfig (SSH 経由用)」を押すと、選んだクラスタを
1 つの kubeconfig にまとめてダウンロードできる (API では `GET /api/kubeconfig?cluster=a&cluster=b&proxy=socks5://localhost:1080`)。
クラスタごとに context が入るので、`kubectl config use-context <名前>` で切り替える。

Talos のクラスタは「SSH 経由用の talosconfig」(`GET /api/clusters/{name}/talosconfig?proxy=socks5://localhost:1080`) も使える。
各 context に `proxy-url` が入り、talosctl も同じ SOCKS プロキシを通して Talos API につなぐ
(talosctl は talosconfig の `proxy-url` に対応したバージョン (v1.14 以降) を使う)。

```bash
talosctl --talosconfig tal-ssh.talosconfig version
```

PC の `~/.ssh/config` に書いておくと `ssh -N niwak8s` だけでつながる:

```
Host niwak8s
    HostName 192.168.0.50
    User niwadmin
    DynamicForward 1080
    LocalForward 18080 localhost:8080
```

### LoadBalancer と LAN からの接続

Cilium のクラスタでは、`type: LoadBalancer` の Service に `172.30.N.100〜199` の IP が割り当てられる
(Cilium の LB IPAM と L2 アナウンス。niwakubed がクラスタの準備ができたあとに IP プールとポリシーを入れる。
範囲は `GET /api/clusters/{name}` の `loadBalancerPool`、適用状況は `addons` で確認できる)。
ミニPC (ホスト) からはその IP にそのまま届く。

自宅の LAN の PC からは NAT の内側にあるので、ホストのポートを転送する:

```bash
curl -s -X POST localhost:8080/api/clusters/demo/forwards -d '{"hostPort":8443,"ip":"172.30.1.100","port":443}'
```

これで `http(s)://<ミニPC の IP>:8443` が `172.30.1.100:443` に届く (nftables の専用テーブル `niwakube_fwd` の DNAT)。

| メソッド | パス | 説明 |
|---|---|---|
| GET | `/api/clusters/{name}/forwards` | 転送の一覧 |
| POST | `/api/clusters/{name}/forwards` | 追加 (`proto`: tcp / udp、`hostPort`、`ip` はクラスタのサブネット内、`port`) |
| DELETE | `/api/clusters/{name}/forwards/{proto}/{port}` | 削除 |

転送はクラスタを消すと一緒に消え、niwakubed の起動時に設定し直される。ホストに Docker が入っていると
FORWARD が DROP になるので、`DOCKER-USER` チェーンで `nkbr0` 向けの転送を許可すること。

### PV (永続ボリューム)

| StorageClass | 保存先 | 特徴 |
|---|---|---|
| `local-path` (既定) | ノードのディスク | k3s は組み込み、kubeadm / Talos は niwakubed が local-path-provisioner を入れる。ノードを消すとデータも消える |
| `niwakube-nfs` | ホストの `/var/lib/niwakube/nfs/<クラスタ名>` | ホストの NFS サーバー + csi-driver-nfs。ノードを作り直してもデータが残り、`ReadWriteMany` も使える |

```yaml
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: data
spec:
  storageClassName: niwakube-nfs
  accessModes: [ReadWriteMany]
  resources:
    requests:
      storage: 1Gi
```

NFS サーバーは `host-setup.sh` が用意する (`/var/lib/niwakube/nfs` を `172.30.0.0/16` に公開)。PV ごとに
`<namespace>-<PVC 名>-<PV 名>` のサブディレクトリができるので、ホストから中身を確認・バックアップできる。
**クラスタを削除すると、そのクラスタの NFS のディレクトリも削除される。**

### 仕組み

- クラスタ N には `172.30.N.0/24` を割り当てる。CP は `.11`、ワーカーは `.21` から順に使う (`.10` は将来の VIP 用)
- CA などの秘密情報は niwakubed が作り、cloud-init で CP に渡す (k3s は「カスタム CA」、kubeadm は `/etc/kubernetes/pki` に事前に置く)。
  そのため niwakubed が admin の kubeconfig を自分で発行でき、VM に SSH して取りに行く必要がない
- `status` は取得のたびに API サーバー (`/api/v1/nodes`) に問い合わせて、Ready なノードを数える
- クラスタに属する VM は `/api/vms` に `cluster` / `role` 付きで表示される。単体では削除できない

## CI

| ワークフロー | 内容 |
|---|---|
| `CI` (`.github/workflows/ci.yml`) | `go vet` / `gofmt` / `go test -race` / shellcheck、linux/amd64・arm64 のバイナリをビルドして Artifacts に保存。`v*` のタグを push すると Release を作ってバイナリと `SHA256SUMS` を添付する (タグが main に入っているコミットを指していなければ、Release を作らずに失敗する) |
| `E2E (KVM)` (`.github/workflows/e2e.yml`) | ランナーの `/dev/kvm` を使い (nested virtualization)、実際に VM を作って試す。`VM` ジョブは `test-vm.sh` と `scripts/e2e.sh`、`Cluster` と `nspawn` のジョブは `scripts/e2e-cluster.sh` で k3s・kubeadm・Talos のクラスタを作り、Deployment・Service・クラスタ内 DNS・LoadBalancer・PV まで確かめる。ワーカーのサイズと台数の変更、スナップショットは時間がかかるので `Cluster (k3s, cilium, runc)` だけで試す (`LIFECYCLE=1`)。`Kubernetes The Hard Way` のジョブは `scripts/e2e-kthw.sh` で Debian 13 の 4 台を作り、資料の 01〜03 の確認と、02〜12 のコマンド (`scripts/kthw-run.sh`) をスモークテストまで通しで動かす。`Cluster (talos, cilium, runc)` は、kube-prometheus-stack と Loki を入れたあとに、可観測性のハンズオンの教材のコマンド (`scripts/o11y-run.sh`) を通しで動かす (`O11Y=1`) |

E2E は実機でも同じスクリプトで試せる (`host-setup.sh` を済ませておくこと):

```bash
make e2e
```

```bash
make e2e-cluster DISTRO=k3s
```

```bash
make e2e-cluster DISTRO=k3s LIFECYCLE=1
```

```bash
make e2e-kthw
```
