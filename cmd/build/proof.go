package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"site/internal/pagekit"
)

const proofBits = 28

type proof struct {
	Page  string `json:"page"`
	Nonce string `json:"nonce"`
}

type proofs map[string]proof

func loadProofs(path string) (proofs, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return proofs{}, nil
	}
	if err != nil {
		return nil, err
	}
	var p proofs
	return p, json.Unmarshal(raw, &p)
}

func (p proofs) save(path string) error {
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

func (p proofs) prove(path string, body []byte) ([]byte, error) {
	pageHash := sha256.Sum256(body)
	pageID := hex.EncodeToString(pageHash[:])
	if cached, ok := p[path]; ok && cached.Page == pageID {
		if html := withNonce(body, cached.Nonce); zeroBits(sha256.Sum256(html)) >= proofBits {
			return html, nil
		}
	}
	started := time.Now()
	nonce, err := mine(body)
	if err != nil {
		return nil, err
	}
	fmt.Printf("mined %-28s in %s\n", path, time.Since(started).Round(time.Millisecond))
	p[path] = proof{Page: pageID, Nonce: nonce}
	return withNonce(body, nonce), nil
}

func withNonce(body []byte, nonce string) []byte { return pagekit.WithNonce(body, nonce) }

func mine(body []byte) (string, error) { return pagekit.Mine(body, proofBits) }

func zeroBits(sum [sha256.Size]byte) int { return pagekit.ZeroBits(sum) }
