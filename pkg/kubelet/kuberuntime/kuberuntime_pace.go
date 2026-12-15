/*
Copyright 2025 Kyungpook National University OSLAB.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package kuberuntime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
	"k8s.io/klog/v2"
	"k8s.io/kubernetes/pkg/kubelet/pace"
)

type sandboxVerboseInfo struct {
	CNIResult *struct {
		Interfaces map[string]*struct {
			Sandbox string `json:"Sandbox"`
		} `json:"Interfaces"`
	} `json:"cniResult"`
}

func (m *kubeGenericRuntimeManager) paceHostInterface(ctx context.Context, podSandboxID string) (string, error) {
	resp, err := m.runtimeService.PodSandboxStatus(ctx, podSandboxID, true)
	if err != nil {
		return "", err
	}
	raw, ok := resp.GetInfo()["info"]
	if !ok || raw == "" {
		return "", fmt.Errorf("runtime returned no verbose info for sandbox %s", podSandboxID)
	}
	var info sandboxVerboseInfo
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		return "", fmt.Errorf("parse verbose info of sandbox %s: %w", podSandboxID, err)
	}
	if info.CNIResult == nil {
		return "", fmt.Errorf("no CNI result for sandbox %s", podSandboxID)
	}
	for name, iface := range info.CNIResult.Interfaces {
		if iface == nil || iface.Sandbox != "" {
			continue
		}
		if _, err := os.Stat(filepath.Join("/sys/class/net", name, "brport")); err == nil {
			return name, nil
		}
	}
	return "", fmt.Errorf("no host-side bridge port in CNI result of sandbox %s", podSandboxID)
}

func paceManaged(pod *v1.Pod) bool {
	return !pod.Spec.HostNetwork && pod.Namespace != metav1.NamespaceSystem && pace.Enabled()
}

func (m *kubeGenericRuntimeManager) paceVifForSandbox(ctx context.Context, podSandboxID string) (string, error) {
	ifname, err := m.paceHostInterface(ctx, podSandboxID)
	if err != nil {
		return "", err
	}
	return pace.FindVif(ifname)
}

func (m *kubeGenericRuntimeManager) getImageSize(ctx context.Context, image string) (int64, error) {
	resp, err := m.imageService.ImageStatus(ctx, &runtimeapi.ImageSpec{Image: image}, false)
	if err != nil {
		return 0, err
	}
	if resp.GetImage() == nil {
		return 0, fmt.Errorf("image %q not found", image)
	}
	return int64(resp.GetImage().GetSize_()), nil
}

func isRegularContainer(pod *v1.Pod, c *v1.Container) bool {
	for i := range pod.Spec.Containers {
		if pod.Spec.Containers[i].Name == c.Name {
			return true
		}
	}
	return false
}

func (m *kubeGenericRuntimeManager) paceRecordImageSize(ctx context.Context, podSandboxID string, pod *v1.Pod, container *v1.Container, imageRef string) {
	if !paceManaged(pod) || !isRegularContainer(pod, container) {
		return
	}
	size, err := m.getImageSize(ctx, imageRef)
	if err != nil {
		klog.ErrorS(err, "PACE: failed to get image size", "pod", klog.KObj(pod), "container", container.Name, "image", container.Image)
		return
	}
	vif, err := m.paceVifForSandbox(ctx, podSandboxID)
	if err != nil {
		klog.ErrorS(err, "PACE: failed to find vif", "pod", klog.KObj(pod), "podSandboxID", podSandboxID)
		return
	}
	if pace.HasTargetAnnotations(pod.Annotations) {
		if err := pace.SetTargetsFromAnnotations(vif, pod.Annotations); err != nil {
			klog.ErrorS(err, "PACE: failed to write targets", "pod", klog.KObj(pod), "vif", vif)
		} else {
			klog.InfoS("PACE: wrote targets", "pod", klog.KObj(pod), "vif", vif, "bandwidth", pod.Annotations[pace.AnnotationBandwidth], "latency", pod.Annotations[pace.AnnotationLatency])
		}
	}
	if err := pace.SetImageSize(vif, size); err != nil {
		klog.ErrorS(err, "PACE: failed to write image size", "pod", klog.KObj(pod), "vif", vif)
		return
	}
	klog.InfoS("PACE: wrote image size", "pod", klog.KObj(pod), "container", container.Name, "image", container.Image, "vif", vif, "imageSize", size)
}

func (m *kubeGenericRuntimeManager) paceApplyAnnotations(ctx context.Context, podSandboxID string, pod *v1.Pod) {
	if !paceManaged(pod) || !pace.HasLimitAnnotations(pod.Annotations) {
		return
	}
	vif, err := m.paceVifForSandbox(ctx, podSandboxID)
	if err != nil {
		klog.ErrorS(err, "PACE: failed to find vif", "pod", klog.KObj(pod), "podSandboxID", podSandboxID)
		return
	}
	if err := pace.SetLimitsFromAnnotations(vif, pod.Annotations); err != nil {
		klog.ErrorS(err, "PACE: failed to apply annotations", "pod", klog.KObj(pod), "vif", vif)
		return
	}
	klog.InfoS("PACE: applied annotations", "pod", klog.KObj(pod), "vif", vif)
}
