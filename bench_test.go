package main

import (
	"os"
	"testing"
)

func BenchmarkScan(b *testing.B) {
	root := os.Getenv("CORPUS")
	if root == "" {
		b.Skip("CORPUS not set")
	}
	for i := 0; i < b.N; i++ {
		if _, err := scan(root); err != nil {
			b.Fatal(err)
		}
	}
}
