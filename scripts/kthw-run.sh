#!/usr/bin/env bash
# shellcheck disable=SC2016,SC2029,SC2034,SC2035,SC2046,SC2048,SC2086,SC2087,SC2155,SC2162
# 資料のコマンドをそのまま写すので、資料の書き方 (クォート無しなど) への警告は止める。ほかのマシンに渡すコマンドは向こうで展開させる
# Kubernetes The Hard Way の 02〜12 のコマンドを、資料のとおりの順に jumpbox で動かす (E2E 用)。
# Debian 13 で資料がそのまま通るかを確かめ、通らないところは「niwakube:」の印を付けて直す
# (直したところは docs/kthw.md と Web UI の章の注意に書く)。
#
# jumpbox の root で、ホーム (/root) から動かす。03 のホスト名と hosts は scripts/e2e-kthw.sh が済ませている。
#   scp scripts/kthw-run.sh root@jumpbox: && ssh root@jumpbox bash kthw-run.sh
set -euo pipefail

chapter() { printf '\n\e[1;35m=== %s\e[0m\n' "$*"; }
cd /root

chapter "02 Set Up The Jumpbox"
{
  apt-get update
  apt-get -y install wget curl vim openssl git
}
git clone --depth 1 \
  https://github.com/kelseyhightower/kubernetes-the-hard-way.git
cd kubernetes-the-hard-way
pwd
wget -q --show-progress \
  --https-only \
  --timestamping \
  -P downloads \
  -i downloads-$(dpkg --print-architecture).txt
