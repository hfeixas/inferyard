package market

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// These are standalone releases, not source builds or Python wheels. A CUDA
// TensorFold server reads supported MLX exports directly, without Apple MLX.
var linuxBuilds = []Engine{
	tensorCUDA("amd64", 169019070, "1e4cb42ad44ad01767033df6799f19e5f6a76fdcf3fb3d1be3cf1daaf24bad79"),
	tensorCUDA("arm64", 167974088, "acb535254eb6537e51c3f3f8094c8eee58dfbfef317b642a8c4f87ba21541579"),
	inferdSparkBuild,
	llamaGPU("amd64", "cuda-12.8-x64", "CUDA 12.8", "CUDA0", "NVIDIA driver, CUDA 12.8 runtime and cuBLAS 12.", 242645820, "ded84158a9ea5af84349398dee449a17ab266584a2aa77ddfd1cf8dd7729cf82"),
	llamaGPU("amd64", "cuda-13.5-x64", "CUDA 13.5", "CUDA0", "NVIDIA driver, CUDA 13.5 runtime and cuBLAS 13.", 227579048, "5e02a5c20816617e12a1a80bccb28adb796effd60a277280bedece458d7f3ebd"),
	llamaGPU("arm64", "cuda-13.5-arm64", "CUDA 13.5", "CUDA0", "NVIDIA driver, CUDA 13.5 runtime and cuBLAS 13.", 222838975, "0fbf1afb636afa30ec80a8b9c2befd03c2a1e73d4fa9ebd3778fa2d69ff2242e"),
	llamaGPU("amd64", "rocm-10.0-x64", "ROCm 10.0", "ROCm0", "Supported AMD GPU with ROCm 10.0, HIP and rocBLAS. Allow 2.7 GB for installation.", 447712489, "3f1557a2e9a5c19f4eebb2d43a8b5a3a98c82a89083e9e0b2ea7134480437ad0"),
	llamaGPU("amd64", "sycl-fp16-x64", "SYCL FP16", "SYCL0", "Intel GPU with FP16, oneAPI SYCL runtime and Level Zero driver.", 75407597, "b53c025a38b02643bf771f4f95b5a3444f45e5b49a8c8e8eb49a5760cbbb99f7"),
	llamaGPU("amd64", "sycl-fp32-x64", "SYCL FP32", "SYCL0", "Intel GPU, oneAPI SYCL runtime and Level Zero driver.", 75326556, "f2dc9b7d410e22141eb74d0dbb8e4198ef933ac7d3c1744faa4926fdaf9c4f3b"),
	llamaGPU("amd64", "openvino-2026.5.1-x64", "OpenVINO GPU", "", "Intel GPU with OpenCL driver. OpenVINO 2026.5.1 is bundled.", 126134546, "c6387ba97d5df24db233e40fea4c584cf84bdff53f6f4208f18ae90a800e70a5"),
	{
		ID: "koboldcpp-v1.127.1-linux-amd64-cuda", Name: "KoboldCpp", Version: "v1.127.1",
		OS: "linux", Arch: "amd64", Optimization: "CUDA", Requirements: "NVIDIA GPU, AVX2 CPU and an executable temporary directory.",
		URL: koboldRelease + "linux-x64", Size: 702121640,
		SHA256: "807e11312c58221bdd318ae90edf78476c791f0e95d7703759bae403adf0bf08",
	},
	{
		ID: "koboldcpp-v1.127.1-linux-amd64-oldpc", Name: "KoboldCpp", Version: "v1.127.1",
		OS: "linux", Arch: "amd64", Optimization: "CUDA 11", Requirements: "Older NVIDIA GPU, AVX CPU and an executable temporary directory.",
		URL: koboldRelease + "linux-x64-oldpc", Size: 582870736,
		SHA256: "11921fc69b400029e101e26fb404664dbd7d7bf891d3e1250f7664979a9dd8c2",
	},
	{
		ID: "koboldcpp-v1.127.1-linux-amd64-vulkan", Name: "KoboldCpp", Version: "v1.127.1",
		OS: "linux", Arch: "amd64", Optimization: "Vulkan", Requirements: "Vulkan driver, AVX2 CPU and an executable temporary directory.",
		URL: koboldRelease + "linux-x64-nocuda", Size: 109509352,
		SHA256: "19680f5ba85993259110408ade09d95bb9f191b1bcb372a7a2a3c02abf325e63",
	},
	mistralCPU("amd64", "", "CPU", "", 36346799, "9b542da90b6541abd599ff275e3246fa6e144885bdcd67d1f0aefdba1729f7b5"),
	mistralCPU("arm64", "", "CPU v8.2", "Requires dot product, FP16 and FHM. ", 36234428, "760f10bf201a1b26ce6b1caa6cd9f09b091f7ba3252af40493975ab50312ec1a"),
	mistralCPU("arm64", "-v8_0", "CPU v8.0", "For older ARM CPUs. ", 36307919, "9419764cb21c990b7778de62a3a9e23c16bd6c9ee33e7ac5149cf4bd720ecd98"),
	// CUDA 13.0 has builds for all nine upstream architecture/SM pairs. Each
	// carries its own runtime libraries and targets exactly one compute capability.
	mistralCUDA("amd64", 80, 814620413, "9b3e92a2478ca203cd3627ac5e2822cf58016729b0d9da1aebb81a09afbd95fe"),
	mistralCUDA("amd64", 86, 813477683, "457f64d7f6f346a3c6f306ac6b46f7abde90818e327a5319a2a18bd5883c8892"),
	mistralCUDA("amd64", 89, 806593804, "c4e287c371b1a48090e5ce78b53bfc09ca52fc2689fa475dae73fb6c571e8deb"),
	mistralCUDA("amd64", 90, 814271937, "84a4314967e6101bd303c80994650b73cb909ff0229acd8de8e5a56b10dc2a44"),
	mistralCUDA("amd64", 100, 827524794, "0922184bca65267282c533df8e3ca084cec6e7e61853f9ad7d2b0cbfe2a4fb07"),
	mistralCUDA("amd64", 120, 825680799, "e3f586d701e641ff3c61fd1efb4059e3bb2bdf7af108976f7a88354b883d7aa6"),
	mistralCUDA("arm64", 90, 977174795, "37880679220c1e7c3a7b6ee76d91f331d211f34e8f822d151725317d218b869b"),
	mistralCUDA("arm64", 100, 990430297, "976a5cf73ce92b60ae7a1e62e5664f59de1f15bf4ff4773ecdfb3c2ab64e58f4"),
	mistralCUDA("arm64", 121, 988417098, "89529af30e33c2e48007220e82ee46bf9c90c744aec9520fede7bd36a9ca3bed"),
}

