package paperssandbox

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func p0TestDirectories(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	bundle := filepath.Join(root, "bundle")
	output := filepath.Join(root, "output")
	for _, dir := range []string{filepath.Join(bundle, "rootfs", "inputs"), output} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"main.tex", "p0-sandbox-probe"} {
		if err := os.WriteFile(filepath.Join(bundle, "rootfs", "inputs", f), []byte("P0 fixed sample"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return bundle, output
}

func TestWriteP0BundleConfigAndValidate(t *testing.T) {
	for _, mode := range []P0Mode{P0Latex, P0AcademicLatex, P0AcademicLuaLatex, P0AcademicXeLatex, P0FastPDF, P0FastLua, P0FastXe, P0PIDPressure} {
		t.Run(string(mode), func(t *testing.T) {
			bundle, output := p0TestDirectories(t)
			id := "p0-test-" + string(mode)
			if err := WriteP0BundleConfig(bundle, output, id, testLimits, mode); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(bundle, "config.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err := validateOCISpec(raw, id, testLimits, output, mode == P0PIDPressure); err != nil {
				t.Fatalf("generated OCI failed its own narrow policy: %v", err)
			}
			if mode == P0PIDPressure {
				if err := validateOCISpec(raw, id, testLimits, output); err == nil {
					t.Fatal("trusted P0 PID probe permitted by ordinary compile policy")
				}
			}
			var spec map[string]any
			if err := json.Unmarshal(raw, &spec); err != nil {
				t.Fatal(err)
			}
			root := spec["root"].(map[string]any)
			if root["readonly"] != true || root["path"] != "rootfs" {
				t.Fatal("rootfs must be immutable and relative")
			}
			if err := WriteP0BundleConfig(bundle, output, id, testLimits, mode); err == nil {
				t.Fatal("overwrote sealed OCI configuration")
			}
		})
	}
}

func TestP0BundleRejectsUnsafeLocationsAndModes(t *testing.T) {
	bundle, output := p0TestDirectories(t)
	for _, mode := range []P0Mode{"", "malicious", "/bin/sh"} {
		if err := WriteP0BundleConfig(bundle, output, "p0-test", testLimits, mode); err == nil {
			t.Fatalf("accepted invalid mode %q", mode)
		}
	}
	if err := WriteP0BundleConfig(bundle, output, "../p0-escape", testLimits, P0Latex); err == nil {
		t.Fatal("accepted path traversal as job id")
	}
	outside := t.TempDir()
	link := filepath.Join(filepath.Dir(bundle), "linked-output")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteP0BundleConfig(bundle, link, "p0-test", testLimits, P0Latex); err == nil {
		t.Fatal("accepted symlink output directory")
	}
}

func TestAcademicDriverRejectsTamperingAndUntrustedPaths(t *testing.T) {
	bundle, output := p0TestDirectories(t)
	id := "p0-test-academic"
	if err := WriteP0BundleConfig(bundle, output, id, testLimits, P0AcademicLatex); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(bundle, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyCompileDriverForSpec(bundle, raw); err != nil {
		t.Fatal(err)
	}
	driver := filepath.Join(bundle, "rootfs", compileDriverGuestPath[1:])
	if err := os.Chmod(driver, 0755); err != nil {
		t.Fatal(err)
	}
	if err := verifyCompileDriverForSpec(bundle, raw); err == nil {
		t.Fatal("writable driver accepted")
	}
	if err := os.WriteFile(driver, []byte(compileDriver+"echo changed\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(driver, 0555); err != nil {
		t.Fatal(err)
	}
	if err := verifyCompileDriverForSpec(bundle, raw); err == nil {
		t.Fatal("tampered driver accepted")
	}
	if err := os.Remove(driver); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte(compileDriver), 0555); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, driver); err != nil {
		t.Fatal(err)
	}
	if err := verifyCompileDriverForSpec(bundle, raw); err == nil {
		t.Fatal("symlink driver accepted")
	}
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{compileDriverGuestPath, "untrusted"}, {"/inputs/atoman-papers-compile-v2"}, {"/bin/sh", "-c", compileDriver}} {
		spec["process"].(map[string]any)["args"] = args
		changed, err := json.Marshal(spec)
		if err != nil {
			t.Fatal(err)
		}
		if err := validateOCISpec(changed, id, testLimits, output); err == nil {
			t.Fatal("unapproved driver invocation accepted")
		}
	}
}

func TestLuaDriverIsFixedAndRejectsTampering(t *testing.T) {
	bundle, output := p0TestDirectories(t)
	if err := WriteP0BundleConfig(bundle, output, "p0-lua-driver", testLimits, P0AcademicLuaLatex); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(bundle, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = verifyCompileDriverForSpec(bundle, raw); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(bundle, "rootfs", luaCompileDriverGuestPath[1:])
	if err = os.Chmod(target, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(target, []byte(compileDriver), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(target, 0555); err != nil {
		t.Fatal(err)
	}
	if err = verifyCompileDriverForSpec(bundle, raw); err == nil {
		t.Fatal("wrong compiler driver accepted")
	}
}

// Execute the trusted driver's control flow with disposable fake compiler
// binaries and directories. This is not a replacement for real TeX acceptance.
func TestFastDriverOnePassAndSealedModes(t *testing.T) {
	for _, tc := range []struct {
		mode         P0Mode
		path, engine string
	}{
		{P0FastPDF, fastPDFDriverGuestPath, "pdflatex"},
		{P0FastLua, fastLuaDriverGuestPath, "lualatex"},
		{P0FastXe, fastXeDriverGuestPath, "xelatex"},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			bundle, output := p0TestDirectories(t)
			if err := WriteP0BundleConfig(bundle, output, "p0-fast-"+string(tc.mode), testLimits, tc.mode); err != nil {
				t.Fatal(err)
			}
			spec, err := os.ReadFile(filepath.Join(bundle, "config.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err = verifyCompileDriverForSpec(bundle, spec); err != nil {
				t.Fatal(err)
			}
			body, ok := compileDriverBody(tc.path)
			if !ok || !strings.Contains(body, "-no-shell-escape") || strings.Contains(body, "/usr/bin/bibtex") || strings.Contains(body, "latex_pass 2") {
				t.Fatal("fast driver not restricted")
			}
			if tc.engine == "lualatex" && !strings.Contains(body, "--nosocket") {
				t.Fatal("Lua socket policy missing")
			}
			root := t.TempDir()
			inputs := filepath.Join(root, "inputs")
			out := filepath.Join(root, "output")
			for _, dir := range []string{inputs, out} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			compiler := filepath.Join(root, "fake-compiler")
			fake := "#!/bin/sh\nset -eu\nprintf 'pass\\n' >> '" + out + "/count'\nif [ \"${FAIL_TEST:-0}\" = 1 ]; then exit 1; fi\nprintf 'pdf' > '" + out + "/main.pdf'\nprintf '\\\\bibdata{fixture}\\n' > '" + out + "/main.aux'\nprintf 'Label(s) may have changed\\n' > '" + out + "/main.log'\n"
			if err := os.WriteFile(compiler, []byte(fake), 0700); err != nil {
				t.Fatal(err)
			}
			driver := strings.NewReplacer("/usr/bin/"+tc.engine, compiler, "/inputs", inputs, "/output", out, "/usr/bin/mkdir", "/bin/mkdir").Replace(body)
			script := filepath.Join(root, "driver.sh")
			if err := os.WriteFile(script, []byte(driver), 0700); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("/bin/sh", script)
			log, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, log)
			}
			count, err := os.ReadFile(filepath.Join(out, "count"))
			if err != nil || string(count) != "pass\n" {
				t.Fatalf("expected one pass: %s %v", count, err)
			}
			if !strings.Contains(string(log), "AT0MAN_LATEX_FAST_COMPLETE=1") {
				t.Fatal("missing completion marker")
			}
			cmd = exec.Command("/bin/sh", script)
			cmd.Env = append(os.Environ(), "FAIL_TEST=1")
			if err = cmd.Run(); err == nil {
				t.Fatal("compiler failure incorrectly succeeded")
			}
			target := filepath.Join(bundle, "rootfs", tc.path[1:])
			if err = os.Chmod(target, 0600); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(target, []byte(compileDriver), 0600); err != nil {
				t.Fatal(err)
			}
			if err = os.Chmod(target, 0555); err != nil {
				t.Fatal(err)
			}
			if verifyCompileDriverForSpec(bundle, spec) == nil {
				t.Fatal("accepted wrong sealed driver")
			}
		})
	}
}
