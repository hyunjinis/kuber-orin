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

// Package pace writes per-container information to the /proc/oslab
// interface of the PACE Driver (net/bridge/pace in the PACE Orin kernel).
//
// The PACE Driver creates /proc/oslab/vif<N> when a pod's host-side veth
// joins the container bridge (cni0) and exposes the interface name in
// /proc/oslab/vif<N>/ifname. kubelet writes values only for the pods it
// manages, and finds a pod's vif by its host-side interface name, never by
// counting pods.
package pace

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
)

// ProcRoot is the root of the PACE Driver's /proc interface.
const ProcRoot = "/proc/oslab"

// Pod annotations for configuring a container by hand (for testing without
// the Priority Mapper). min_rate and max_rate are in 1/1000 of the
// link capacity.
const (
	AnnotationWeight  = "example.com/weight"
	AnnotationMinRate = "example.com/min_rate"
	AnnotationMaxRate = "example.com/max_rate"
)

const (
	AnnotationBandwidth = "pace/bandwidth"
	AnnotationLatency   = "pace/latency"
)

var limitEntries = []struct{ annotation, entry string }{
	{AnnotationWeight, "weight"},
	{AnnotationMinRate, "min_rate"},
	{AnnotationMaxRate, "max_rate"},
}

// Enabled reports whether the PACE Driver is loaded on this node.
func Enabled() bool {
	_, err := os.Stat(ProcRoot)
	return err == nil
}

// FindVif returns the /proc/oslab/vif<N> directory whose ifname entry
// equals ifname.
func FindVif(ifname string) (string, error) {
	entries, err := os.ReadDir(ProcRoot)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "vif") {
			continue
		}
		dir := filepath.Join(ProcRoot, e.Name())
		b, err := os.ReadFile(filepath.Join(dir, "ifname"))
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(b)) == ifname {
			return dir, nil
		}
	}
	return "", fmt.Errorf("no vif for interface %q under %s", ifname, ProcRoot)
}

// writeEntry writes value to an existing /proc entry (dir/entry). procfs entries cannot
// be created or truncated, so the file is opened write-only.
func writeEntry(dir, entry, value string) error {
	f, err := os.OpenFile(filepath.Join(dir, entry), os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(value)
	cerr := f.Close()
	if werr != nil {
		return fmt.Errorf("write %s/%s: %w", dir, entry, werr)
	}
	return cerr
}

// SetImageSize writes a container's image size (bytes) to its vif.
func SetImageSize(vifDir string, size int64) error {
	if size < 0 {
		return fmt.Errorf("invalid image size %d", size)
	}
	return writeEntry(vifDir, "image_size", strconv.FormatInt(size, 10))
}

// HasLimitAnnotations reports whether any manual PACE annotation is set.
func HasLimitAnnotations(annotations map[string]string) bool {
	for _, l := range limitEntries {
		if _, ok := annotations[l.annotation]; ok {
			return true
		}
	}
	return false
}

// SetLimitsFromAnnotations writes each PACE annotation present on the pod
// to the matching entry of the vif.
func SetLimitsFromAnnotations(vifDir string, annotations map[string]string) error {
	var errs []error
	for _, l := range limitEntries {
		v, ok := annotations[l.annotation]
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if _, err := strconv.ParseUint(v, 10, 32); err != nil {
			errs = append(errs, fmt.Errorf("annotation %s=%q: %w", l.annotation, v, err))
			continue
		}
		if err := writeEntry(vifDir, l.entry, v); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func HasTargetAnnotations(annotations map[string]string) bool {
	_, bw := annotations[AnnotationBandwidth]
	_, lat := annotations[AnnotationLatency]
	return bw || lat
}

func SetTargetsFromAnnotations(vifDir string, annotations map[string]string) error {
	var errs []error
	if v, ok := annotations[AnnotationBandwidth]; ok {
		q, err := resource.ParseQuantity(strings.TrimSpace(v))
		if err != nil || q.Sign() < 0 {
			errs = append(errs, fmt.Errorf("annotation %s=%q: invalid bandwidth", AnnotationBandwidth, v))
		} else if err := writeEntry(vifDir, "bandwidth", strconv.FormatInt(q.ScaledValue(resource.Mega), 10)); err != nil {
			errs = append(errs, err)
		}
	}
	if v, ok := annotations[AnnotationLatency]; ok {
		latency, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil || latency <= 0 {
			errs = append(errs, fmt.Errorf("annotation %s=%q: invalid latency", AnnotationLatency, v))
		} else if err := writeEntry(vifDir, "latency", strconv.FormatInt(int64(math.Ceil(float64(latency)/float64(time.Millisecond))), 10)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