func linuxMachine(arch string) string {
	if arch == "arm64" {
		return "aarch64"
	}
	return "x86_64"
}

func tensorCUDA(arch string, size int64, digest string) Engine {
	return Engine{
		ID: "tensorfold-1.4.10-linux-" + arch + "-cuda", Name: "TensorFold", Version: "1.4.10",
		OS: "linux", Arch: arch, Optimization: "CUDA 13", Formats: []string{"MLX"}, cuda13: true,
		Requirements: "NVIDIA driver R580+, glibc 2.28+. Native CUDA, no Python needed. Try mlx-community/Qwen3.5-2B-MLX-4bit (tested upstream on RTX A4500 and GB10). Not all model sizes or GPUs are supported.",
		URL:          "https://github.com/ashhart/TensorFold/releases/download/v1.4.10/tensorfold-1.4.10-linux-" + linuxMachine(arch) + ".tar.gz", Size: size, SHA256: digest,
	}
}

func llamaGPU(arch, build, label, device, requirements string, size int64, digest string) Engine {
	return Engine{
		ID: "llama-b13368-linux-" + build, Name: "llama.cpp", Version: "b13368",
		OS: "linux", Arch: arch, Optimization: label, device: device, cuda13: strings.HasPrefix(build, "cuda-13."),
		Requirements: requirements + " Ubuntu 24.04 or compatible. System libraries must be on the dynamic linker's search path.",
		URL:          llamaRelease + "ubuntu-" + build + ".tar.gz", Size: size, SHA256: digest,
	}
}

