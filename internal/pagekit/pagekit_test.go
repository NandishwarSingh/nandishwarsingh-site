package pagekit

import (
	"crypto/sha256"
	"testing"
)

func TestMine(t *testing.T) {
	body := []byte("<!doctype html><p>hello</p>")
	nonce, err := Mine(body, 16)
	if err != nil {
		t.Fatal(err)
	}
	if got := ZeroBits(sha256.Sum256(WithNonce(body, nonce))); got < 16 {
		t.Fatalf("nonce %q gives %d zero bits, want 16+", nonce, got)
	}
}

func TestZeroBits(t *testing.T) {
	var s [sha256.Size]byte
	s[0], s[1] = 0, 0x10
	if got := ZeroBits(s); got != 11 {
		t.Fatalf("got %d, want 11", got)
	}
}
