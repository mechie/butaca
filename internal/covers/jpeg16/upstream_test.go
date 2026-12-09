package jpeg16

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// upstream is the SHA-256 of each image/jpeg file this package was
// copied from (Go 1.27.4).
var upstream = map[string]string{
	"reader.go":  "7aee374344194af3bdae10bdc6e829e2c66390fa520c98b3497b277a2797bbcc",
	"scan.go":    "3268718fcc48a1da65dc30ea35063183a1841bbcc0c60fa19e1b7a650ca711ec",
	"huffman.go": "0132d20f03c6b8949babc8fb74e64cc50fb44b7744966c353f37f5397becaafe",
	"dct.go":     "c16e9585a6fb9ba08a0aacfd36911bf394ec3abaaaa633a2589256101be16d30",
}

// A Go version whose image/jpeg differs from the one copied fails here,
// so its fixes reach the copy (govulncheck would report a security fix
// against image/jpeg, not this copy): redo it as doc.go says.
func TestUpstreamUnchanged(t *testing.T) {
	t.Parallel()
	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatalf("go env GOROOT: %v", err)
	}
	dir := filepath.Join(strings.TrimSpace(string(out)), "src", "image", "jpeg")
	for name, want := range upstream {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != want {
			t.Errorf("image/jpeg's %s differs from the one this package was copied from: redo the copy from %s (doc.go)", name, dir)
		}
	}
}
