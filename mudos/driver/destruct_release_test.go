package driver

import "testing"

// 銷毀的物件不能留在任何索引裡，否則記憶體收不回來（玩家每次登入都會多占一份）
func TestDestructReleasesObject(t *testing.T) {
	d := New(DriverConfig{MudLibPath: "../../mudlib/worlds/_template", CommonPath: "../../mudlib/common", DataPath: t.TempDir(), MasterFile: "master.c"})
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Stop()

	d.Exec(func() {
		cycle := func() {
			item, err := d.CloneObject("/std/item.c")
			if err != nil {
				t.Fatal(err)
			}
			d.DestructObject(item)
		}
		cycle() // 第一次會一併載入藍圖
		objects, uuids := len(d.ObjectTable), len(d.UUIDTable)
		for range 10 {
			cycle()
		}
		if got := len(d.ObjectTable); got != objects {
			t.Errorf("ObjectTable grew from %d to %d", objects, got)
		}
		if got := len(d.UUIDTable); got != uuids {
			t.Errorf("UUIDTable grew from %d to %d", uuids, got)
		}
	})
}
