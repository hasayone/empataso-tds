package detect

import (
	"os"
	"strings"
	"testing"
)

// TestSub3ModeratorSignatures checks the built-in sub_id_3 signatures and that
// a non-empty user file is the list instead of the built-in one.
func TestSub3ModeratorSignatures(t *testing.T) {
	lines := DefaultSub3()
	if len(lines) != 408 || lines[0] != "Secret SC-1224" || lines[1] != "sdk_gphone64_arm64" || lines[len(lines)-1] != "CPH2059" {
		t.Fatalf("list bounds = %q … %q (%d)", lines[0], lines[len(lines)-1], len(lines))
	}
	seen := make(map[string]int, len(lines))
	for i, line := range lines {
		if line == "" || strings.ContainsAny(line, "\r\n") {
			t.Fatalf("bad signature %q at %d", line, i)
		}
		seen[line]++
	}
	for _, w := range []string{"Secret SC-1224", "sdk_gphone64_arm64", "Ahlo 1", "SM-A065F", "moto g(100) 5G", "Pixel 10 Pro", "C14_CoCo", "SHARK PRS-H0"} {
		if seen[w] != 1 {
			t.Errorf("%q count = %d, want one separate signature", w, seen[w])
		}
	}
	if seen["Secret SC-1224sdk_gphone64_arm64"] != 0 || seen["Ahlo1"] != 0 {
		t.Fatal("neighboring signatures were glued")
	}
	for s, n := range seen {
		if n != 1 {
			t.Errorf("duplicate signature %q x%d", s, n)
		}
	}
	for _, hit := range []string{"Secret SC-1224", "sdk_gphone64_arm64", "Ahlo 1", "SM-A065F"} {
		if got := BotBySub3(hit, lines); got != BotSignUA {
			t.Errorf("BotBySub3(%q) = %q, want %q", hit, got, BotSignUA)
		}
	}
	if got := BotBySub3("ordinary-click", lines); got != BotNone {
		t.Fatalf("ordinary-click = %q, want none", got)
	}
	if got := BotBySub3("Ahlo 1", (*Signatures)(nil).Sub3()); got != BotSignUA {
		t.Fatalf("nil holder = %q", got)
	}

	dir := t.TempDir()
	s := NewSignatures(dir, nil)
	if BotBySub3("SM-A065F", s.Sub3()) != BotSignUA || BotBySub3("ordinary-click", s.Sub3()) != BotNone {
		t.Fatal("a missing file must use the built-in list")
	}

	const own = "only-mine\n"
	path := writeSigFile(t, dir, fileSub3, own)
	s.Reload()
	if BotBySub3("only-mine", s.Sub3()) != BotSignUA {
		t.Fatal("a user signature must match")
	}
	if BotBySub3("Secret SC-1224", s.Sub3()) != BotNone || BotBySub3("Ahlo 1", s.Sub3()) != BotNone {
		t.Fatal("a non-empty user list must not be replaced by the default")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != own {
		t.Fatalf("user file = %q, err %v", b, err)
	}

	const blank = "\n# note\n"
	if err := os.WriteFile(path, []byte(blank), 0o644); err != nil {
		t.Fatal(err)
	}
	s.Reload()
	if BotBySub3("Secret SC-1224", s.Sub3()) != BotSignUA || BotBySub3("ordinary-click", s.Sub3()) != BotNone {
		t.Fatal("an empty user file must fall back to the built-in list")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != blank {
		t.Fatalf("empty file was rewritten: %q err %v", b, err)
	}
}
