package papersassets

import "encoding/json"

const (
	CompilerPDFLaTeX = "pdflatex"
	CompilerLuaLaTeX = "lualatex"
	CompilerXeLaTeX  = "xelatex"
)

// The empty value preserves old manifests and historical job defaults.
func NormalizeCompiler(value string) (string, bool) {
	switch value {
	case "", CompilerPDFLaTeX:
		return CompilerPDFLaTeX, true
	case CompilerLuaLaTeX:
		return CompilerLuaLaTeX, true
	case CompilerXeLaTeX:
		return CompilerXeLaTeX, true
	default:
		return "", false
	}
}

func (e Environment) SupportsCompiler(value string) bool {
	compiler, ok := NormalizeCompiler(value)
	if !ok || e.Validate() != nil {
		return false
	}
	switch compiler {
	case CompilerPDFLaTeX:
		return true
	case CompilerLuaLaTeX:
		return e.IsAcademic()
	case CompilerXeLaTeX:
		return e.IsAcademicCJK()
	default:
		return false
	}
}

func AcademicEnvironmentDigest() string {
	raw, _ := json.Marshal(AcademicEnvironment())
	return HashBytes(raw)
}

func AcademicCJKEnvironmentDigest() string {
	raw, _ := json.Marshal(AcademicCJKEnvironment())
	return HashBytes(raw)
}

func AcademicCJKFandolEnvironmentDigest() string {
	raw, _ := json.Marshal(AcademicCJKFandolEnvironment())
	return HashBytes(raw)
}

func IsAcademicCJKEnvironmentDigest(digest string) bool {
	return digest == AcademicCJKEnvironmentDigest() || digest == AcademicCJKFandolEnvironmentDigest()
}
func IsAcademicEnvironmentDigest(digest string) bool {
	return digest == AcademicEnvironmentDigest() || IsAcademicCJKEnvironmentDigest(digest)
}

// Compile modes are immutable inputs, never inferred from priority or PDF bytes.
const CompileModeFull = "full"
const CompileModeFast = "fast"

func NormalizeCompileMode(value string) (string, bool) {
	switch value {
	case "", CompileModeFull:
		return CompileModeFull, true
	case CompileModeFast:
		return CompileModeFast, true
	default:
		return "", false
	}
}
func (e Environment) SupportsFastPreview() bool {
	return e.IsAcademic()
}
