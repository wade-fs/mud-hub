package gateway

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// new_world.py 不可讓人用保留名稱建立世界
func TestPythonReservedWorldIDsMatch(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "mudlib", "tools", "world_utils.py"))
	if err != nil {
		t.Skip("mudlib/tools not present")
	}
	quoted := make([]string, len(ReservedWorldIDs))
	for i, id := range ReservedWorldIDs {
		quoted[i] = strconv.Quote(id)
	}
	if want := "RESERVED_WORLD_IDS = (" + strings.Join(quoted, ", ") + ")"; !strings.Contains(string(raw), want) {
		t.Errorf("world_utils.py missing %q", want)
	}
}
