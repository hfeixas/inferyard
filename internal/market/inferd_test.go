package market

import (
	"archive/tar"
	"path/filepath"
	"strings"
	"testing"
)

func TestInferdMissingVirtualenv(t *testing.T) {
	venv := filepath.Join(t.TempDir(), "custom venv")
	t.Setenv("INFERD_VENV", venv)
	err := preflightInferd(t.Context(), t.TempDir(), "model.gguf")
	if err == nil || !strings.Contains(err.Error(), venv) || !strings.Contains(err.Error(), "install.sh") {
		t.Fatalf("expected the missing virtualenv and setup instructions, got %v", err)
	}
}

func TestInferdSparkRequiresAbsoluteVenv(t *testing.T) {
	t.Setenv("INFERD_VENV", "relative/venv")
	err := preflightInferdSpark(t.Context(), t.TempDir(), "model.gguf")
	if err == nil || !strings.Contains(err.Error(), "INFERD_VENV") || !strings.Contains(err.Error(), "transformers") {
		t.Fatalf("expected local Spark frontend setup instructions, got %v", err)
	}
}

func TestInferdSparkRequiresTokenizerView(t *testing.T) {
	// A normal Spark deployment can use an external HF snapshot. We need the
	// bundled tokenizer builder instead, even when the HTTP frontend is present.
	const base = "inferd-0.8.2-spark/"
	archive := llamaArchive(t,
		tar.Header{Name: base + "engine/", Typeflag: tar.TypeDir},
		tar.Header{Name: base + "engine/build/", Typeflag: tar.TypeDir},
		tar.Header{Name: base + "engine/build/inferd", Typeflag: tar.TypeReg, Mode: 0755},
		tar.Header{Name: base + "engine/frontend/", Typeflag: tar.TypeDir},
		tar.Header{Name: base + "engine/frontend/serve.py", Typeflag: tar.TypeReg},
	)
	if err := installInferdSpark(archive, t.TempDir()); err == nil || !strings.Contains(err.Error(), "gguf_view.py") {
		t.Fatalf("expected missing GGUF view error, got %v", err)
	}
}

func TestInferdRejectsNativeOnlyRelease(t *testing.T) {
	// A runnable Metal engine without the Python frontend cannot serve HTTP.
	archive := llamaArchive(t,
		tar.Header{Name: "inferd-0.8.2/build/", Typeflag: tar.TypeDir},
		tar.Header{Name: "inferd-0.8.2/build/inferd", Typeflag: tar.TypeReg, Mode: 0755},
		tar.Header{Name: "inferd-0.8.2/build/load_plan", Typeflag: tar.TypeReg, Mode: 0755},
		tar.Header{Name: "inferd-0.8.2/build/core.metallib", Typeflag: tar.TypeReg},
	)
	if err := installInferd(archive, t.TempDir()); err == nil || !strings.Contains(err.Error(), "frontend/") {
		t.Fatalf("expected missing frontend error, got %v", err)
	}
}
