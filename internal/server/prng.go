package server

import (
	"math/rand/v2"
)

const prngBufSize = 4 * 1024 * 1024 // 4 MiB incompressible buffer

var prngBlob [prngBufSize]byte

func init() {
	var seed [32]byte
	for i := range seed {
		seed[i] = byte(0x9e + i*17)
	}
	rng := rand.NewChaCha8(seed)
	_, _ = rng.Read(prngBlob[:])
}

// randomSlice returns a 64 KiB slice from the pre-seeded incompressible buffer at a given chunk index.
func randomSlice(chunkIdx int) []byte {
	const chunk = 64 * 1024
	const slots = prngBufSize / chunk
	off := (chunkIdx % slots) * chunk
	return prngBlob[off : off+chunk]
}
