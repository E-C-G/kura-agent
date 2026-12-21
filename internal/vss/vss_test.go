package vss

import "testing"

const dev = `\\?\GLOBALROOT\Device\HarddiskVolumeShadowCopy3`

func TestMapSourceWindows(t *testing.T) {
	cases := []struct {
		source, volume, read string
		ok                   bool
	}{
		{`E:\Data`, `E:\`, dev + `\Data`, true},
		{`E:/Data/Compta/`, `E:\`, dev + `\Data\Compta`, true},
		{`e:\data`, `E:\`, dev + `\data`, true},
		{`E:/`, `E:\`, dev + `\`, true},
		{`E:`, `E:\`, dev + `\`, true},
		{`C:\Montages\Data\Clients`, `C:\Montages\Data\`, dev + `\Clients`, true},
		{`C:\Montages\Database`, `C:\Montages\Data\`, "", false}, // préfixe sans être dessous
		{`D:\Data`, `E:\`, "", false},
	}
	for _, c := range cases {
		m, ok := mapSource(c.source, Snapshot{Volume: c.volume, Device: dev}, false)
		if ok != c.ok || m.Read != c.read {
			t.Errorf("mapSource(%q, %q) = %q, %v ; attendu %q, %v", c.source, c.volume, m.Read, ok, c.read, c.ok)
		}
	}
}

// Tout ce que la CLI AWS écrit revient au chemin d'origine, quels que soient la casse
// et le sens des barres.
func TestToOriginal(t *testing.T) {
	m, _ := mapSource(`E:\Data`, Snapshot{Volume: `E:\`, Device: dev}, false)
	cases := map[string]string{
		`upload: ` + dev + `\Data\Compta\a.txt to s3://b/DATA/Compta/a.txt`:                                      `upload: E:\Data\Compta\a.txt to s3://b/DATA/Compta/a.txt`,
		`warning: Skipping file \\?\globalroot\device\harddiskvolumeshadowcopy3\Data\x.db. File does not exist.`: `warning: Skipping file E:\Data\x.db. File does not exist.`,
		`upload failed: //?/GLOBALROOT/Device/HarddiskVolumeShadowCopy3/Data/b.txt to s3://b/DATA/b.txt`:         `upload failed: E:/Data/b.txt to s3://b/DATA/b.txt`,
		`rien à voir`: `rien à voir`,
	}
	for in, want := range cases {
		if got := m.ToOriginal(in); got != want {
			t.Errorf("ToOriginal(%q)\n = %q\n attendu %q", in, got, want)
		}
	}

	root, _ := mapSource(`E:\`, Snapshot{Volume: `E:\`, Device: dev}, false)
	if got := root.ToOriginal(dev + `\Compta\a.txt`); got != `E:\Compta\a.txt` {
		t.Errorf("racine : %q", got)
	}
	if got := root.ToRead(`e:/Compta/a.txt`); got != dev+`\Compta\a.txt` {
		t.Errorf("ToRead racine : %q", got)
	}
	if got := m.ToRead(`E:\Data\Compta\a.txt`); got != dev+`\Data\Compta\a.txt` {
		t.Errorf("ToRead : %q", got)
	}
	if got := m.ToRead(`E:\Autre\a.txt`); got != `E:\Autre\a.txt` {
		t.Errorf("ToRead hors source : %q", got)
	}
	if got := (Mapping{}).ToOriginal("x"); got != "x" {
		t.Errorf("sans cliché : %q", got)
	}
}

func TestMapSourceUnix(t *testing.T) {
	m, ok := mapSource("/srv/data/compta", Snapshot{Volume: "/srv/", Device: "/tmp/cliche1"}, true)
	if !ok || m.Read != "/tmp/cliche1/data/compta" {
		t.Fatalf("%+v %v", m, ok)
	}
	if got := m.ToOriginal("upload: /tmp/cliche1/data/compta/a.txt to s3://b/a.txt"); got != "upload: /srv/data/compta/a.txt to s3://b/a.txt" {
		t.Errorf("%q", got)
	}
	if got := m.ToRead("/srv/data/compta/x/y"); got != "/tmp/cliche1/data/compta/x/y" {
		t.Errorf("%q", got)
	}
}

func TestEligible(t *testing.T) {
	for _, c := range []struct {
		v  Volume
		ok bool
	}{
		{Volume{FileSystem: "NTFS"}, true},
		{Volume{FileSystem: "ReFS"}, true},
		{Volume{FileSystem: "FAT32"}, false},
		{Volume{FileSystem: "exFAT"}, false},
		{Volume{Remote: true}, false},
		{Volume{}, true},
	} {
		if ok, _ := c.v.Eligible(); ok != c.ok {
			t.Errorf("%+v : %v", c.v, ok)
		}
	}
}
