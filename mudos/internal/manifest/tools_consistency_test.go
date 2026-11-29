package manifest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mudos/driver"
)

// mudlib/tools 以 Python 重複了 manifest 規則，兩邊必須一致
func TestPythonToolRulesMatch(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "mudlib", "tools", "world_utils.py"))
	if err != nil {
		t.Skip("mudlib/tools not present")
	}
	goPattern := func(s string) string {
		// Go 端使用 ^...$ 與 \d；Python 端使用 fullmatch 與 [0-9]
		return strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(s, "^"), "$"), `\d`, `[0-9]`)
	}
	for _, want := range []string{
		fmt.Sprintf("MANIFEST_VERSION = %d\n", CurrentVersion),
		fmt.Sprintf("DRIVER_API_VERSION = %d\n", driver.APIVersion),
		`WORLD_ID_PATTERN = r"` + goPattern(worldIDPattern.String()) + `"`,
		`MUDLIB_ID_PATTERN = r"` + goPattern(mudlibIDPattern.String()) + `"`,
		`VERSION_PATTERN = r"` + goPattern(versionPattern.String()) + `"`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("world_utils.py missing %q", want)
		}
	}
}
