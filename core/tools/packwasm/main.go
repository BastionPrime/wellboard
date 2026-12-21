package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/klauspost/compress/zstd"
)

func pack(raw []byte) ([]byte, error) {
	if !bytes.HasPrefix(raw, []byte("\x00asm\x01\x00\x00\x00")) || len(raw) > 8<<20 {
		return nil, fmt.Errorf("invalid EasyTier WASM")
	}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedBestCompression), zstd.WithWindowSize(8<<20))
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	return enc.EncodeAll(raw, nil), nil
}

func main() {
	if len(os.Args) != 2 {
		panic("expected temporary artifact directory")
	}
	dir := os.Args[1]
	raw, err := os.ReadFile(filepath.Join(dir, "easytier_core.wasm"))
	if err != nil {
		panic(err)
	}
	data, err := pack(raw)
	if err != nil {
		panic(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "easytier_core.wasm.zst"), data, 0600); err != nil {
		panic(err)
	}
	fmt.Printf("EasyTier WASM: %d -> %d bytes\n", len(raw), len(data))
}
