package market

import (
	"fmt"
	"io"
	"os"
	"os/exec"
)

const (
	ollamaLinuxRelease      = "https://github.com/ollama/ollama/releases/download/v0.40.26/ollama-linux-"
	ollamaLinuxRequirements = "Linux with glibc. Installation needs /usr/bin/zstd and 4.6 GB free. Uses a private model store. Automatically selects NVIDIA CUDA or CPU. NVIDIA requires compute capability 5.0+ and driver 550+ (570+ for 5.0–6.2)."
)

var ollamaLinux = []Engine{
	{
		ID: "ollama-0.40.26-linux-amd64", Name: "Ollama", Version: "0.40.26",
		OS: "linux", Arch: "amd64", Optimization: "NVIDIA CUDA / CPU",
		Requirements: ollamaLinuxRequirements,
		URL:          ollamaLinuxRelease + "amd64.tar.zst", Size: 1757318934,
		SHA256: "af4d3fd9162092b20626fcf1c28903d45fffe4b32a58a10343121467122a802d",
	},
	{
		ID: "ollama-0.40.26-linux-arm64", Name: "Ollama", Version: "0.40.26",
		OS: "linux", Arch: "arm64", Optimization: "NVIDIA CUDA / CPU",
		Requirements: ollamaLinuxRequirements + " JetPack add-on not included.",
		URL:          ollamaLinuxRelease + "arm64.tar.zst", Size: 1822722683,
		SHA256: "9be76f2e6c315b9d60b4a4bdcf6620e91bb742ab238f0daffb71a4c8e110aaaa",
	},
}

func installOllamaLinux(archive, dir, zstd string) error {
	in, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer in.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()

	// Only decompress externally. Never pass paths as arguments or let the
	// decoder choose where entries go. Both pinned tar streams are <2.8 GB.
	cmd := exec.Command(zstd, "--decompress", "--stdout")
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = dir
	cmd.Stdin = in
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("installing Ollama requires the zstd package: %w", err)
	}
	src := &io.LimitedReader{R: out, N: 3 << 30}
	if err := finishArchive(src, unpackTree(root, src, "", "bin/ollama")); err != nil {
		// The decoder may be blocked on a full pipe after an early rejection.
		cmd.Process.Kill()
		cmd.Wait()
		return err
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("decompressing Ollama with zstd: %w", err)
	}
	return nil
}
