package config

import "testing"

func TestTextSHA256(t *testing.T) {
	// Empreinte de "version: 1\nprofile: {}" : valeur fixe, aussi vérifiée par kura-ctl.
	const want = "4524d9dc19071903f589ff3a8230641e556c2429159fec7a7257e99fa64d547f"
	same := []string{
		"version: 1\nprofile: {}",
		"version: 1\nprofile: {}\n",
		"version: 1\r\nprofile: {}\r\n",
		"\xef\xbb\xbfversion: 1\r\nprofile: {}\r\n\r\n",
	}
	first := TextSHA256([]byte(same[0]))
	if first != want {
		t.Fatalf("empreinte de référence %s, attendu %s", first, want)
	}
	for _, s := range same {
		if got := TextSHA256([]byte(s)); got != first {
			t.Errorf("%q : %s, attendu %s", s, got, first)
		}
	}
	for _, s := range []string{"version: 1\nprofile: {} ", "version: 1\n\nprofile: {}", "version: 2\nprofile: {}"} {
		if TextSHA256([]byte(s)) == first {
			t.Errorf("%q : même empreinte qu'un autre texte", s)
		}
	}
}
