# PACE: modified kubelet (Kubernetes v1.28.15)

이 저장소는 Kubernetes v1.28.15에 PACE의 kuberuntime 수정을 더한 것입니다.
커널 쪽(브리지 훅, PACE Driver `pace.ko`)은 [qCon--orin-v5.15-](https://github.com/hyunjinis/qCon--orin-v5.15-)에 있습니다.

## 수정한 부분

upstream v1.28.15(이 저장소의 커밋 `9d9e08b`)와의 차이는 다음 명령으로 확인할 수 있습니다.

```bash
git diff 9d9e08b -- pkg/kubelet
```

| 파일 | 내용 |
|---|---|
| `pkg/kubelet/pace/pace.go` | `/proc/oslab` 접근 (vif 찾기, `image_size`·`bandwidth`·`latency`·annotation 값 쓰기) |
| `pkg/kubelet/kuberuntime/kuberuntime_pace.go` | Pod의 호스트 쪽 veth 찾기, 이미지 크기 조회, 관리 대상 판단 |
| `pkg/kubelet/kuberuntime/kuberuntime_container.go` | `startContainer()`: 이미지 pull 후 `paceRecordImageSize()` 호출 (`bandwidth`, `latency`, `image_size` 기록) |
| `pkg/kubelet/kuberuntime/kuberuntime_manager.go` | `SyncPod()`: Sandbox 생성 후 `paceApplyAnnotations()` 호출 |
| `pkg/scheduler/framework/plugins/pacebandwidth/pace_bandwidth.go` | (pending 브랜치) kube-scheduler Filter 플러그인 `PaceBandwidth` |
| `pkg/scheduler/framework/plugins/names/names.go`, `registry.go` | (pending 브랜치) `PaceBandwidth` 이름과 등록 |

## 동작

1. Pod의 veth가 `cni0`에 붙으면 PACE Driver가 `/proc/oslab/vif<N>`을 만듭니다.
2. kubelet은 관리 대상 Pod에 대해 다음을 처리합니다. 관리 대상은 Pod 네트워크를 쓰고(hostNetwork 아님) namespace가 `kube-system`이 아닌 Pod입니다.
   - containerd의 verbose PodSandboxStatus(CNI 결과)에서 Pod의 호스트 쪽 veth 이름을 찾습니다.
   - `ifname`이 그 veth와 같은 vif를 찾습니다.
   - Pod annotation `pace/bandwidth`(예: `300M`)와 `pace/latency`(예: `150ms`)가 있으면 그 vif의 `bandwidth`(Mbps)와 `latency`(ms)에 씁니다.
   - 마지막으로 그 vif의 `image_size`에 이미지 크기를 씁니다.
3. annotation `example.com/weight`, `example.com/min_rate`, `example.com/max_rate`이 있으면 같은 vif에 씁니다. Priority Mapper 없이 수동으로 테스트할 때 사용합니다.

## 빌드 및 교체 (Jetson, linux/arm64)

```bash
make WHAT=cmd/kubelet
```

```bash
sudo systemctl stop kubelet && sudo cp /usr/bin/kubelet /usr/bin/kubelet.orig && sudo install -m 755 _output/bin/kubelet /usr/bin/kubelet && sudo systemctl start kubelet
```

## 확인

```bash
for d in /proc/oslab/vif*; do echo "$d $(cat $d/ifname) $(cat $d/image_size) $(cat $d/bandwidth) $(cat $d/latency)"; done
```

```bash
journalctl -u kubelet | grep "PACE:"
```

## kube-scheduler: 링크 용량을 넘으면 Pending (pending 브랜치)

Pod annotation `pace/bandwidth`(목표 대역폭)와 `pace/latency`(목표 지연시간)로 Pod의 목표 속도를 정하고, 노드에 이미 있는 Pod들의 목표 속도 합과 더해 노드의 링크 용량을 넘으면 그 노드에 올리지 않습니다. 올릴 노드가 없으면 Pod는 Pending이 됩니다.

- 목표 속도 = max(`pace/bandwidth`, `pace/latency`로 계산한 Rmin)
  - `pace/bandwidth`: `300M`처럼 씁니다 (Mbps). `1G` = 1000 Mbps
  - `pace/latency`: `150ms`처럼 씁니다. Rmin은 논문 Eq. 2이고, 상수(`PAYLOAD`, `HEADER`, `MSG_SIZE`, `DELTA_Q`)는 Priority Mapper와 같습니다.
- 링크 용량: 노드 annotation `pace/bandwidth`. 이 annotation이 없는 노드는 검사하지 않습니다.
- Pod가 삭제되면 Pending인 Pod를 다시 스케줄링합니다. config2(600/300/200)에서는 c1(600)과 c3(200)이 올라가고, c2(300)는 c1이 삭제될 때까지 Pending입니다.
- 우선순위가 같은 Pod는 선점(preemption)하지 않으므로 이미 실행 중인 Pod가 밀려나지 않습니다.

### 빌드

master 노드의 아키텍처로 빌드합니다.

```bash
make WHAT=cmd/kube-scheduler KUBE_BUILD_PLATFORMS=linux/arm64
```

master가 x86이면 `KUBE_BUILD_PLATFORMS=linux/amd64`로 빌드합니다. 결과는 `_output/local/bin/linux/<arch>/kube-scheduler`입니다.

### 설치 (master, kubeadm)

```bash
sudo mkdir -p /etc/kubernetes/pace
sudo install -m 755 kube-scheduler /etc/kubernetes/pace/kube-scheduler
sudo tee /etc/kubernetes/pace/config.yaml > /dev/null <<'YAML'
apiVersion: kubescheduler.config.k8s.io/v1
kind: KubeSchedulerConfiguration
clientConnection:
  kubeconfig: /etc/kubernetes/scheduler.conf
profiles:
- schedulerName: default-scheduler
  plugins:
    multiPoint:
      enabled:
      - name: PaceBandwidth
YAML
sudo cp /etc/kubernetes/manifests/kube-scheduler.yaml /etc/kubernetes/kube-scheduler.yaml.orig
```

`/etc/kubernetes/manifests/kube-scheduler.yaml`을 다음과 같이 고칩니다. 저장하면 kubelet이 kube-scheduler를 다시 띄웁니다.

```yaml
    command:
    - /etc/kubernetes/pace/kube-scheduler
    - --config=/etc/kubernetes/pace/config.yaml
    - --authentication-kubeconfig=/etc/kubernetes/scheduler.conf
    - --authorization-kubeconfig=/etc/kubernetes/scheduler.conf
    - --bind-address=127.0.0.1
```

```yaml
    volumeMounts:
    - mountPath: /etc/kubernetes/pace
      name: pace
      readOnly: true
```

```yaml
  volumes:
  - hostPath:
      path: /etc/kubernetes/pace
      type: Directory
    name: pace
```

기존 `volumeMounts`/`volumes`의 `scheduler.conf` 항목은 그대로 둡니다. `--config`를 주면 `--kubeconfig`, `--leader-elect`는 무시되고 config 파일 값을 씁니다.

```bash
kubectl -n kube-system get pods | grep kube-scheduler
kubectl -n kube-system logs kube-scheduler-<master> | head
```

되돌릴 때는 `kube-scheduler.yaml.orig`를 `/etc/kubernetes/manifests/kube-scheduler.yaml`로 복사합니다.

### 사용

```bash
kubectl annotate node <worker> pace/bandwidth=810M
```

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: c1
  annotations:
    pace/bandwidth: "600M"
    pace/latency: "150ms"
spec:
  containers:
  - name: c1
    image: <c1 image>
```

```bash
kubectl get pods
kubectl describe pod c2 | grep -A3 Events
```

Pending인 Pod의 Events에 `Insufficient pace/bandwidth (requested 300 Mbps, available 210 Mbps)`처럼 나옵니다.
