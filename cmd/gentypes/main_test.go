package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGeneratedTypesAreCurrent(t *testing.T) {
	got, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "types.gen.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != Generate() {
		t.Error("web/src/types.gen.ts is out of date; run: go run ./cmd/gentypes > web/src/types.gen.ts")
	}
}
