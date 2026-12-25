package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/hfeixas/inferyard/internal/market"
)

// weights includes the draft, if any. Without the checkpoint's layer and KV
// head counts this is a startup estimate, not an allocation limit.
func requiredRAM(e market.Engine, weights int64, contextLength int, tuning market.Tuning) int64 {
	if weights <= 0 || weights > math.MaxInt64/8 || contextLength < 0 || contextLength > 131072 {
		return 0
	}
	if contextLength == 0 {
		contextLength = 32768 // engine-selected context
	}
	// Scale KV with checkpoint size, from small CPU models to 1 MiB/token
	// for large models. Don't discount the stored weights for runtime quants.
	perToken := min(1<<20, 16<<10+weights/(16<<10))
	if strings.HasPrefix(tuning.KVCache, "fp8") {
		perToken /= 2
	}
	workspace := max(64<<20, weights/4)
	switch e.Name {
	case "mistral.rs":
		// Allow a second copy during loading. Metal's shared KV pool is
		// explicitly capped at one context in Engine.Command.
		workspace = max(512<<20, weights)
	case "inferd":
		if e.OS == "darwin" {
			// Dense Q4 GGUFs can expand to BF16 on this backend.
			workspace += 3 * weights
		}
	case "vLLM", "SGLang":
		// Tensor parallelism shards the model but adds worker processes.
		workspace += int64(max(1, tuning.Parallel)) << 30
	}
	need := weights + workspace + int64(contextLength)*perToken
	if e.OS == "darwin" && e.Tuning != nil && e.Tuning.Memory {
		// On unified memory a GPU target competes with other host processes.
		// Budget 90% for automatic sizing unless a lower target is specified.
		percent := tuning.Memory
		if percent == 0 {
			percent = 90
		}
		if total := memoryGB(); total > 0 {
			need = max(need, int64(total)*int64(percent)*(1<<30)/100)
		} else {
			return 0
		}
	}
	return need
}

func checkRAM(available, required int64) error {
	if required <= 0 {
		return errors.New("cannot estimate required RAM; check the model size or service memory setting")
	}
	if available <= 0 {
		return fmt.Errorf("no available RAM, need %s plus system headroom; free memory and try again", ramSize(required))
	}
	// Leave headroom for the OS without imposing a multi-GiB floor on
	// small CPU hosts and containers. Subtract to avoid overflowing on input.
	reserve := max(64<<20, min(8<<30, available/8))
	if runtime.GOOS == "darwin" {
		reserve = max(reserve, 2<<30)
	}
	if required > available-reserve {
		return fmt.Errorf("not enough RAM: %s available, need %s plus %s for the system; free memory, lower the memory target or shorten the context", ramSize(available), ramSize(required), ramSize(reserve))
	}
	return nil
}

func ramSize(n int64) string {
	if n < 1<<20 {
		return fmt.Sprintf("%d bytes", n)
	}
	if n < 1<<30 {
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
}

func availableRAM(ctx context.Context) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	switch runtime.GOOS {
	case "linux":
		n, err := linuxRAM(os.DirFS("/"))
		if err != nil {
			return 0, fmt.Errorf("cannot measure available RAM: %w", err)
		}
		return n, nil
	case "darwin":
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		stats, err := exec.CommandContext(ctx, "/usr/bin/vm_stat").Output()
		if err != nil {
			return 0, fmt.Errorf("cannot measure available RAM (vm_stat): %w", err)
		}
		pressure, err := exec.CommandContext(ctx, "/usr/sbin/sysctl", "-n", "kern.memorystatus_vm_pressure_level").Output()
		if err != nil {
			return 0, fmt.Errorf("cannot check memory pressure (sysctl): %w", err)
		}
		return macRAM(string(stats), strings.TrimSpace(string(pressure)))
	default:
		return 0, errors.New("RAM admission requires macOS or Linux")
	}
}

func macRAM(stats, pressure string) (int64, error) {
	switch pressure {
	case "1": // NOTE_MEMORYSTATUS_PRESSURE_NORMAL
	case "2", "4":
		return 0, errors.New("macOS reports elevated memory pressure; free memory and wait for pressure to return to normal")
	default:
		return 0, errors.New("cannot determine macOS memory pressure")
	}
	var page int64
	if _, err := fmt.Sscanf(stats, "Mach Virtual Memory Statistics: (page size of %d bytes)", &page); err != nil || page != 4096 && page != 16384 {
		return 0, errors.New("cannot read page size from vm_stat")
	}
	var free, speculative, inactive, file, purgeable int64
	fields := map[string]*int64{
		"Pages free":        &free,
		"Pages speculative": &speculative,
		"Pages inactive":    &inactive,
		"File-backed pages": &file,
		"Pages purgeable":   &purgeable,
	}
	for line := range strings.Lines(stats) {
		name, value, _ := strings.Cut(line, ":")
		if dst := fields[name]; dst != nil {
			n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(value), "."), 10, 32)
			if err != nil {
				return 0, fmt.Errorf("cannot read %s from vm_stat", name)
			}
			*dst = int64(n)
			delete(fields, name)
		}
	}
	if len(fields) != 0 {
		return 0, errors.New("incomplete RAM counters from vm_stat")
	}
	// vm_stat removes speculative pages from free. Inactive pages can be
	// anonymous; file-backed pages can be active. Credit only half the
	// smaller pool, without stacking overlapping purgeable pages on top.
	cache := min(inactive, max(0, file-speculative)) / 2
	return (free + speculative + max(purgeable, cache)) * page, nil
}
