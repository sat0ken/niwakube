# 前提条件

このラボでは、このチュートリアルを進めるために必要なマシンの要件を確認します。

## 仮想マシンまたは物理マシン

このチュートリアルには、Debian 12 (bookworm) が動作する ARM64 または AMD64 の仮想マシンまたは物理マシンが 4 台必要です。次の表は、4 台のマシンと、それぞれに必要な CPU、メモリ、ストレージを示しています。

| 名前    | 説明                   | CPU | RAM   | ストレージ |
|---------|------------------------|-----|-------|---------|
| jumpbox | 管理用ホスト           | 1   | 512MB | 10GB    |
| server  | Kubernetes サーバー    | 1   | 2GB   | 20GB    |
| node-0  | Kubernetes ワーカーノード | 1   | 2GB   | 20GB    |
| node-1  | Kubernetes ワーカーノード | 1   | 2GB   | 20GB    |

マシンをどのように用意するかは自由です。唯一の要件は、マシンのスペックと OS のバージョンを含め、各マシンが上記のシステム要件を満たしていることです。4 台のマシンをすべて用意したら、`/etc/os-release` ファイルを表示して OS の要件を満たしていることを確認します。

```bash
cat /etc/os-release
```

次のような出力が表示されるはずです。

```text
PRETTY_NAME="Debian GNU/Linux 12 (bookworm)"
NAME="Debian GNU/Linux"
VERSION_ID="12"
VERSION="12 (bookworm)"
VERSION_CODENAME=bookworm
ID=debian
```

次へ: [jumpbox のセットアップ](02-jumpbox.md)
