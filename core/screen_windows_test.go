package main

import "testing"

func TestSymbolsAreRealKeys(t *testing.T) {
	for _, c := range "!@#$%^&*()-_=+[]{}\\|;:'\"/?~`<>,." {
		k, ok := keyFor(string(c))
		if !ok || k.code == 0 {
			t.Errorf("%c has no key", c)
		}
	}
	if a, b := must(keyFor("~")), must(keyFor("`")); a.code != b.code || !a.shift || b.shift {
		t.Skip("~ is not Shift+` on this keyboard layout")
	}
}

func must(k heldKey, _ bool) heldKey { return k }
