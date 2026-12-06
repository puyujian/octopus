package tokenizer

import (
	"sync"
	"testing"
)

func TestCountTokensConcurrentPoolSafety(t *testing.T) {
	const sample = "The quick brown fox jumps over the lazy dog. 测试中文分词并发安全。"
	expected := CountTokens(sample, "gpt-4o")
	if expected <= 0 {
		t.Fatalf("expected positive token count, got %d", expected)
	}

	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				if got := CountTokens(sample, "gpt-4o"); got != expected {
					t.Errorf("concurrent CountTokens = %d, want %d", got, expected)
				}
			}
		}()
	}
	wg.Wait()
}
