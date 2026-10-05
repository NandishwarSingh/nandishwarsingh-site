package main

import (
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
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

func withNonce(body []byte, nonce string) []byte {
	html := append([]byte{}, body...)
	return append(append(append(html, "<!--"...), nonce...), "-->\n"...)
}

func mine(body []byte) (string, error) {
	h := sha256.New()
	h.Write(body)
	h.Write([]byte("<!--"))
	midstate, err := h.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		return "", err
	}

	workers := runtime.NumCPU()
	var found atomic.Bool
	var winner atomic.Uint64
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := sha256.New()
			var tail []byte
			var sum [sha256.Size]byte
			for n := uint64(w); !found.Load(); n += uint64(workers) {
				d.(encoding.BinaryUnmarshaler).UnmarshalBinary(midstate)
				tail = append(strconv.AppendUint(tail[:0], n, 36), "-->\n"...)
				d.Write(tail)
				if zeroBits([sha256.Size]byte(d.Sum(sum[:0]))) >= proofBits && found.CompareAndSwap(false, true) {
					winner.Store(n)
				}
			}
		}()
	}
	wg.Wait()
	return strconv.FormatUint(winner.Load(), 36), nil
}

func zeroBits(sum [sha256.Size]byte) int {
	n := 0
	for _, b := range sum {
		if b != 0 {
			for b&0x80 == 0 {
				n++
				b <<= 1
			}
			return n
		}
		n += 8
	}
	return n
}
