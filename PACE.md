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