const mistralRelease = "https://github.com/EricLBuehler/mistral.rs/releases/download/v0.9.5/mistralrs-"

func mistralCPU(arch, suffix, label, requirements string, size int64, digest string) Engine {
	return Engine{
		ID: "mistralrs-0.9.5-linux-" + arch + "-cpu" + suffix, Name: "mistral.rs", Version: "0.9.5",
		OS: "linux", Arch: arch, Optimization: label, Requirements: requirements + "glibc 2.35+. Choose GGUF with a tokenizer and chat template.",
		URL: mistralRelease + "cpu-" + linuxMachine(arch) + "-unknown-linux-gnu" + suffix + ".tar.gz", Size: size, SHA256: digest,
	}
}

func mistralCUDA(arch string, sm int, size int64, digest string) Engine {
	build := "cuda130-sm" + strconv.Itoa(sm)
	return Engine{
		ID: "mistralrs-0.9.5-linux-" + arch + "-" + build, Name: "mistral.rs", Version: "0.9.5",
		OS: "linux", Arch: arch, Optimization: "CUDA 13 · SM " + strconv.Itoa(sm), cuda13: true, sm: sm,
		Requirements: fmt.Sprintf("NVIDIA R580+, compute capability %d.%d only. Check with nvidia-smi --query-gpu=compute_cap --format=csv. Allow 3 GB to install. Use GGUF with a tokenizer and chat template.", sm/10, sm%10),
		URL:          mistralRelease + build + "-" + linuxMachine(arch) + "-unknown-linux-gnu.tar.gz", Size: size, SHA256: digest,
	}
}

// A deployment may be staged before the driver is ready. Check the target,
// not the gateway, just before releasing the current server's memory.
func (e Engine) checkCUDA(ctx context.Context) error {
	if visible, set := os.LookupEnv("CUDA_VISIBLE_DEVICES"); set && (visible == "" || visible == "-1") {
		return errors.New("CUDA_VISIBLE_DEVICES hides all GPUs from this agent")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/nvidia-smi", "--query-gpu=driver_version,compute_cap", "--format=csv,noheader,nounits")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	out, err := cmd.Output()
	if errors.Is(err, os.ErrNotExist) {
		// Container runtimes need not mount NVIDIA's management utilities.
		for _, path := range []string{"/dev/nvidiactl", "/dev/dxg"} {
			if _, err := os.Stat(path); err == nil {
				return nil
			}
		}
	}
	if err != nil || len(out) == 0 {
		return fmt.Errorf("%s needs a working NVIDIA GPU and driver; check nvidia-smi on the target", e.Name)
	}
	return e.checkGPUs(string(out))
}

func (e Engine) checkGPUs(report string) error {
	for row := range strings.Lines(report) {
		driver, capability, ok := strings.Cut(row, ",")
		major, _, _ := strings.Cut(driver, ".")
		version, err := strconv.Atoi(major)
		if !ok || err != nil {
			continue
		}
		if version < 580 {
			return fmt.Errorf("%s needs NVIDIA driver R580 or later; found %s", e.Name, driver)
		}
		if e.sm == 0 || strings.TrimSpace(capability) == fmt.Sprintf("%d.%d", e.sm/10, e.sm%10) {
			return nil
		}
	}
	return fmt.Errorf("no matching GPU reported for %s · %s; check the target's compute capability", e.Name, e.Optimization)
}
