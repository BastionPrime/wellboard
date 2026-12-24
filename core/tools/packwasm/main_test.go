package main

import (
	"bytes"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestPackWASM(t *testing.T) {
	for _, raw := range [][]byte{nil, []byte("not wasm"), append([]byte("\x00asm\x01\x00\x00\x00"), make([]byte, 8<<20)...)} {
		if _, err := pack(raw); err == nil {
			t.Fatal("accepted invalid module")
		}
	}
	raw := append([]byte("\x00asm\x01\x00\x00\x00"), bytes.Repeat([]byte("test"), 4096)...)
	data, err := pack(raw)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(8<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	got, err := dec.DecodeAll(data, nil)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatal("module changed", err)
	}
}
