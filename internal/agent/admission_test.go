package agent

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hfeixas/inferyard/internal/market"
)

func TestMacRAM(t *testing.T) {
	const snapshot = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                            320.
Pages active:                         8000.
Pages inactive:                       1200.
Pages speculative:                      20.
Pages wired down:                   910000.
Pages purgeable:                       250.
File-backed pages:                     420.
Anonymous pages:                      1200.
Pages stored in compressor:         440000.
Pages occupied by compressor:       220000.
`
	// Free, speculative and purgeable only: the smaller file cache estimate
	// must not be counted twice. Wired and compressed memory are unavailable.
	if n, err := macRAM(snapshot, "1"); err != nil || n != (320+20+250)*16384 {
		t.Fatalf("normal pressure: %d, %v", n, err)
	}
	cached := strings.NewReplacer("250.", "0.", "16384", "4096").Replace(snapshot)
	if n, err := macRAM(cached, "1"); err != nil || n != (320+20+200)*4096 {
		t.Fatalf("reclaimable file cache: %d, %v", n, err)
	}
	for _, level := range []string{"2", "4", "", "unknown"} {
		if _, err := macRAM(snapshot, level); err == nil {
			t.Errorf("accepted pressure level %q", level)
		}
	}
	if _, err := macRAM(strings.Replace(snapshot, "320.", "-1.", 1), "1"); err == nil {
		t.Error("accepted a malformed page count")
	}
}

func TestLinuxRAM(t *testing.T) {
	file := func(data string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(data)} }
	root := fstest.MapFS{
		"proc/meminfo": file("MemTotal: 16000000 kB\nMemFree: 300 kB\nMemAvailable: 8192 kB\n"),
	}
	check := func(want int64) {
		t.Helper()
		if n, err := linuxRAM(root); err != nil || n != want {
			t.Fatalf("available RAM: %d, %v; want %d", n, err, want)
		}
	}
	check(8 << 20)
	root["proc/self/cgroup"] = file("0::/host/user.slice/agent.service\n")
	root["proc/self/mountinfo"] = file("34 27 0:28 /host /sys/fs/cgroup rw - cgroup2 cgroup rw\n")
	root["sys/fs/cgroup/user.slice/agent.service/memory.max"] = file("max\n")
	root["sys/fs/cgroup/user.slice/memory.max"] = file("16777216\n")
	root["sys/fs/cgroup/user.slice/memory.current"] = file("12582912\n")
	root["sys/fs/cgroup/user.slice/memory.stat"] = file("anon 10000000\ninactive_file 1048576\n")
	check(5 << 20) // parent headroom plus reclaimable file cache
	root["sys/fs/cgroup/user.slice/memory.high"] = file("10485760\n")
	check(0)
	root["sys/fs/cgroup/user.slice/memory.current"] = file("broken")
	if _, err := linuxRAM(root); err == nil {
		t.Error("used host memory when the limited cgroup's usage was unreadable")
	}
	// On hybrid systems the v1 controller takes priority; the cgroup
	// namespace may expose only the container's own group at the mount.
	root["proc/self/cgroup"] = file("0::/\n3:memory:/\n")
	root["proc/self/mountinfo"] = file("34 27 0:28 / /sys/fs/cgroup rw - cgroup2 cgroup rw\n35 27 0:29 / /cg/memory ro - cgroup cgroup rw,memory\n")
	root["cg/memory/memory.limit_in_bytes"] = file("2097152\n")
	root["cg/memory/memory.usage_in_bytes"] = file("1048576\n")
	check(1 << 20)
}

func TestRAMAdmission(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := availableRAM(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled admission: %v", err)
	}
	e := market.Engine{Name: "llama.cpp", Optimization: "CPU"}
	const weights = 2 << 30
	need := requiredRAM(e, weights, 4096, market.Tuning{})
	if need <= weights || checkRAM(8<<30, need) != nil || checkRAM(need, need) == nil {
		t.Fatalf("no room for workspace or operating system: %d", need)
	}
	if err := checkRAM(8<<30, requiredRAM(e, weights, 131072, market.Tuning{})); err == nil || !strings.Contains(err.Error(), "GiB") || !strings.Contains(err.Error(), "context") {
		t.Fatalf("large context should be rejected with guidance: %v", err)
	}
	if err := checkRAM(8<<30, requiredRAM(e, weights+5<<30, 4096, market.Tuning{})); err == nil {
		t.Error("did not account for additional draft weights")
	}
	for _, pair := range [][2]int64{{-1, 1}, {0, 1}, {8 << 30, 0}, {8 << 30, -1}, {math.MaxInt64, math.MaxInt64}} {
		if checkRAM(pair[0], pair[1]) == nil {
			t.Errorf("admitted invalid or unsafe memory amounts %v", pair)
		}
	}
}

func TestRAMForShardedModel(t *testing.T) {
	e := market.Engine{Name: "vLLM", OS: "linux"}
	const weights = 4 << 30
	full := requiredRAM(e, weights, 16384, market.Tuning{})
	sharded := requiredRAM(e, weights, 16384, market.Tuning{Parallel: 4})
	compressed := requiredRAM(e, weights, 16384, market.Tuning{Parallel: 4, KVCache: "fp8_e4m3"})
	if sharded <= full || compressed >= sharded || compressed <= weights {
		t.Fatalf("worker or KV estimate lost: full=%d, sharded=%d, fp8=%d", full, sharded, compressed)
	}
}

func TestMistralMetalBoundsSharedKV(t *testing.T) {
	e, ok := market.FindEngine("mistralrs-0.9.5-darwin-arm64")
	if !ok {
		t.Fatal("missing Metal build")
	}
	args := e.Command("/engines", "/model.gguf", "model", 8080, 3072)
	for flag, value := range map[string]string{"--kv-cache": "3072tokens", "--max-seqs": "1", "--prefix-cache-n": "0"} {
		i := slices.Index(args, flag)
		if i < 0 || i+1 >= len(args) || args[i+1] != value {
			t.Fatalf("unbounded Metal cache: %q", args)
		}
	}
}
