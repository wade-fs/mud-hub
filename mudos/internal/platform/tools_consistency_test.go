package platform

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// new_world.py 在建立世界時先檢查帳號名稱
func TestPythonAccountRuleMatches(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "mudlib", "tools", "world_utils.py"))
	if err != nil {
		t.Skip("mudlib/tools not present")
	}
	pattern := strings.TrimSuffix(strings.TrimPrefix(usernamePattern.String(), "^"), "$")
	if want := `ACCOUNT_PATTERN = r"` + pattern + `"`; !strings.Contains(string(raw), want) {
		t.Errorf("world_utils.py missing %q", want)
	}
}