ls -oh downloads
{
  ARCH=$(dpkg --print-architecture)
  mkdir -p downloads/{client,cni-plugins,controller,worker}
  tar -xvf downloads/crictl-v1.32.0-linux-${ARCH}.tar.gz \
    -C downloads/worker/
  tar -xvf downloads/containerd-2.1.0-beta.0-linux-${ARCH}.tar.gz \
    --strip-components 1 \
    -C downloads/worker/
  tar -xvf downloads/cni-plugins-linux-${ARCH}-v1.6.2.tgz \
    -C downloads/cni-plugins/
  tar -xvf downloads/etcd-v3.6.0-rc.3-linux-${ARCH}.tar.gz \
    -C downloads/ \
    --strip-components 1 \
    etcd-v3.6.0-rc.3-linux-${ARCH}/etcdctl \
    etcd-v3.6.0-rc.3-linux-${ARCH}/etcd
  mv downloads/{etcdctl,kubectl} downloads/client/
  mv downloads/{etcd,kube-apiserver,kube-controller-manager,kube-scheduler} \
    downloads/controller/
  mv downloads/{kubelet,kube-proxy} downloads/worker/
  mv downloads/runc.${ARCH} downloads/worker/runc
}
rm -rf downloads/*gz
{
  chmod +x downloads/{client,cni-plugins,controller,worker}/*
}
{
  cp downloads/client/kubectl /usr/local/bin/
}
kubectl version --client

chapter "03 Provisioning Compute Resources"
# niwakube: machines.txt は niwakube が /root に置いている
cp ~/machines.txt .
cat machines.txt
while read IP FQDN HOST SUBNET; do
  ssh -n root@${IP} hostname
done < machines.txt
# 「Hostnames」と「Host Lookup Table」は scripts/e2e-kthw.sh が資料のとおりに済ませている
grep -A3 "Kubernetes The Hard Way" /etc/hosts

chapter "04 Provisioning a CA and Generating TLS Certificates"
cat ca.conf >/dev/null
{
  openssl genrsa -out ca.key 4096
  openssl req -x509 -new -sha512 -noenc \
    -key ca.key -days 3653 \
    -config ca.conf \
    -out ca.crt
}
certs=(
  "admin" "node-0" "node-1"
  "kube-proxy" "kube-scheduler"
  "kube-controller-manager"
  "kube-api-server"
  "service-accounts"
)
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
ls -1 *.crt *.key *.csr
for host in node-0 node-1; do
  ssh root@${host} mkdir /var/lib/kubelet/

  scp ca.crt root@${host}:/var/lib/kubelet/

  scp ${host}.crt \
    root@${host}:/var/lib/kubelet/kubelet.crt

  scp ${host}.key \
    root@${host}:/var/lib/kubelet/kubelet.key
done
scp \
  ca.key ca.crt \
  kube-api-server.key kube-api-server.crt \
  service-accounts.key service-accounts.crt \
  root@server:~/

chapter "05 Generating Kubernetes Configuration Files for Authentication"
for host in node-0 node-1; do
  kubectl config set-cluster kubernetes-the-hard-way \
    --certificate-authority=ca.crt \
    --embed-certs=true \
    --server=https://server.kubernetes.local:6443 \
    --kubeconfig=${host}.kubeconfig

  kubectl config set-credentials system:node:${host} \
    --client-certificate=${host}.crt \
    --client-key=${host}.key \
    --embed-certs=true \
    --kubeconfig=${host}.kubeconfig

  kubectl config set-context default \
    --cluster=kubernetes-the-hard-way \
    --user=system:node:${host} \
    --kubeconfig=${host}.kubeconfig

  kubectl config use-context default \
    --kubeconfig=${host}.kubeconfig
done
for name in kube-proxy kube-controller-manager kube-scheduler; do
  # 資料は 3 つを別々のブロックで書いている (中身は名前だけが違う)
  kubectl config set-cluster kubernetes-the-hard-way \
    --certificate-authority=ca.crt \
    --embed-certs=true \
    --server=https://server.kubernetes.local:6443 \
    --kubeconfig=${name}.kubeconfig

  kubectl config set-credentials system:${name} \
    --client-certificate=${name}.crt \
    --client-key=${name}.key \
    --embed-certs=true \
    --kubeconfig=${name}.kubeconfig

  kubectl config set-context default \
    --cluster=kubernetes-the-hard-way \
    --user=system:${name} \
    --kubeconfig=${name}.kubeconfig

  kubectl config use-context default \
    --kubeconfig=${name}.kubeconfig
done
{
  kubectl config set-cluster kubernetes-the-hard-way \
    --certificate-authority=ca.crt \
    --embed-certs=true \
    --server=https://127.0.0.1:6443 \
    --kubeconfig=admin.kubeconfig

  kubectl config set-credentials admin \
    --client-certificate=admin.crt \
    --client-key=admin.key \
    --embed-certs=true \
    --kubeconfig=admin.kubeconfig

  kubectl config set-context default \
    --cluster=kubernetes-the-hard-way \
    --user=admin \
    --kubeconfig=admin.kubeconfig

  kubectl config use-context default \
    --kubeconfig=admin.kubeconfig
}
for host in node-0 node-1; do
  ssh root@${host} "mkdir -p /var/lib/{kube-proxy,kubelet}"

  scp kube-proxy.kubeconfig \
    root@${host}:/var/lib/kube-proxy/kubeconfig \

  scp ${host}.kubeconfig \
    root@${host}:/var/lib/kubelet/kubeconfig
done
scp admin.kubeconfig \
  kube-controller-manager.kubeconfig \
  kube-scheduler.kubeconfig \
  root@server:~/

chapter "06 Generating the Data Encryption Config and Key"
export ENCRYPTION_KEY=$(head -c 32 /dev/urandom | base64)
envsubst < configs/encryption-config.yaml \
  > encryption-config.yaml
scp encryption-config.yaml root@server:~/

chapter "07 Bootstrapping the etcd Cluster"
scp \
  downloads/controller/etcd \
  downloads/client/etcdctl \
  units/etcd.service \
  root@server:~/
ssh root@server bash -se <<'ON_SERVER'
set -euo pipefail
{
  mv etcd etcdctl /usr/local/bin/
}
{
  mkdir -p /etc/etcd /var/lib/etcd
  chmod 700 /var/lib/etcd
  cp ca.crt kube-api-server.key kube-api-server.crt \
    /etc/etcd/
}
mv etcd.service /etc/systemd/system/
{
  systemctl daemon-reload
  systemctl enable etcd
  systemctl start etcd
}
etcdctl member list
ON_SERVER

chapter "08 Bootstrapping the Kubernetes Control Plane"
scp \
  downloads/controller/kube-apiserver \
  downloads/controller/kube-controller-manager \
  downloads/controller/kube-scheduler \
  downloads/client/kubectl \
  units/kube-apiserver.service \
  units/kube-controller-manager.service \
  units/kube-scheduler.service \
  configs/kube-scheduler.yaml \
  configs/kube-apiserver-to-kubelet.yaml \
  root@server:~/
ssh root@server bash -se <<'ON_SERVER'
set -euo pipefail
mkdir -p /etc/kubernetes/config
{
  mv kube-apiserver \
    kube-controller-manager \
    kube-scheduler kubectl \
    /usr/local/bin/
}
{
  mkdir -p /var/lib/kubernetes/

  mv ca.crt ca.key \
    kube-api-server.key kube-api-server.crt \
    service-accounts.key service-accounts.crt \
    encryption-config.yaml \
    /var/lib/kubernetes/
}
mv kube-apiserver.service \
  /etc/systemd/system/kube-apiserver.service
mv kube-controller-manager.kubeconfig /var/lib/kubernetes/
mv kube-controller-manager.service /etc/systemd/system/
mv kube-scheduler.kubeconfig /var/lib/kubernetes/
mv kube-scheduler.yaml /etc/kubernetes/config/
mv kube-scheduler.service /etc/systemd/system/
{
  systemctl daemon-reload

  systemctl enable kube-apiserver \
    kube-controller-manager kube-scheduler

  systemctl start kube-apiserver \
    kube-controller-manager kube-scheduler
}
# 資料は「10 秒ほど待つ」
for i in $(seq 1 60); do
  kubectl cluster-info --kubeconfig admin.kubeconfig >/dev/null 2>&1 && break
  sleep 2
done
systemctl is-active kube-apiserver
kubectl cluster-info \
  --kubeconfig admin.kubeconfig
kubectl apply -f kube-apiserver-to-kubelet.yaml \
  --kubeconfig admin.kubeconfig
ON_SERVER
curl --cacert ca.crt \
  https://server.kubernetes.local:6443/version

chapter "09 Bootstrapping the Kubernetes Worker Nodes"
for HOST in node-0 node-1; do
  SUBNET=$(grep ${HOST} machines.txt | cut -d " " -f 4)
  sed "s|SUBNET|$SUBNET|g" \
    configs/10-bridge.conf > 10-bridge.conf

  sed "s|SUBNET|$SUBNET|g" \
    configs/kubelet-config.yaml > kubelet-config.yaml

  scp 10-bridge.conf kubelet-config.yaml \
  root@${HOST}:~/
done
for HOST in node-0 node-1; do
  scp \
    downloads/worker/* \
    downloads/client/kubectl \
    configs/99-loopback.conf \
    configs/containerd-config.toml \
    configs/kube-proxy-config.yaml \
    units/containerd.service \
    units/kubelet.service \
    units/kube-proxy.service \
    root@${HOST}:~/
done
for HOST in node-0 node-1; do
  # niwakube: 送り先の ~/cni-plugins/ が無いと scp が失敗するので先に作る
  ssh root@${HOST} mkdir -p cni-plugins
  scp \
    downloads/cni-plugins/* \
    root@${HOST}:~/cni-plugins/
done
for HOST in node-0 node-1; do
  ssh root@${HOST} bash -se <<'ON_NODE'
set -euo pipefail
{
  apt-get update
  apt-get -y install socat conntrack ipset kmod
}
swapon --show
swapoff -a
mkdir -p \
  /etc/cni/net.d \
  /opt/cni/bin \
  /var/lib/kubelet \
  /var/lib/kube-proxy \
  /var/lib/kubernetes \
  /var/run/kubernetes
{
  mv crictl kube-proxy kubelet runc \
    /usr/local/bin/
  mv containerd containerd-shim-runc-v2 containerd-stress /bin/
  mv cni-plugins/* /opt/cni/bin/
}
mv 10-bridge.conf 99-loopback.conf /etc/cni/net.d/
{
  modprobe br-netfilter
  echo "br-netfilter" >> /etc/modules-load.d/modules.conf
}
{
  echo "net.bridge.bridge-nf-call-iptables = 1" \
    >> /etc/sysctl.d/kubernetes.conf
  echo "net.bridge.bridge-nf-call-ip6tables = 1" \
    >> /etc/sysctl.d/kubernetes.conf
  sysctl -p /etc/sysctl.d/kubernetes.conf
}
{
  mkdir -p /etc/containerd/
  mv containerd-config.toml /etc/containerd/config.toml
  mv containerd.service /etc/systemd/system/
}
{
  mv kubelet-config.yaml /var/lib/kubelet/
  mv kubelet.service /etc/systemd/system/
}
{
  mv kube-proxy-config.yaml /var/lib/kube-proxy/
  mv kube-proxy.service /etc/systemd/system/
}
{
  systemctl daemon-reload
  systemctl enable containerd kubelet kube-proxy
  systemctl start containerd kubelet kube-proxy
}
sleep 5
# niwakube: 起動した直後は containerd を待つ kubelet が一度落ちて再起動し、activating と出ることがあるので、active になるまで待つ
for i in $(seq 1 30); do
  systemctl is-active --quiet kubelet && break
  sleep 2
done
systemctl is-active kubelet
ON_NODE
done
for i in $(seq 1 60); do
  [[ $(ssh root@server "kubectl get nodes --kubeconfig admin.kubeconfig --no-headers 2>/dev/null" | grep -c ' Ready ') == 2 ]] && break
  sleep 5
done
ssh root@server \
  "kubectl get nodes \
  --kubeconfig admin.kubeconfig"
[[ $(ssh root@server "kubectl get nodes --kubeconfig admin.kubeconfig --no-headers" | grep -c ' Ready ') == 2 ]]

chapter "10 Configuring kubectl for Remote Access"
curl --cacert ca.crt \
  https://server.kubernetes.local:6443/version
{
  kubectl config set-cluster kubernetes-the-hard-way \
    --certificate-authority=ca.crt \
    --embed-certs=true \
    --server=https://server.kubernetes.local:6443

  kubectl config set-credentials admin \
    --client-certificate=admin.crt \
    --client-key=admin.key

  kubectl config set-context kubernetes-the-hard-way \
    --cluster=kubernetes-the-hard-way \
    --user=admin

  kubectl config use-context kubernetes-the-hard-way
}
kubectl version
kubectl get nodes

chapter "11 Provisioning Pod Network Routes"
{
  SERVER_IP=$(grep server machines.txt | cut -d " " -f 1)
  NODE_0_IP=$(grep node-0 machines.txt | cut -d " " -f 1)
  NODE_0_SUBNET=$(grep node-0 machines.txt | cut -d " " -f 4)
  NODE_1_IP=$(grep node-1 machines.txt | cut -d " " -f 1)
  NODE_1_SUBNET=$(grep node-1 machines.txt | cut -d " " -f 4)
}
echo "server: $SERVER_IP"
ssh root@server <<EOF
  ip route add ${NODE_0_SUBNET} via ${NODE_0_IP}
  ip route add ${NODE_1_SUBNET} via ${NODE_1_IP}
EOF
ssh root@node-0 <<EOF
  ip route add ${NODE_1_SUBNET} via ${NODE_1_IP}
EOF
ssh root@node-1 <<EOF
  ip route add ${NODE_0_SUBNET} via ${NODE_0_IP}
EOF
ssh root@server ip route
ssh root@node-0 ip route
ssh root@node-1 ip route

chapter "12 Smoke Test"
kubectl create secret generic kubernetes-the-hard-way \
  --from-literal="mykey=mydata"
ssh root@server \
    'etcdctl get /registry/secrets/default/kubernetes-the-hard-way | hexdump -C' | tee etcd-secret.txt
grep -q 'k8s:enc:aescbc:v1:key1' <(tr -d '\n' < etcd-secret.txt | sed 's/  */ /g') || grep -q 'aescbc' etcd-secret.txt
kubectl create deployment nginx \
  --image=nginx:latest
kubectl rollout status deployment/nginx --timeout=300s
kubectl get pods -l app=nginx
POD_NAME=$(kubectl get pods -l app=nginx \
  -o jsonpath="{.items[0].metadata.name}")
kubectl port-forward $POD_NAME 8080:80 >/tmp/port-forward.log 2>&1 &
PF=$!
sleep 5
curl --head http://127.0.0.1:8080
kill $PF
kubectl logs $POD_NAME
kubectl exec -i $POD_NAME -- nginx -v
kubectl expose deployment nginx \
  --port 80 --type NodePort
NODE_PORT=$(kubectl get svc nginx \
  --output=jsonpath='{range .spec.ports[0]}{.nodePort}')
NODE_NAME=$(kubectl get pods \
  -l app=nginx \
  -o jsonpath="{.items[0].spec.nodeName}")
for i in $(seq 1 30); do
  curl -sfI http://${NODE_NAME}:${NODE_PORT} >/dev/null && break
  sleep 2
done
curl -I http://${NODE_NAME}:${NODE_PORT}

chapter "done"
echo "Kubernetes The Hard Way: 02〜12 がすべて通りました"
