package tray

import (
	"reflect"
	"testing"
)

func TestOnlyReachabilityFailures(t *testing.T) {
	cases := []struct {
		report string
		want   bool
	}{
		{"OK     configuration x\nÉCHEC  accès au bucket poste (credential:wasabi)\n       délai dépassé\n", true},
		{"ÉCHEC  bilan : healthchecks\n       dial tcp\nÉCHEC  accès au bucket b (c)\n", true},
		{"ÉCHEC  configuration x\n       ligne 3\nÉCHEC  accès au bucket b (c)\n", false},
		{"ÉCHEC  AWS CLI\n", false},
		{"OK     configuration x\n", false},
	}
	for _, c := range cases {
		if got := onlyReachabilityFailures(c.report); got != c.want {
			t.Errorf("%q : %v, attendu %v", c.report, got, c.want)
		}
	}
}

func TestSplitJoinText(t *testing.T) {
	lines, crlf := splitText("a\r\nb\r\n")
	if !crlf || !reflect.DeepEqual(lines, []string{"a", "b", ""}) || joinText(lines, crlf) != "a\r\nb\r\n" {
		t.Fatalf("CRLF : %q %v", lines, crlf)
	}
	lines, crlf = splitText("a\rb\nc")
	if crlf || joinText(lines, crlf) != "a\nb\nc" {
		t.Fatalf("mixte : %q %v", lines, crlf)
	}
}

func TestIndentOf(t *testing.T) {
	cases := map[string]string{
		"    exclude:":           "      ",
		"  - id: dev-d":          "  ",
		"      - \"*/.git/*\"":   "      ",
		"    # commentaire:":     "    ",
		"jobs:":                  "  ",
		"  -":                    "    ",
		"\tname: x":              "\t",
		"    source: \"D:/Dev\"": "    ",
	}
	for line, want := range cases {
		if got := indentOf(line); got != want {
			t.Errorf("%q : %q, attendu %q", line, got, want)
		}
	}
}

func TestYAMLSpans(t *testing.T) {
	type tk struct {
		text string
		kind tokenKind
	}
	cases := []struct {
		line string
		want []tk
	}{
		{"  bucket: poste-eric   # versioning", []tk{{"bucket", tokKey}, {"# versioning", tokComment}}},
		{"  - id: dev-d", []tk{{"-", tokMarker}, {"id", tokKey}}},
		{`      - "*/.git/*"`, []tk{{"-", tokMarker}, {`"*/.git/*"`, tokString}}},
		{"    exclude: &dev_exclude", []tk{{"exclude", tokKey}, {"&dev_exclude", tokAnchor}}},
		{"    exclude: *dev_exclude", []tk{{"exclude", tokKey}, {"*dev_exclude", tokAnchor}}},
		{"# Kura – poste", []tk{{"# Kura – poste", tokComment}}},
		{`  time: "12:30"  # midi`, []tk{{"time", tokKey}, {`"12:30"`, tokString}, {"# midi", tokComment}}},
		{"  endpoint: https://s3.eu-west-2.wasabisys.com", []tk{{"endpoint", tokKey}}},
		{`    source: "C:\\Users\\é"`, []tk{{"source", tokKey}, {`"C:\\Users\\é"`, tokString}}},
		{"---", []tk{{"---", tokMarker}}},
	}
	for _, c := range cases {
		spans := yamlSpans(c.line)
		u := []rune(c.line)
		var got []tk
		for _, s := range spans {
			// Lignes de test en BMP : unités UTF-16 = runes.
			got = append(got, tk{string(u[s.Start:s.End]), s.Kind})
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q : %v, attendu %v", c.line, got, c.want)
		}
	}
}

func TestYAMLSpansUTF16(t *testing.T) {
	// Un caractère hors BMP compte pour deux unités UTF-16 (positions de RichEdit).
	spans := yamlSpans("a: \"𝜋\" # x")
	if len(spans) != 3 || spans[1].Start != 3 || spans[1].End != 7 || spans[2].Start != 8 {
		t.Fatalf("%+v", spans)
	}
	if utf16Len("𝜋thon") != 6 {
		t.Error("utf16Len")
	}
}
