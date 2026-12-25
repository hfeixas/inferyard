package market

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func imageBuild(repo, version, arch, backend string, manifestSize, size int64, digest, imageID string) Engine {
	name := "SGLang"
	if strings.HasPrefix(repo, "vllm/") {
		name = "vLLM"
	}
	var label, requirement string
	switch backend {
	case "cuda":
		label, requirement = "CUDA 13.2", "NVIDIA Container Toolkit and a CUDA 13.2 capable driver."
		if name == "SGLang" {
			label, requirement = "CUDA 13.4", "NVIDIA Container Toolkit and a CUDA 13.4 capable driver."
		}
	case "rocm":
		label, requirement = "ROCm 10.1", "Supported AMD GPU and ROCm 10.1 compatible kernel driver."
	case "mi30x", "mi35x":
		label, requirement = "ROCm 10 · "+strings.ToUpper(backend), "AMD Instinct "+strings.ToUpper(backend)+" and a compatible ROCm kernel driver."
	case "xpu":
		label, requirement = "Intel XPU", "Intel GPU with a working render device under /dev/dri."
	case "cpu":
		label, requirement = "CPU", "ARM server CPU."
		if arch == "amd64" {
			requirement = "AVX-512 recommended."
			if name == "SGLang" {
				label, requirement = "Xeon CPU", "Intel Xeon with AMX."
			}
		}
	}
	return Engine{ID: strings.ToLower(name) + "-" + version + "-linux-" + arch + "-" + backend,
		Name: name, Version: version, OS: "linux", Arch: arch, Optimization: label, device: backend, cuda13: backend == "cuda",
		Formats: []string{"Safetensors"}, Requirements: requirement + " Local Docker Engine 28+ on the device. Allow space for the compressed archive and unpacked image.",
		Image: repo, Tuning: imageOptions(backend), URL: "https://hub.docker.com/r/" + repo + "/tags?name=v" + version, SHA256: digest, Size: size, manifestSize: manifestSize, imageID: imageID}
}

const docker = "/usr/bin/docker"

func (e Engine) imageTag() string { return "inferyard/market:" + e.ID }

// Keep management commands on the local system daemon. No Docker contexts,
// remote sockets, registry credentials or plugins from the user's home.
func dockerCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, docker, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/nonexistent"}
	cmd.Stderr = os.Stderr
	return cmd
}

