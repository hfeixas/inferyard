package market

import (
	"errors"
	"slices"
	"strconv"
)

// Only options advertised by this exact build can become CLI arguments.
type TuningOptions struct {
	Parallel     bool     `json:"parallel,omitempty"`
	Memory       bool     `json:"memory,omitempty"`
	Quantization []string `json:"quantization,omitempty"`
	KVCache      []string `json:"kvCache,omitempty"`
}

// Zero values delegate to the engine and checkpoint defaults.
type Tuning struct {
	Parallel     int    `json:"parallel,omitempty"`
	Memory       int    `json:"memory,omitempty"` // percentage, not a fraction
	Quantization string `json:"quantization,omitempty"`
	KVCache      string `json:"kvCache,omitempty"`
}

func imageOptions(backend string) *TuningOptions {
	if backend == "cpu" {
		return nil
	}
	opts := &TuningOptions{Parallel: true, Memory: true}
	switch backend {
	case "cuda":
		opts.Quantization = []string{"awq", "gptq", "fp8"}
		opts.KVCache = []string{"fp8_e4m3", "fp8_e5m2"}
	case "rocm", "mi30x", "mi35x":
		opts.Quantization = []string{"fp8"}
		opts.KVCache = []string{"fp8_e4m3"}
	}
	return opts
}

func (e Engine) ValidateTuning(t Tuning, f File) error {
	if t == (Tuning{}) {
		return nil
	}
	o := e.Tuning
	if o == nil {
		return errors.New("this build does not support advanced settings")
	}
	if t.Parallel != 0 && (!o.Parallel || t.Parallel < 1 || t.Parallel > 16) {
		return errors.New("choose between 1 and 16 GPUs for tensor parallelism on a supported build")
	}
	if t.Memory != 0 && (!o.Memory || t.Memory < 10 || t.Memory > 99) {
		return errors.New("choose a memory percentage between 10 and 99 on a supported build")
	}
	if t.Quantization != "" && (!slices.Contains(o.Quantization, t.Quantization) || f.Format != "Safetensors") {
		return errors.New("choose a compatible quantization for this build and checkpoint")
	}
	if t.KVCache != "" && !slices.Contains(o.KVCache, t.KVCache) {
		return errors.New("choose a compatible KV cache type")
	}
	return nil
}

// AppendTuning is called only after ValidateTuning, before process launch.
func (e Engine) AppendTuning(args []string, t Tuning) []string {
	if t.Parallel != 0 {
		args = append(args, "--tensor-parallel-size", strconv.Itoa(t.Parallel))
	}
	if t.Memory != 0 {
		flag := "--gpu-memory-utilization"
		if e.Name == "SGLang" {
			flag = "--mem-fraction-static"
		}
		args = append(args, flag, "0."+strconv.Itoa(t.Memory))
	}
	if t.Quantization != "" {
		args = append(args, "--quantization", t.Quantization)
	}
	if t.KVCache != "" {
		args = append(args, "--kv-cache-dtype", t.KVCache)
	}
	return args
}
