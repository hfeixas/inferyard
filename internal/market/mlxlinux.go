package market

// Both Linux tarballs keep this layout for the executable's $ORIGIN paths
// and MLX's runtime CUDA kernel headers.
const (
	mlxLinuxExecutable   = "zig-out/bin/mlx-serve"
	mlxLinuxRequirements = "NVIDIA driver 580+, CUDA 13 toolkit with headers, cuDNN 9, OpenBLAS/LAPACKE, libwebp and Avahi dns_sd. Requires glibc 2.38+ and libstdc++ with GLIBCXX_3.4.32 (e.g. Ubuntu 24.04)."
)

var mlxServeLinux = []Engine{
	{
		ID: "mlx-serve-26.12.6-linux-amd64-cuda13", Name: "mlx-serve", Version: "26.12.6",
		OS: "linux", Arch: "amd64", Optimization: "MLX + CUDA 13", Formats: []string{"MLX", "GGUF"}, cuda13: true,
		Requirements: "x86-64-v3 CPU and RTX 20–50 series. " + mlxLinuxRequirements,
		URL:          "https://github.com/ddalcu/mlx-serve/releases/download/v26.12.6/mlx-serve-linux-x64-cuda13.tar.gz", Size: 326969914,
		SHA256: "bc48d28ea29816e7193770160508c8f8c4d3e5736eae453483a0b8abded9cfd8",
	},
	{
		ID: "mlx-serve-26.12.6-linux-arm64-cuda13", Name: "mlx-serve", Version: "26.12.6",
		OS: "linux", Arch: "arm64", Optimization: "MLX + CUDA 13", Formats: []string{"MLX", "GGUF"}, cuda13: true,
		Requirements: "DGX Spark, GH200 or Jetson Thor. " + mlxLinuxRequirements,
		URL:          "https://github.com/ddalcu/mlx-serve/releases/download/v26.12.6/mlx-serve-linux-arm64-cuda13.tar.gz", Size: 318127241,
		SHA256: "adab4e1e63888ad20c0d9ce890ba97ac376bd547ac329c725a0539e6b6b0eccf",
	},
}