func (e Engine) installImage(ctx context.Context, archive string, src io.Reader) error {
	out, err := dockerCommand(ctx, "version", "--format", "{{.Server.Version}}").Output()
	major, _, _ := strings.Cut(string(out), ".")
	version, _ := strconv.Atoi(major)
	if err != nil || version < 28 {
		return errors.New("the agent needs /usr/bin/docker and access to a local Docker Engine 28 or later")
	}
	f, err := os.OpenFile(archive, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = e.imageArchive(f, src)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := dockerCommand(ctx, "image", "load", "--input", archive).Run(); err != nil {
		return fmt.Errorf("Docker load failed: %w; check disk space and the agent log", err)
	}
	_, err = e.localImage(ctx)
	return err
}

// Depending on the daemon's backing store, image IDs are the configuration
// digest (classic) or the platform manifest digest (containerd).
func (e Engine) localImage(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := dockerCommand(ctx, "image", "inspect", "--format", "{{.Id}}", e.imageTag()).Output()
	id := strings.TrimSpace(string(out))
	if err != nil || (id != e.imageID && id != "sha256:"+e.SHA256) {
		return "", errors.New("the pinned Docker image is missing or changed; push this build again")
	}
	return id, nil
}

func (e Engine) checkImage(ctx context.Context, model string) error {
	if strings.ContainsAny(model, ",\"\r\n") {
		return errors.New("Docker needs a model directory without quotes, commas or line breaks")
	}
	if e.device == "xpu" || e.device == "rocm" || e.device == "mi30x" || e.device == "mi35x" {
		if devices, _ := filepath.Glob("/dev/dri/renderD*"); len(devices) == 0 {
			return errors.New("no render devices found under /dev/dri")
		}
		if e.device != "xpu" {
			if _, err := os.Stat("/dev/kfd"); err != nil {
				return errors.New("ROCm needs /dev/kfd on the target machine")
			}
		}
	}
	_, err := e.localImage(ctx)
	return err
}

func (e Engine) imageCommand(model, alias, port, length string) []string {
	// Keep auxiliary distributed worker ports off the host network. Only the
	// OpenAI listener is published, explicitly on IPv4 loopback.
	args := []string{docker, "run", "--rm", "--pull=never", "--init", "--shm-size=16g", "--security-opt=no-new-privileges",
		"--publish", "127.0.0.1:" + port + ":" + port, "--mount", "type=bind,src=" + model + ",dst=/weights,readonly",
		"--env", "HF_HUB_OFFLINE=1", "--env", "TRANSFORMERS_OFFLINE=1", "--env", "VLLM_NO_USAGE_STATS=1"}
	switch e.device {
	case "cuda":
		args = append(args, "--gpus", "all")
		if mask, ok := os.LookupEnv("CUDA_VISIBLE_DEVICES"); ok {
			args = append(args, "--env", "CUDA_VISIBLE_DEVICES="+mask)
		}
	case "xpu":
		args = append(args, "--device", "/dev/dri")
	case "rocm", "mi30x", "mi35x":
		args = append(args, "--device", "/dev/kfd", "--device", "/dev/dri")
		for _, key := range []string{"ROCR_VISIBLE_DEVICES", "HIP_VISIBLE_DEVICES"} {
			if mask, ok := os.LookupEnv(key); ok {
				args = append(args, "--env", key+"="+mask)
			}
		}
	case "cpu":
		if e.Name == "vLLM" {
			args = append(args, "--env", "VLLM_CPU_KVCACHE_SPACE=4")
		}
	}
	args = append(args, e.imageTag())
	if e.Name == "vLLM" {
		// All the pinned vLLM images have ENTRYPOINT ["vllm", "serve"].
		args = append(args, "/weights", "--max-model-len", length)
	} else {
		cli := "sglang"
		if e.device == "cpu" {
			cli = "/opt/.venv/bin/sglang"
		}
		args = append(args, cli, "serve", "--model-path", "/weights", "--context-length", length, "--enable-metrics")
		switch e.device {
		case "cpu":
			args = append(args, "--device", "cpu", "--disable-overlap-schedule")
		case "xpu":
			args = append(args, "--device", "xpu", "--attention-backend", "intel_xpu", "--page-size", "32")
		}
	}
	return append(args, "--served-model-name", alias, "--load-format", "safetensors", "--host", "0.0.0.0", "--port", port)
}

// CreateContainer splits docker run into create + start so that even a killed
// attach client leaves an exact, daemon-issued ID for cleanup. Never stop by
// image name, port, client PID or any value supplied by the gateway.
func (e Engine) CreateContainer(args []string) (*exec.Cmd, func(), error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	image, err := e.localImage(ctx)
	if err != nil {
		return nil, nil, err
	}
	create := append([]string{"create"}, args[2:]...)
	for i, arg := range create {
		if arg == e.imageTag() {
			create[i] = image
			break
		}
	}
	out, err := dockerCommand(ctx, create...).Output()
	id := strings.TrimSpace(string(out))
	if err != nil || !contentSHA.MatchString(id) {
		return nil, nil, errors.New("Docker could not create the engine container; check the device runtime and agent log")
	}
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		// --rm already handles a normal exit. Force removal if attach failed or was killed.
		cmd := dockerCommand(ctx, "rm", "-f", id)
		cmd.Stderr = nil
		cmd.Run()
	}
	return exec.Command(docker, "start", "--attach", id), cleanup, nil
}
