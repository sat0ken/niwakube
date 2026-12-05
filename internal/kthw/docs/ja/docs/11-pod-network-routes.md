# Pod のネットワークルートの設定

ノードにスケジュールされた Pod には、そのノードの Pod CIDR 範囲から IP アドレスが割り当てられます。現時点では、ネットワークの[ルート](https://cloud.google.com/compute/docs/vpc/routes)が設定されていないため、Pod は別のノードで動いている Pod と通信できません。

このラボでは、ワーカーノードごとに、そのノードの Pod CIDR 範囲をノードの内部 IP アドレスに対応づけるルートを作成します。

> Kubernetes のネットワークモデルを実装する方法は[ほかにもあります](https://kubernetes.io/docs/concepts/cluster-administration/networking/#how-to-achieve-this)。

## ルーティングテーブル

このセクションでは、`kubernetes-the-hard-way` VPC ネットワークにルートを作成するために必要な情報を集めます。

各ワーカーインスタンスの内部 IP アドレスと Pod CIDR 範囲を取得します:

```bash
{
  SERVER_IP=$(grep server machines.txt | cut -d " " -f 1)
  NODE_0_IP=$(grep node-0 machines.txt | cut -d " " -f 1)
  NODE_0_SUBNET=$(grep node-0 machines.txt | cut -d " " -f 4)
  NODE_1_IP=$(grep node-1 machines.txt | cut -d " " -f 1)
  NODE_1_SUBNET=$(grep node-1 machines.txt | cut -d " " -f 4)
}
```

```bash
ssh root@server <<EOF
  ip route add ${NODE_0_SUBNET} via ${NODE_0_IP}
  ip route add ${NODE_1_SUBNET} via ${NODE_1_IP}
EOF
```

```bash
ssh root@node-0 <<EOF
  ip route add ${NODE_1_SUBNET} via ${NODE_1_IP}
EOF
```

```bash
ssh root@node-1 <<EOF
  ip route add ${NODE_0_SUBNET} via ${NODE_0_IP}
EOF
```

## 動作確認

```bash
ssh root@server ip route
```

```text
default via XXX.XXX.XXX.XXX dev ens160 
10.200.0.0/24 via XXX.XXX.XXX.XXX dev ens160 
10.200.1.0/24 via XXX.XXX.XXX.XXX dev ens160 
XXX.XXX.XXX.0/24 dev ens160 proto kernel scope link src XXX.XXX.XXX.XXX 
```

```bash
ssh root@node-0 ip route
```

```text
default via XXX.XXX.XXX.XXX dev ens160 
10.200.1.0/24 via XXX.XXX.XXX.XXX dev ens160 
XXX.XXX.XXX.0/24 dev ens160 proto kernel scope link src XXX.XXX.XXX.XXX 
```

```bash
ssh root@node-1 ip route
```

```text
default via XXX.XXX.XXX.XXX dev ens160 
10.200.0.0/24 via XXX.XXX.XXX.XXX dev ens160 
XXX.XXX.XXX.0/24 dev ens160 proto kernel scope link src XXX.XXX.XXX.XXX 
```


次へ: [スモークテスト](12-smoke-test.md)
