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

package pacebandwidth

import (
	"context"
	"fmt"
	"math"
	"time"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/kubernetes/pkg/scheduler/framework"
	"k8s.io/kubernetes/pkg/scheduler/framework/plugins/names"
)

const (
	Name                = names.PaceBandwidth
	AnnotationBandwidth = "pace/bandwidth"
	AnnotationLatency   = "pace/latency"
	PAYLOAD             = 1410
	HEADER              = 104
	MSG_SIZE            = 1048576
	DELTA_Q             = 0
)

type PaceBandwidth struct{}

var _ framework.FilterPlugin = &PaceBandwidth{}
var _ framework.EnqueueExtensions = &PaceBandwidth{}

func New(_ runtime.Object, _ framework.Handle) (framework.Plugin, error) {
	return &PaceBandwidth{}, nil
}

func (pl *PaceBandwidth) Name() string {
	return Name
}

func (pl *PaceBandwidth) EventsToRegister() []framework.ClusterEventWithHint {
	return []framework.ClusterEventWithHint{
		{Event: framework.ClusterEvent{Resource: framework.Pod, ActionType: framework.Delete}},
		{Event: framework.ClusterEvent{Resource: framework.Node, ActionType: framework.Add | framework.Update}},
	}
}

func rmin(latency time.Duration) int64 {
	wire := MSG_SIZE + math.Ceil(float64(MSG_SIZE)/PAYLOAD)*HEADER
	return int64(math.Ceil(8 * wire / (latency.Seconds() - DELTA_Q) / 1e6))
}

func bandwidth(annotations map[string]string) (int64, error) {
	v, ok := annotations[AnnotationBandwidth]
	if !ok {
		return 0, nil
	}
	q, err := resource.ParseQuantity(v)
	if err != nil {
		return 0, fmt.Errorf("annotation %s=%q: %w", AnnotationBandwidth, v, err)
	}
	return q.ScaledValue(resource.Mega), nil
}

func target(annotations map[string]string) (int64, error) {
	rate, err := bandwidth(annotations)
	if err != nil {
		return 0, err
	}
	if v, ok := annotations[AnnotationLatency]; ok {
		latency, err := time.ParseDuration(v)
		if err != nil || latency.Seconds() <= DELTA_Q {
			return 0, fmt.Errorf("annotation %s=%q: invalid latency", AnnotationLatency, v)
		}
		if r := rmin(latency); r > rate {
			rate = r
		}
	}
	return rate, nil
}

func (pl *PaceBandwidth) Filter(ctx context.Context, _ *framework.CycleState, pod *v1.Pod, nodeInfo *framework.NodeInfo) *framework.Status {
	link, err := bandwidth(nodeInfo.Node().Annotations)
	if err != nil {
		return framework.AsStatus(err)
	}
	if link == 0 {
		return nil
	}
	rate, err := target(pod.Annotations)
	if err != nil {
		return framework.NewStatus(framework.UnschedulableAndUnresolvable, err.Error())
	}
	if rate == 0 {
		return nil
	}
	var used int64
	for _, p := range nodeInfo.Pods {
		if r, err := target(p.Pod.Annotations); err == nil {
			used += r
		}
	}
	if used+rate > link {
		return framework.NewStatus(framework.Unschedulable, fmt.Sprintf("Insufficient %s (requested %d Mbps, available %d Mbps)", AnnotationBandwidth, rate, link-used))
	}
	return nil
}
